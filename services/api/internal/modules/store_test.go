package modules

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// mutableRaw 是一份可在测试里改来改去的模块状态。
//
// 用它而不是每次新建 loader：TTL 兜底与 pub/sub 自愈这两条断言，
// 要求的正是"同一份快照源在两次读取之间发生变化"。
type mutableRaw struct {
	mu   sync.Mutex
	raw  Raw
	err  error
	hits int
}

func (m *mutableRaw) load(context.Context) (Raw, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.hits++
	return m.raw, m.err
}

func (m *mutableRaw) set(r Raw) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.raw = r
}

func mod(key, capability, status string, rollout int) repo.Module {
	return repo.Module{Key: key, Capability: capability, Name: key, Status: status, RolloutPct: int16(rollout)}
}

func feat(module, key string, enabled bool) repo.ModuleFeature {
	return repo.ModuleFeature{ModuleKey: module, FeatureKey: key, Name: key, Enabled: enabled}
}

func rule(module, scope, subject, state string) repo.ModuleRule {
	return repo.ModuleRule{ModuleKey: module, Scope: scope, Subject: subject, State: state}
}

func newTestStore(t *testing.T, rdb *redis.Client, src *mutableRaw, ttl time.Duration) *Store {
	t.Helper()
	// 没有 t.Cleanup：Store 自己不持有需要释放的资源（后台重载是短命的，
	// pub/sub 的生命周期由调用方的 ctx 管）。加一个 no-op Close 只会
	// 让人以为这里有东西要收。
	return NewStore(rdb, src.load, ttl, nil)
}

// ---------- 判定优先级 ----------

func TestVisible_PriorityOrder(t *testing.T) {
	// 四步优先级，每步一条断言：
	//   1. 显式规则  2. 全局启用  3. 灰度分桶  4. 不可见
	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{
			mod("community", "ext:content", StatusDisabled, 0),
			mod("video", "ext:video", StatusEnabled, 0),
			mod("gray", "ext:gray", StatusDisabled, 100), // 全量灰度但全局是关的
		},
	}}
	s := newTestStore(t, nil, src, 0) // ttl=0：禁用 TTL 刷新，让本文件只测判定本身

	const alice = "11111111-1111-1111-1111-111111111111"
	const bob = "22222222-2222-2222-2222-222222222222"

	cases := []struct {
		name             string
		key, scope, subj string
		want             bool
		why              string
	}{
		{"全局启用即可见（无身份）", "video", "", "", true, "第 2 步"},
		{"全局启用即可见（有身份）", "video", ScopeUser, alice, true, "第 2 步"},
		{"全局关闭且无放行即不可见", "community", ScopeUser, alice, false, "第 4 步"},
		{"匿名不可见", "community", "", "", false, "第 4 步"},
		{"灰度 100% 放行", "gray", ScopeUser, alice, true, "第 3 步"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := s.Visible(c.key, c.scope, c.subj); got != c.want {
				t.Errorf("Visible(%s,%s,%s) = %v，想要 %v（%s）",
					c.key, c.scope, c.subj, got, c.want, c.why)
			}
		})
	}

	// 第 1 步：显式规则压过另外三步。
	src.set(Raw{
		Modules: []repo.Module{
			mod("community", "ext:content", StatusEnabled, 0), // 全局开着
			mod("gray", "ext:gray", StatusDisabled, 100),      // 灰度全放
		},
		Rules: []repo.ModuleRule{
			rule("community", ScopeUser, alice, StatusDisabled), // 但把 alice 拉黑
			rule("gray", ScopeUser, alice, StatusDisabled),
		},
	})
	if err := s.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.Visible("community", ScopeUser, alice) {
		t.Error("黑名单规则没有压过全局启用")
	}
	if !s.Visible("community", ScopeUser, bob) {
		t.Error("规则只该影响 alice，却影响了 bob")
	}
	if s.Visible("gray", ScopeUser, alice) {
		t.Error("黑名单规则没有压过灰度放量")
	}
}

