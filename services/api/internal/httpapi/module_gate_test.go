package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
	"github.com/tutic/itiao-mall/services/api/internal/repo"
)

// gateModule 是 moduleGate 测试用的模块声明。
// 与 modules 包里的 fakeModule 不能共用：那是 internal 测试替身，
// 跨包复用会把"注册表的校验规则"和"中间件的行为"耦合在一起。
type gateModule struct {
	key    string
	prefix string
}

func (m gateModule) Key() string                         { return m.key }
func (m gateModule) Capability() string                  { return "ext:" + m.key }
func (m gateModule) Version() string                     { return "1.0.0" }
func (m gateModule) DependsOn() []string                 { return nil }
func (m gateModule) Tables() []string                    { return nil }
func (m gateModule) RoutePrefix() string                 { return m.prefix }
func (m gateModule) Features() []modules.FeatureSpec     { return nil }
func (m gateModule) ValidateConfig(map[string]any) error { return nil }
func (m gateModule) FrontendManifest() *modules.FrontendEntry {
	return nil
}

// gateRaw 是可在测试里改来改去的模块状态源。
type gateRaw struct {
	mu   sync.Mutex
	raw  modules.Raw
	hits int
}

func (g *gateRaw) load(context.Context) (modules.Raw, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hits++
	return g.raw, nil
}

func (g *gateRaw) set(r modules.Raw) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.raw = r
}

func gateMod(key, capability, status string, rollout int) repo.Module {
	return repo.Module{Key: key, Capability: capability, Name: key, Status: status, RolloutPct: int16(rollout)}
}

func gateRule(module, scope, subject, state string) repo.ModuleRule {
	return repo.ModuleRule{ModuleKey: module, Scope: scope, Subject: subject, State: state}
}

// newGateHarness 搭一套"注册表 + 快照 + 中间件"的最小环境。
// 返回的 handler 每次请求前把 reached 复位，用例据此判断
// "放行"究竟是走到了终点，还是中间件自己伪造了一个 200。
func newGateHarness(t *testing.T, rdb *redis.Client, src *gateRaw, ttl time.Duration) (http.Handler, *bool, *modules.Store) {
	t.Helper()

	reg, err := modules.NewRegistry(
		gateModule{key: "community", prefix: "/api/v1/community"},
		gateModule{key: "video", prefix: "/api/v1/video"},
	)
	if err != nil {
		t.Fatalf("构造注册表失败: %v", err)
	}

	store := modules.NewStore(rdb, src.load, ttl, nil)

	reached := false
	final := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("核心内容"))
	})

	h := moduleGate(store, reg)(final)
	wrapped := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached = false
		h.ServeHTTP(w, r)
	})
	return wrapped, &reached, store
}

// do 发一次请求。claims 为 nil 表示匿名。
func do(t *testing.T, h http.Handler, method, path string, claims *auth.Claims) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if claims != nil {
		req = req.WithContext(auth.WithClaims(req.Context(), claims))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const (
	alice = "11111111-1111-1111-1111-111111111111"
	bob   = "22222222-2222-2222-2222-222222222222"
	m1    = "33333333-3333-3333-3333-333333333333"
	m2    = "44444444-4444-4444-4444-444444444444"
)

func userClaims(id string) *auth.Claims {
	return &auth.Claims{UserID: id, Role: "user"}
}
func merchantClaims(id string) *auth.Claims {
	return &auth.Claims{UserID: id, Role: "merchant"}
}
func adminClaims(id string) *auth.Claims {
	return &auth.Claims{UserID: id, Role: "admin"}
}

// ---------- 核心路径必须零成本通过 ----------

func TestModuleGate_CorePathPassesThrough(t *testing.T) {
	// 绝大多数请求不走任何模块。这一枪必须 cheapest：一次 map 未命中就放行。
	// 正向控制：核心路径不仅要放行，还必须真的走到终点 handler ——
	// 否则"中间件返回 200 但没调 next"也能让状态码断言变绿。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 0),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	for _, p := range []string{
		"/api/v1/products",
		"/api/v1/products/abc/comments",
		"/api/v1/orders",
		"/api/v1/auth/merchant/login",
		"/api/v1/communityx", // 段边界：不是 community 的子路径
		"/healthz",
		"/",
	} {
		rec := do(t, h, http.MethodGet, p, nil)
		if rec.Code != http.StatusOK || rec.Body.String() != "核心内容" {
			t.Errorf("核心路径 %s 被门禁拦了：%d %q", p, rec.Code, rec.Body.String())
		}
		if !*reached {
			t.Errorf("核心路径 %s 状态码是 200 却没走到终点 handler（中间件伪造了响应）", p)
		}
	}
}

