package modules

import (
	"context"
	"errors"
	"hash/fnv"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// 模块状态取值。与 modules 表的 CHECK 约束一一对应。
const (
	StatusEnabled    = "ENABLED"
	StatusDisabled   = "DISABLED"
	StatusDeprecated = "DEPRECATED"
)

// 分域规则的 scope。与 module_rules 表的 CHECK 约束一一对应。
//
// 没有 ScopeAdmin：admin 是平台身份，模块对平台永远全可见 ——
// 否则"把某模块对所有用户灰度"就会连管理员自己都看不到，没法验收。
const (
	ScopeUser     = "user"
	ScopeMerchant = "merchant"
)

// ChangeChannel 是模块状态变更的广播频道。
//
// 用 Redis pub/sub 而不是轮询：运营在后台点一下，其它实例要在**秒级**跟上。
// 轮询 30s 意味着"我明明关了模块，用户还能用半分钟"—— 这个体感差异
// 在需要紧急下线一个出问题的模块时是实质的。
const ChangeChannel = "itiao:modules:changed"

// defaultTTL 是快照的兜底刷新周期。
//
// 为什么在已有 pub/sub 的情况下还要它：pub/sub 的连接会断，go-redis 会重连重订阅，
// 但**重订阅失败的窗口里消息是静默丢失的**。没有 TTL 的话，那个窗口里的变更
// 永远赶不上来，而现象是"我明明改了却没生效"，排查方向会指向数据库而不是订阅。
// 30s 的代价是极端情况下多等 30s，换的是任何丢失都自愈。
const defaultTTL = 30 * time.Second

// defaultWarnRules 是规则总数的容量护栏。
//
// 超过它说明用错了工具：逐用户白名单应该是几千行的量级，
// 真要到十万行，该用的是 rollout_pct（无差别放量）或用户分组表。
// 护栏只打日志不拒绝 —— 拒绝会让一个正在批量导入规则的运营操作半途失败，
// 而那个操作的后果只是内存多几 MB。
const defaultWarnRules = 50_000

// Raw 是从数据库读出的模块状态原文。由调用方（service 层）装配，
// Store 不自己发 SQL —— 这样它可以在测试里用一个假 loader 驱动，
// 不必为每条判定断言连一次数据库。
type Raw struct {
	Modules  []repo.Module
	Features []repo.ModuleFeature
	Rules    []repo.ModuleRule
}

// LoadFunc 读出一份全量模块状态。
type LoadFunc func(ctx context.Context) (Raw, error)

// snapshot 是编译成查找结构的模块状态。
//
// 全部是 map，因为判定发生在每个请求的路径上（moduleGate）。
// pprof 已经证明每请求一次 Redis 往返（364µs）就是 10k QPS 的天花板，
// 所以这里一次库都不能碰。
type snapshot struct {
	status   map[string]string            // moduleKey -> status
	name     map[string]string            // moduleKey -> 展示名
	rollout  map[string]int               // moduleKey -> 0..100
	features map[string]map[string]bool   // moduleKey -> featureKey -> enabled
	rules    map[string]map[string]string // moduleKey -> "scope\x00subject" -> state
	ruleCnt  int
}

// visible 实现可见性判定。顺序即优先级，四步：
//
//  1. 显式规则（最具体，白名单/黑名单）
//  2. 全局已启用
//  3. 灰度分桶（仅 user scope；商户走显式规则，不走百分比）
//  4. 都未命中 → 不可见
//
// 第 3 步只在 status != ENABLED 时生效（由第 2 步先返回保证）。
// 这个次序让"灰度"和"全量"是两个互不干扰的旋钮：
// 灰度 = 保持 DISABLED + 设 rollout_pct；全量 = 置 ENABLED（rollout_pct 被忽略）。
// 若把第 3 步提到第 2 步之前，就会出现"已全量启用但只有 50% 人可见"这种
// 难以向运营解释的状态。
func (sn snapshot) visible(moduleKey, scope, subject string) bool {
	if scope != "" && subject != "" {
		if st, ok := sn.rules[moduleKey][scope+"\x00"+subject]; ok {
			return st == StatusEnabled
		}
	}
	if sn.status[moduleKey] == StatusEnabled {
		return true
	}
	if scope == ScopeUser && subject != "" {
		if pct := sn.rollout[moduleKey]; pct > 0 && bucket(moduleKey, subject) < pct {
			return true
		}
	}
	return false
}

// bucket 把"模块 + 用户"稳定地映射到 0..99。
//
// 用 FNV 哈希而不是随机：同一用户每次必须落在同一个桶里，否则
// 他刷新一次页面社区的入口就消失一次，而这个 bug 在任何单次请求里都复现不了。
//
// 附带一个好性质：调高 rollout_pct 只会**增加**可见用户（桶不变、阈值变松），
// 不会重新洗牌。这一点由 TestStore_RolloutIsMonotonic 钉住。
func bucket(moduleKey, subject string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(moduleKey))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(subject))
	return int(h.Sum32() % 100)
}