func TestVisible_MerchantScope(t *testing.T) {
	const m1 = "33333333-3333-3333-3333-333333333333"
	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusDisabled, 100)},
		Rules:   []repo.ModuleRule{rule("community", ScopeMerchant, m1, StatusEnabled)},
	}}
	s := newTestStore(t, nil, src, 0)

	if !s.Visible("community", ScopeMerchant, m1) {
		t.Error("商户规则没有放行该商户")
	}
	// 灰度**不**作用于商户：灰度是用户分组的概念，商户走显式规则。
	// 若这里也放行，运营把 rollout 开到 100% 就等于给全部商户开了模块，
	// 而他想过的是"给 100% 的用户看看"。
	if s.Visible("community", ScopeMerchant, "44444444-4444-4444-4444-444444444444") {
		t.Error("灰度百分比泄漏到了商户 scope")
	}
}

func TestVisible_AdminScopeNeverRuled(t *testing.T) {
	// admin 映射到空 scope，永远走全局判定。
	// 否则"对 10% 用户灰度"会连管理员自己都看不到，这个功能就没法验收。
	const admin = "55555555-5555-5555-5555-555555555555"
	if got := ScopeForRole("admin"); got != "" {
		t.Errorf("ScopeForRole(admin) = %q，想要空串", got)
	}
	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusEnabled, 0)},
	}}
	s := newTestStore(t, nil, src, 0)
	if !s.Visible("community", ScopeForRole("admin"), admin) {
		t.Error("全局启用的模块对管理员不可见")
	}
}

// ---------- 灰度分桶 ----------

func TestBucket_StableAndInRange(t *testing.T) {
	// 同一用户必须永远落在同一个桶：否则他刷新一次页面，入口就消失一次，
	// 而这个 bug 在任何单次请求里都复现不了。
	for i := 0; i < 200; i++ {
		subj := fmt.Sprintf("user-%d", i)
		b := bucket("community", subj)
		if b < 0 || b > 99 {
			t.Fatalf("bucket 越界：%d", b)
		}
		for rep := 0; rep < 5; rep++ {
			if bucket("community", subj) != b {
				t.Fatalf("同一用户多次分桶结果不同：%s", subj)
			}
		}
	}
	// 不同模块对同一用户应大致均匀分布（同一模块内才需要均匀，
	// 模块之间不需要 —— 这里只验不全部塌缩到同一个桶）。
	seen := map[int]int{}
	for i := 0; i < 100; i++ {
		seen[bucket("community", fmt.Sprintf("u%d", i))]++
	}
	if len(seen) < 50 {
		t.Errorf("100 个用户只落进 %d 个桶，分布过于集中", len(seen))
	}

	// **模块名必须参与哈希**，且与主体之间要有分隔符。
	//
	// 这两条不是"锦上添花"，各对应一个真实的坏实现：
	//  - 不把 moduleKey 写进哈希 → 所有模块对同一用户给出同一个桶，于是
	//    运营给社区开 10% 灰度时，视频也被连带打开（两个模块被一个旋钮绑死）；
	//  - 少了分隔符 0x00 → ("community","videoU1") 与 ("communityvideo","U1")
	//    哈希到同一个字节流，于是两个不同模块里的两个人拿到同一个桶。
	//    后者尤其阴险：它只在"模块名互为前缀"时才发作，而那正是模块命名的常态。
	same := 0
	for i := 0; i < 100; i++ {
		u := fmt.Sprintf("u%d", i)
		if bucket("community", u) == bucket("video", u) {
			same++
		}
	}
	if same > 20 {
		t.Errorf("模块名没进哈希：100 个用户里有 %d 个在两个模块里落进同一个桶", same)
	}
	if bucket("community", "videoU1") == bucket("communityvideo", "U1") {
		t.Errorf("模块名与主体之间没有分隔符，两组不同的 (模块,主体) 撞进同一个桶")
	}
}