// ---------- 全局开关 ----------

func TestModuleGate_EnabledModuleVisibleToEveryone(t *testing.T) {
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusEnabled, 0),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	for _, c := range []struct {
		name   string
		path   string
		claims *auth.Claims
	}{
		{"匿名", "/api/v1/community/posts", nil},
		{"用户", "/api/v1/community/posts", userClaims(alice)},
		{"商户", "/api/v1/community/posts", merchantClaims(m1)},
		{"管理员", "/api/v1/community/posts", adminClaims("admin-1")},
	} {
		rec := do(t, h, http.MethodGet, c.path, c.claims)
		if rec.Code != http.StatusOK {
			t.Errorf("%s 访问已启用模块得到 %d，想要 200", c.name, rec.Code)
		}
		if !*reached {
			t.Errorf("%s 访问已启用模块没有走到终点 handler", c.name)
		}
	}
}

func TestModuleGate_DisabledModuleReturns404(t *testing.T) {
	// 关掉的模块回 404 而不是 403：403 会确认"这个功能存在，只是你不配用"，
	// 等于把模块清单变成一个存在性探测接口。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 0),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("禁用模块返回 %d，想要 404", rec.Code)
	}
	// 404 必须是门禁发的，不是终点 handler 自己回的 —— 否则
	// "模块其实被放行了、只是 handler 坏了"也会让这条断言变绿。
	if *reached {
		t.Error("模块不可见时却走到了终点 handler")
	}
	// 响应形状必须与其它错误一致（都是 WriteProblem 出的 Problem JSON），
	// 否则前端要分两套解析。Content-Type 实测是 application/json ——
	// 别按 RFC7807 的字面猜成 problem+json，那会让这条断言永远红。
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("404 的 Content-Type = %q，想要 application/json", ct)
	}
	// 错误体不能泄露模块是否存在 —— 固定标题，不含 key，也没有 detail。
	// （ErrNotFound 没有 UserFacing 文案，detail 字段应整体缺席。）
	body := rec.Body.String()
	if strings.Contains(body, "community") {
		t.Errorf("404 响应体泄露了模块 key：%s", body)
	}
	if strings.Contains(body, `"detail"`) {
		t.Errorf("404 响应体带了 detail：%s", body)
	}
	if !strings.Contains(body, `"status":404`) {
		t.Errorf("404 响应体不是 Problem 形状：%s", body)
	}
}

// ---------- 分域规则 ----------

func TestModuleGate_WhitelistRuleBeatsGlobalDisable(t *testing.T) {
	src := &gateRaw{raw: modules.Raw{
		Modules: []repo.Module{gateMod("community", "ext:community", modules.StatusDisabled, 0)},
		Rules: []repo.ModuleRule{
			gateRule("community", modules.ScopeUser, alice, modules.StatusEnabled),
			gateRule("community", modules.ScopeMerchant, m1, modules.StatusEnabled),
		},
	}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusOK {
		t.Errorf("白名单用户得到 %d，想要 200", rec.Code)
	} else if !*reached {
		t.Error("白名单用户没有走到终点 handler")
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", merchantClaims(m1)); rec.Code != http.StatusOK {
		t.Errorf("白名单商户得到 %d，想要 200", rec.Code)
	} else if !*reached {
		t.Error("白名单商户没有走到终点 handler")
	}
	// 没在名单里的人必须仍然 404 —— 只测"放行的放行了"抓不到"规则被全局滥用"。
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(bob)); rec.Code != http.StatusNotFound {
		t.Errorf("非白名单用户得到 %d，想要 404", rec.Code)
	} else if *reached {
		t.Error("非白名单用户却走到了终点 handler")
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", merchantClaims(m2)); rec.Code != http.StatusNotFound {
		t.Errorf("非白名单商户得到 %d，想要 404", rec.Code)
	} else if *reached {
		t.Error("非白名单商户却走到了终点 handler")
	}
}