// compile 把 DB 原文编译成查找结构。
func compile(raw Raw) snapshot {
	sn := snapshot{
		status:   make(map[string]string, len(raw.Modules)),
		name:     make(map[string]string, len(raw.Modules)),
		rollout:  make(map[string]int, len(raw.Modules)),
		features: make(map[string]map[string]bool, len(raw.Modules)),
		rules:    make(map[string]map[string]string, len(raw.Modules)),
	}
	for _, m := range raw.Modules {
		sn.status[m.Key] = m.Status
		sn.name[m.Key] = m.Name
		sn.rollout[m.Key] = int(m.RolloutPct)
	}
	for _, f := range raw.Features {
		if sn.features[f.ModuleKey] == nil {
			sn.features[f.ModuleKey] = make(map[string]bool)
		}
		sn.features[f.ModuleKey][f.FeatureKey] = f.Enabled
	}
	for _, r := range raw.Rules {
		if sn.rules[r.ModuleKey] == nil {
			sn.rules[r.ModuleKey] = make(map[string]string)
		}
		sn.rules[r.ModuleKey][r.Scope+"\x00"+r.Subject] = r.State
		sn.ruleCnt++
	}
	return sn
}

// Store 是模块状态的内存快照，带 pub/sub 失效与 TTL 兜底。
type Store struct {
	rdb    *redis.Client // 可为 nil：此时只靠 TTL 刷新（测试与无 Redis 场景）
	load   LoadFunc
	ttl    time.Duration
	warnAt int
	logger *slog.Logger

	mu          sync.RWMutex
	snap        snapshot
	loadedAt    time.Time
	nextRetryAt time.Time
	loadedOK    bool
	reloading   bool
	warned      bool
}

// NewStore 构造快照存储并**同步**加载一次。
//
// 同步加载而不是起协程异步加载：服务刚起来的第一个请求就要用模块状态，
// 异步加载会让最早的若干请求打到一份空快照上 —— 现象是"刚重启时模块全是关的"，
// 而这个现象会被归因为模块开关丢了。
//
// 加载失败**不**返回错误，只记日志：模块是增值功能，核心交易是命脉。
// 模块表读不到不该让整个商城起不来。失败时快照为空，等价于全部模块不可见。
func NewStore(rdb *redis.Client, load LoadFunc, ttl time.Duration, logger *slog.Logger) *Store {
	if ttl <= 0 {
		ttl = defaultTTL
	}
	s := &Store{
		rdb:    rdb,
		load:   load,
		ttl:    ttl,
		warnAt: defaultWarnRules,
		logger: logger,
	}
	if err := s.reload(context.Background()); err != nil {
		s.log().Error("模块状态首次加载失败（全部可选模块按不可见处理）", slog.Any("err", err))
	}
	return s
}