func TestRollout_IsMonotonic(t *testing.T) {
	// 调高灰度百分比只能**增加**可见用户，不能重新洗牌。
	// 桶不随阈值变化，所以这个性质是构造决定的；钉住它是为了
	// 将来有人"优化"分桶函数时立刻被发现。
	const n = 200
	subs := make([]string, n)
	for i := range subs {
		subs[i] = fmt.Sprintf("u-%04d", i)
	}

	countAt := func(pct int) map[string]bool {
		src := &mutableRaw{raw: Raw{
			Modules: []repo.Module{mod("community", "ext:content", StatusDisabled, pct)},
		}}
		s := newTestStore(t, nil, src, 0)
		out := map[string]bool{}
		for _, sub := range subs {
			if s.Visible("community", ScopeUser, sub) {
				out[sub] = true
			}
		}
		return out
	}

	prev := countAt(0)
	if len(prev) != 0 {
		t.Fatalf("rollout=0 时不应有任何人可见，却有 %d 个", len(prev))
	}
	for _, pct := range []int{10, 25, 50, 75, 100} {
		cur := countAt(pct)
		for sub := range prev {
			if !cur[sub] {
				t.Fatalf("rollout 升到 %d%% 后，原本可见的 %s 变得不可见了（洗牌了）", pct, sub)
			}
		}
		if len(cur) < len(prev) {
			t.Fatalf("rollout 升到 %d%% 后可见人数反而减少", pct)
		}
		prev = cur
	}
	if len(prev) != n {
		t.Errorf("rollout=100%% 时应全员可见，实际 %d/%d", len(prev), n)
	}
}

// ---------- 状态读取与刷新 ----------

func TestStore_InitialLoadFailureDoesNotPanic(t *testing.T) {
	// 加载失败时必须"全部模块不可见"而不是 panic 或起不来。
	// 模块是增值功能，核心交易是命脉 —— 这个方向与限流的 fail-closed 刻意相反。
	src := &mutableRaw{err: fmt.Errorf("数据库不存在")}
	s := NewStore(nil, src.load, 0, nil)
	// 同 newTestStore：Store 没有 Close，也不需要 Close。

	if s.Loaded() {
		t.Error("加载失败却报告 Loaded()=true")
	}
	if s.Visible("community", ScopeUser, "x") {
		t.Error("加载失败却有模块可见")
	}
	if s.Status("community") != "" {
		t.Error("加载失败却读出了状态")
	}
}

func TestStore_TTLRetriesAfterInitialLoadFailure(t *testing.T) {
	src := &mutableRaw{err: fmt.Errorf("temporary database outage")}
	s := newTestStore(t, nil, src, 20*time.Millisecond)
	if s.Loaded() {
		t.Fatal("failed initial load unexpectedly marked store loaded")
	}

	src.mu.Lock()
	src.raw = Raw{Modules: []repo.Module{mod("resources", "ext:digital_resources", StatusEnabled, 0)}}
	src.err = nil
	src.mu.Unlock()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if s.Visible("resources", ScopeUser, "u") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("store stayed unloaded after the source recovered; TTL retry did not restore module visibility")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStore_FailedInitializationRetryIsThrottled(t *testing.T) {
	src := &mutableRaw{err: fmt.Errorf("temporary database outage")}
	s := newTestStore(t, nil, src, 20*time.Millisecond)
	if s.Loaded() {
		t.Fatal("failed initial load unexpectedly marked store loaded")
	}
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				_ = s.Visible("resources", ScopeUser, "u")
				time.Sleep(time.Millisecond)
			}
		}
	}()
	waitHits(t, src, 2)
	for i := 0; i < 100; i++ {
		_ = s.Visible("resources", ScopeUser, "u")
	}
	src.mu.Lock()
	got := src.hits
	src.mu.Unlock()
	if got != 2 {
		t.Fatalf("failed module reload was retried before the backoff elapsed: loader calls = %d, want 2", got)
	}
}