func TestModuleGate_BlacklistRuleBeatsGlobalEnable(t *testing.T) {
	// 全局开着也要能把单个人挡掉。反向操作同样要有牙。
	src := &gateRaw{raw: modules.Raw{
		Modules: []repo.Module{gateMod("community", "ext:community", modules.StatusEnabled, 0)},
		Rules:   []repo.ModuleRule{gateRule("community", modules.ScopeUser, alice, modules.StatusDisabled)},
	}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusNotFound {
		t.Errorf("黑名单用户得到 %d，想要 404", rec.Code)
	} else if *reached {
		t.Error("黑名单用户却走到了终点 handler")
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(bob)); rec.Code != http.StatusOK {
		t.Errorf("未被拉黑的用户得到 %d，想要 200", rec.Code)
	} else if !*reached {
		t.Error("未被拉黑的用户没有走到终点 handler")
	}
}

func TestModuleGate_MerchantScopeNotAffectedByRollout(t *testing.T) {
	// 灰度百分比只作用于 user scope。商户被 rollout 放到 100% 就意味着
	// "给全部商户开了模块"，而运营想过的只是"给用户看看"。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 100),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", merchantClaims(m1)); rec.Code != http.StatusNotFound {
		t.Errorf("rollout=100%% 却放行了商户：%d", rec.Code)
	} else if *reached {
		t.Error("商户被 rollout 放行了")
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusOK {
		t.Errorf("rollout=100%% 却没放行用户：%d", rec.Code)
	} else if !*reached {
		t.Error("用户被 rollout 挡住却没有真正走到终点")
	}
}

func TestModuleGate_AdminNeverRuled(t *testing.T) {
	// admin 映射到空 scope，永远走全局判定。否则灰度连管理员自己都挡住，
	// 这个功能就没法在后台验收。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusEnabled, 0),
	}}}
	h, reached, store := newGateHarness(t, nil, src, 0)

	// 全局开着：管理员可见（这条与普通用户无区别，钉住的是"不会被规则误伤"）。
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", adminClaims("admin-1")); rec.Code != http.StatusOK {
		t.Errorf("全局启用时管理员得到 %d，想要 200", rec.Code)
	} else if !*reached {
		t.Error("管理员没有走到终点 handler")
	}

	// 全局关着：管理员同样不可见 —— "永不被规则管"指的是不被**分域规则**管，
	// 不是"模块关了他还能进"。若这里放行，后台会在模块下线后仍能打开它的页面，
	// 而报的错来自一个已经不存在的数据源。
	src.set(modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 0),
	}})
	if err := store.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", adminClaims("admin-1")); rec.Code != http.StatusNotFound {
		t.Errorf("全局关闭时管理员得到 %d，想要 404", rec.Code)
	}
}

func TestModuleGate_AdminNotAffectedByUserRules(t *testing.T) {
	// 只有 user scope 的规则存在时，admin 必须完全不受影响。
	// 把 alice 拉黑不影响 admin-1，也不影响 bob。
	src := &gateRaw{raw: modules.Raw{
		Modules: []repo.Module{gateMod("community", "ext:community", modules.StatusEnabled, 0)},
		Rules:   []repo.ModuleRule{gateRule("community", modules.ScopeUser, alice, modules.StatusDisabled)},
	}}
	h, _, store := newGateHarness(t, nil, src, 0)

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", adminClaims("admin-1")); rec.Code != http.StatusOK {
		t.Errorf("user 规则波及了管理员：%d", rec.Code)
	}

	// 上面那条**抓不到 scope 映射错**：admin-1 本来就不匹配 alice 的规则，
	// 哪怕 ScopeForRole 把 admin 错映射成 ScopeUser，这条断言照样绿。
	//
	// 真正会咬人的形态是「规则的主体恰好就是管理员自己的 UserID」——
	// 因为 moduleGate 传的是 claims.UserID，而 admin 账号同样有一个 UserID。
	// 错映射成 ScopeUser 之后，这条规则就会命中管理员，把他挡在门外。
	// 那不是理论问题：运营给某个 ID 拉黑，而那个 ID 恰好是某个管理员账号。
	src.set(modules.Raw{
		Modules: []repo.Module{gateMod("community", "ext:community", modules.StatusEnabled, 0)},
		Rules: []repo.ModuleRule{
			gateRule("community", modules.ScopeUser, alice, modules.StatusDisabled),
			gateRule("community", modules.ScopeUser, "admin-1", modules.StatusDisabled),
		},
	})
	if err := store.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", adminClaims("admin-1")); rec.Code != http.StatusOK {
		t.Errorf("以管理员自己的 UserID 为主体的 user 规则把他挡住了：%d（scope 映射被写错了）", rec.Code)
	}
}

// ---------- 灰度 ----------