func (s *Store) log() *slog.Logger {
	if s.logger == nil {
		return slog.New(slog.DiscardHandler)
	}
	return s.logger
}

// reload 从数据库重新读取并原子替换快照。
func (s *Store) reload(ctx context.Context) error {
	raw, err := s.load(ctx)
	if err != nil {
		s.mu.Lock()
		if !s.loadedOK || time.Since(s.loadedAt) > s.ttl {
			s.nextRetryAt = time.Now().Add(s.ttl)
		}
		s.mu.Unlock()
		return err
	}
	sn := compile(raw)

	s.mu.Lock()
	s.snap = sn
	s.loadedAt = time.Now()
	s.nextRetryAt = time.Time{}
	s.loadedOK = true
	over := sn.ruleCnt > s.warnAt
	// warned 只在跨过阈值时置位、回落后复位：否则这条 Warn 会每 30s 刷一次，
	// 而日志洪水本身就是一种故障（会把真正要看的行冲掉）。
	if over != s.warned {
		s.warned = over
	}
	s.mu.Unlock()

	if over {
		s.log().Warn("模块分域规则数量超过容量护栏",
			slog.Int("rules", sn.ruleCnt), slog.Int("warn_at", s.warnAt),
			slog.String("建议", "改用 rollout_pct 做无差别放量，或建用户分组表"))
	}
	return nil
}

// Visible 判断某个模块对某个调用方可不可见。
func (s *Store) Visible(moduleKey, scope, subject string) bool {
	s.maybeRefresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.visible(moduleKey, scope, subject)
}

// RolloutPct 返回模块的灰度百分比。
func (s *Store) RolloutPct(moduleKey string) int {
	s.maybeRefresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.rollout[moduleKey]
}

// Name 返回模块的展示名。
//
// 名字存在数据库而不是注册表：运营要能改它，而注册表是编译期事实。
// 所以公开的模块清单也必须带上它 —— 否则界面上显示的是内部 key。
func (s *Store) Name(moduleKey string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.name[moduleKey]
}

// FeaturesOf 返回某个模块全部子特性的当前值（拷贝，调用方可改）。
func (s *Store) FeaturesOf(moduleKey string) map[string]bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.snap.features[moduleKey]
	out := make(map[string]bool, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// Reload 立即从数据库重载快照。
//
// 与 pub/sub 的分工：广播通知**其它**实例，本实例在写完库之后直接调它，
// 让紧随其后的 gate 判定立刻用上新状态。只靠广播的话，
// 本次变更后的几个请求仍会读到旧快照。
func (s *Store) Reload(ctx context.Context) error {
	return s.reload(ctx)
}

// FeatureEnabled 判断模块的某个子特性开不开。
//
// 查不到返回 false：子特性不存在等同于没开。这个方向是安全的 ——
// 一个拼错的 featureKey 会让功能不显示，而不会让一个未上线的特性裸奔。
func (s *Store) FeatureEnabled(moduleKey, featureKey string) bool {
	s.maybeRefresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.features[moduleKey][featureKey]
}

// Loaded 报告首次加载是否成功。供 /readyz 之类的探针使用 ——
// 模块状态读不到不该让服务不健康（它不是安全边界），但运维需要看得见。
func (s *Store) Loaded() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.loadedOK
}

// Status 返回模块的**全局**状态，不含分域规则与灰度。
//
// 与 Visible 的分工：这个问题问的是"这个模块本身开没开"，
// 用于依赖检查（模块 A 依赖模块 B，要看 B 是否启用）与管理界面展示。
// 用 Visible 答这个问题是错的 —— 对一个被白名单放行的用户来说 B 可见，
// 但 B 全局仍是关的，此时启用 A 会得到一个"只有个别人能用"的半开状态。
func (s *Store) Status(moduleKey string) string {
	s.maybeRefresh()
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.snap.status[moduleKey]
}