func TestStore_TTLRefresh(t *testing.T) {
	// TTL 兜底：pub/sub 丢消息时，快照必须能自愈。
	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusDisabled, 0)},
	}}
	s := newTestStore(t, nil, src, 20*time.Millisecond)

	if s.Visible("community", ScopeUser, "u") {
		t.Fatal("初始应为不可见")
	}

	src.set(Raw{Modules: []repo.Module{mod("community", "ext:content", StatusEnabled, 0)}})

	// 轮询等待后台重载。不用固定 sleep：那样在慢机器上会偶发假红。
	deadline := time.Now().Add(3 * time.Second)
	for {
		if s.Visible("community", ScopeUser, "u") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("TTL 到期后快照没有自愈（等 3 秒仍不可见）")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStore_PubSubInvalidates(t *testing.T) {
	// 用 miniredis 验 pub/sub 真的能让快照立刻更新 ——
	// 这是"运营点一下、其它实例秒级跟上"的唯一保证。
	//
	// 注意：miniredis 在这里只验**行为**（订阅收到消息后会重载），
	// 不验性能。miniredis 的性能读数与真 Redis 方向相反（见项目记忆）。
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusDisabled, 0)},
	}}
	// ttl 给足够长，确保本次更新只可能来自 pub/sub 而不是 TTL 兜底 ——
	// 否则这条断言分不清是谁起的作用，等于没验。
	s := newTestStore(t, rdb, src, time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = s.Subscribe(ctx) }()

	// 等订阅建立（Subscribe 内部会先重载一次，所以 hits 从 1 变成 2 即可判）。
	waitHits(t, src, 2)

	src.set(Raw{Modules: []repo.Module{mod("community", "ext:content", StatusEnabled, 0)}})
	if err := Publish(context.Background(), rdb); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}

	waitHits(t, src, 3)
	if !s.Visible("community", ScopeUser, "u") {
		t.Error("收到广播后快照没有更新")
	}
}

func TestStore_PubSubDropsMessageTTLStillHeals(t *testing.T) {
	// 叠加场景：pub/sub 的消息丢了（连接抖动），TTL 必须兜底。
	// 这条是"两层失效机制"的直接证明 —— 只有一层的话，
	// 另一层永远是未验证的。
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusDisabled, 0)},
	}}
	s := newTestStore(t, rdb, src, 20*time.Millisecond)
	// 不起 Subscribe：模拟"订阅链路整个不存在"的最坏情况。

	src.set(Raw{Modules: []repo.Module{mod("community", "ext:content", StatusEnabled, 0)}})

	deadline := time.Now().Add(3 * time.Second)
	for {
		if s.Visible("community", ScopeUser, "u") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("没有订阅时 TTL 也没有兜底")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// ---------- 容量护栏 ----------

func TestStore_RuleCountWarning(t *testing.T) {
	// 护栏只打日志不拒绝，所以这里验的是"它确实被发现"而不是"它被拦住"。
	// 判据用 hits 而不是捕获日志输出：日志断言脆弱且抓不住"压根没走到那行"。
	src := &mutableRaw{raw: Raw{
		Modules: []repo.Module{mod("community", "ext:content", StatusEnabled, 0)},
	}}
	s := newTestStore(t, nil, src, 0)
	s.warnAt = 3

	for i := 0; i < 10; i++ {
		src.raw.Rules = append(src.raw.Rules,
			rule("community", ScopeUser, fmt.Sprintf("u-%d", i), StatusEnabled))
	}
	if err := s.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !s.warned {
		t.Error("规则数超过护栏却没有置位 warned")
	}

	// 回落后要复位，否则 Warn 每 30s 刷一次，而日志洪水本身就是一种故障。
	src.raw.Rules = nil
	if err := s.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.warned {
		t.Error("规则数回落后 warned 没有复位")
	}
}

// ---------- 小工具 ----------

func waitHits(t *testing.T, src *mutableRaw, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		src.mu.Lock()
		got := src.hits
		src.mu.Unlock()
		if got >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("等待 loader 第 %d 次调用超时（当前 %d）", want, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