func TestModuleGate_RolloutBucketStable(t *testing.T) {
	// 同一用户两次请求必须得到同一个答案。桶不稳定时，
	// 他刷新一次页面入口就消失一次，而单次请求里复现不了。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 50),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 0)

	for i := 0; i < 100; i++ {
		id := strings.Repeat("a", 8) + "-" + itoa(i)
		first := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(id)).Code
		firstReached := *reached
		// 状态码与"是否走到终点"必须同向：稳定的 404 配稳定的放行
		// 也是坏的（说明判定在变，只是两次都落在同一侧）。
		if (first == http.StatusOK) != firstReached {
			t.Fatalf("用户 %s：状态码 %d 与是否到达终点 %v 不一致", id, first, firstReached)
		}
		for rep := 0; rep < 3; rep++ {
			again := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(id)).Code
			if again != first || *reached != firstReached {
				t.Fatalf("用户 %s 的第 %d 次请求得到 %d/%v，第一次是 %d/%v（分桶不稳定）",
					id, rep+2, again, *reached, first, firstReached)
			}
		}
	}
}

// ---------- 快照刷新 ----------

func TestModuleGate_TTLHealsAfterChange(t *testing.T) {
	// pub/sub 不在场时，TTL 必须让门禁自己跟上数据库。
	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 0),
	}}}
	h, reached, _ := newGateHarness(t, nil, src, 20*time.Millisecond)

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusNotFound {
		t.Fatalf("初始应为 404，得到 %d", rec.Code)
	}

	src.set(modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusEnabled, 0),
	}})

	deadline := time.Now().Add(3 * time.Second)
	for {
		code := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)).Code
		if code == http.StatusOK {
			if !*reached {
				t.Error("TTL 自愈后状态码是 200 却没走到终点 handler")
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("TTL 到期后门禁没有自愈（等 3 秒仍 404）")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestModuleGate_PubSubHeals(t *testing.T) {
	// 这是"运营点一下、其它实例秒级跟上"的唯一保证。
	// ttl 给一小时，确保更新只可能来自广播而不是 TTL 兜底 ——
	// 否则这条断言分不清是谁起的作用，等于没验。
	//
	// miniredis 在这里只验行为，不验性能（见项目记忆：miniredis 的性能读数
	// 与真 Redis 方向相反）。
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	src := &gateRaw{raw: modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusDisabled, 0),
	}}}
	h, reached, store := newGateHarness(t, rdb, src, time.Hour)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = store.Subscribe(ctx) }()

	// 等订阅建立（Subscribe 内部先重载一次）。
	waitGateHits(t, src, 2)

	src.set(modules.Raw{Modules: []repo.Module{
		gateMod("community", "ext:community", modules.StatusEnabled, 0),
	}})
	if err := modules.Publish(context.Background(), rdb); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}

	waitGateHits(t, src, 3)
	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusOK {
		t.Errorf("收到广播后门禁没有放行：%d", rec.Code)
	} else if !*reached {
		t.Error("收到广播后状态码是 200 却没走到终点 handler")
	}
}

func TestModuleGate_StoreLoadFailureMeansInvisible(t *testing.T) {
	// 模块状态读不到时全部不可见，服务照常起。
	// 方向与限流的 fail-closed 刻意相反：模块是增值功能，核心交易是命脉。
	reg, err := modules.NewRegistry(gateModule{key: "community", prefix: "/api/v1/community"})
	if err != nil {
		t.Fatal(err)
	}
	store := modules.NewStore(nil, func(context.Context) (modules.Raw, error) {
		return modules.Raw{}, context.DeadlineExceeded
	}, 0, nil)

	h := moduleGate(store, reg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("加载失败时不该到达终点 handler")
	}))

	if rec := do(t, h, http.MethodGet, "/api/v1/community/posts", userClaims(alice)); rec.Code != http.StatusNotFound {
		t.Errorf("加载失败时得到 %d，想要 404", rec.Code)
	}
	// 核心路径必须仍然畅通 —— 这一条才是"模块故障不拖垮交易"的真正断言。
	core := moduleGate(store, reg)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	if rec := do(t, core, http.MethodGet, "/api/v1/products", nil); rec.Code != http.StatusOK {
		t.Errorf("加载失败时核心路径被拦：%d", rec.Code)
	}
}

// ---------- 小工具 ----------

func waitGateHits(t *testing.T, src *gateRaw, want int) {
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

// itoa 避免为一个小工具引 strconv（本文件只用它拼一个 UUID 形态的串）。
func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var buf [8]byte
	pos := len(buf)
	for i > 0 {
		pos--
		buf[pos] = byte('0' + i%10)
		i /= 10
	}
	return string(buf[pos:])
}