// maybeRefresh 在快照过期时触发一次**后台**重载。
//
// 刻意不阻塞调用方：TTL 到点的那个请求不该为一次全量查询付延迟。
// 代价是极端情况下多服务一份过期快照（≤TTL），而那正是 TTL 语义本身。
// 重载由 reloading flag 保证同一时刻只有一个在跑，不会形成惊群。
func (s *Store) maybeRefresh() {
	if s.ttl <= 0 {
		return
	}
	s.mu.RLock()
	now := time.Now()
	stale := !s.loadedOK || now.Sub(s.loadedAt) > s.ttl
	retryReady := s.nextRetryAt.IsZero() || !now.Before(s.nextRetryAt)
	s.mu.RUnlock()
	if !stale || !retryReady {
		return
	}

	s.mu.Lock()
	// 双重检查：等锁的这段时间里可能已经有人重载完了，或者另一个
	// caller 已为失败后的 TTL 重试设置了冷却时间。
	now = time.Now()
	stale = !s.loadedOK || now.Sub(s.loadedAt) > s.ttl
	retryReady = s.nextRetryAt.IsZero() || !now.Before(s.nextRetryAt)
	if s.reloading || !stale || !retryReady {
		s.mu.Unlock()
		return
	}
	s.reloading = true
	s.mu.Unlock()

	go func() {
		defer func() {
			s.mu.Lock()
			s.reloading = false
			s.mu.Unlock()
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.reload(ctx); err != nil {
			s.log().Error("模块状态 TTL 重载失败（继续使用上一份快照）", slog.Any("err", err))
		}
	}()
}

// Subscribe 监听变更广播直到 ctx 结束。
//
// 返回错误只表示"这条订阅链路断了"，调用方应记录并决定是否重试 ——
// Store 自己不重试，因为 TTL 已经兜底，重试只会让日志更难读。
//
// rdb 为 nil 时立即返回（无 Redis 的场景，例如单元测试）。
func (s *Store) Subscribe(ctx context.Context) error {
	if s.rdb == nil {
		return nil
	}
	pub := s.rdb.Subscribe(ctx, ChangeChannel)
	defer func() { _ = pub.Close() }()

	// 订阅建立后立刻重载一次：订阅成功之前可能已经有变更发生过了。
	// 没有这一步，会出现"我改了配置、订阅才连上，于是这次变更被跳过"的窗口。
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err := s.reload(rctx)
	cancel()
	if err != nil {
		s.log().Error("订阅建立后的首次重载失败", slog.Any("err", err))
	}

	ch := pub.Channel()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case _, ok := <-ch:
			if !ok {
				return errors.New("模块状态订阅通道已关闭")
			}
			mctx, mcancel := context.WithTimeout(ctx, 5*time.Second)
			if err := s.reload(mctx); err != nil {
				s.log().Error("收到模块变更广播后重载失败", slog.Any("err", err))
			}
			mcancel()
		}
	}
}

// Publish 广播一次模块状态变更。
//
// 由 service 层在写完数据库后调用，Store 自己不提供写入路径 ——
// 否则"改状态"这件事就有了两个入口，而 pub/sub 的时序
// （必须先落库再广播）只有一个正确顺序。
func Publish(ctx context.Context, rdb *redis.Client) error {
	if rdb == nil {
		return nil
	}
	return rdb.Publish(ctx, ChangeChannel, "changed").Err()
}

// ScopeForRole 把角色映射到分域规则的 scope。
//
// admin 映射到空串：平台身份不参与分域，否则"对 10% 用户灰度"会连管理员
// 自己都看不到，这个功能就没法验收。
func ScopeForRole(role string) string {
	switch role {
	case "user":
		return ScopeUser
	case "merchant":
		return ScopeMerchant
	default:
		return ""
	}
}

// isSegmentBoundary 判断 path 是否落在 prefix 的段边界内。
// 供 httpapi 侧复用（门禁要先确认路径真的属于这个模块，再问可不可见）。
func IsUnderPrefix(path, prefix string) bool {
	if prefix == "" {
		return false
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}
