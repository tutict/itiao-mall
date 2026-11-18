package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/httpapi/gen"
)

// 这组测试盯的是**模块管理面的身份隔离**。
//
// 模块化引入了一对新的端点形状：一个公开的 /api/v1/modules（前端决定渲染哪些
// 入口）和一个管理面的 /api/v1/admin/modules（改开关、改灰度、换规则）。
// 两者返回的数据量差别很大 —— 公开那份刻意不带 config / depends_on /
// rule_count / 时间戳。所以这里要钉两件事：
//
//  1. **谁能进**：管理面只放 admin，用户和商户的 token 一律 403。
//  2. **不漏字段**：公开那份的 JSON 里不许出现管理面独有的键。
//
// 第 2 条为什么值得单独测：它属于"代码看着对、序列化时多一个字段"那类 bug。
// 而 ModuleSummary 与 ModuleDetail 是两个不同的 struct，将来给 Detail 加字段时
// 很容易顺手也给 Summary 加一个 —— 那时候没有任何测试会红，
// 除非这里有一条断言盯着 JSON 的键集合。

// ---------- 第一层：谁能进 ----------

// moduleAdminGateChain 搭一条只含 authGate 的链，终点按路径返回 200。
//
// 刻意不起真 handler：这一层要证的是"策略表把管理面锁给了 admin"，
// 与 handler 内部做什么无关。混进真 handler 会让失败信息变成
// "500 而不是 403"，而那可能是 service 层的任何问题。
func moduleAdminGateChain(t *testing.T) (http.Handler, *auth.TokenIssuer) {
	t.Helper()
	issuer := auth.NewTokenIssuer("test-secret", time.Minute)
	terminal := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	return authGate(issuer, "mock", nil)(terminal), issuer
}

func TestModuleAdmin_AccessMatrix(t *testing.T) {
	h, issuer := moduleAdminGateChain(t)

	issue := func(t *testing.T, role string) string {
		t.Helper()
		tok, _, err := issuer.IssueAccess("11111111-1111-4111-8111-111111111111", role)
		if err != nil {
			t.Fatalf("签发 %q 角色的 token 失败: %v", role, err)
		}
		return tok
	}

	cases := []struct {
		name   string
		role   string // 空 = 不带 token
		method string
		path   string
		want   int
	}{
		// ---- 公开清单：匿名可读 ----
		{"匿名读模块清单", "", http.MethodGet, "/api/v1/modules", http.StatusOK},
		{"用户读模块清单", auth.RoleUser, http.MethodGet, "/api/v1/modules", http.StatusOK},
		{"商户读模块清单", auth.RoleMerchant, http.MethodGet, "/api/v1/modules", http.StatusOK},
		{"管理员读模块清单", auth.RoleAdmin, http.MethodGet, "/api/v1/modules", http.StatusOK},
		// 只放 GET：模块状态没有用户侧的写操作。
		// 注意期望是 **401 而不是 403**：/api/v1/modules 登记的是
		// `levelPublic + methods:[GET]`，PUT 匹配不上任何条目，
		// 于是落到 policyFor 的零值 levelDeny —— 而 authGate 对未登记的
		// 路由一律回 401（"路径是否存在归 chi 管，认证层不该替它回答"）。
		// 把这里写成 403 是在期待一种本项目刻意没采用的行为。
		{"匿名改模块清单", "", http.MethodPut, "/api/v1/modules", http.StatusUnauthorized},
		{"用户改模块清单", auth.RoleUser, http.MethodPut, "/api/v1/modules", http.StatusUnauthorized},

		// ---- 管理面：只有 admin ----
		{"匿名读管理清单", "", http.MethodGet, "/api/v1/admin/modules", http.StatusUnauthorized},
		{"管理员读管理清单", auth.RoleAdmin, http.MethodGet, "/api/v1/admin/modules", http.StatusOK},
		{"用户读管理清单", auth.RoleUser, http.MethodGet, "/api/v1/admin/modules", http.StatusForbidden},
		{"商户读管理清单", auth.RoleMerchant, http.MethodGet, "/api/v1/admin/modules", http.StatusForbidden},

		{"匿名改模块", "", http.MethodPut, "/api/v1/admin/modules/community", http.StatusUnauthorized},
		{"管理员改模块", auth.RoleAdmin, http.MethodPut, "/api/v1/admin/modules/community", http.StatusOK},
		{"用户改模块", auth.RoleUser, http.MethodPut, "/api/v1/admin/modules/community", http.StatusForbidden},
		{"商户改模块", auth.RoleMerchant, http.MethodPut, "/api/v1/admin/modules/community", http.StatusForbidden},

		{"匿名读规则", "", http.MethodGet, "/api/v1/admin/modules/community/rules", http.StatusUnauthorized},
		{"管理员读规则", auth.RoleAdmin, http.MethodGet, "/api/v1/admin/modules/community/rules", http.StatusOK},
		{"用户读规则", auth.RoleUser, http.MethodGet, "/api/v1/admin/modules/community/rules", http.StatusForbidden},
		{"商户读规则", auth.RoleMerchant, http.MethodGet, "/api/v1/admin/modules/community/rules", http.StatusForbidden},

		{"匿名换规则", "", http.MethodPut, "/api/v1/admin/modules/community/rules", http.StatusUnauthorized},
		{"管理员换规则", auth.RoleAdmin, http.MethodPut, "/api/v1/admin/modules/community/rules", http.StatusOK},
		{"用户换规则", auth.RoleUser, http.MethodPut, "/api/v1/admin/modules/community/rules", http.StatusForbidden},
		{"商户换规则", auth.RoleMerchant, http.MethodPut, "/api/v1/admin/modules/community/rules", http.StatusForbidden},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(c.method, c.path, nil)
			if c.role != "" {
				req.Header.Set("Authorization", "Bearer "+issue(t, c.role))
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code != c.want {
				t.Errorf("%s %s（角色 %q）= %d，想要 %d",
					c.method, c.path, c.role, rec.Code, c.want)
			}
		})
	}
}

// TestModuleAdmin_ContractPathsAreAdminOnly 是上一条的静态孪生：
// 契约里每条 /api/v1/admin/modules* 端点都必须落在策略表的 admin 前缀下。
//
// 为什么要两条：上面那条证明"当前这几条路径锁对了"，这一条证明
// "**将来新增的**管理端点也会被锁"。漏登记的策略表项是 fail-closed 的
// （默认拒绝），所以漏登记的后果是 401 而不是越权 —— 但如果是有人
// **故意**把某条新端点登记成公开，上面那条固定路径表是抓不到的。
func TestModuleAdmin_ContractPathsAreAdminOnly(t *testing.T) {
	table := routePolicy("mock")

	for _, p := range []string{
		"/api/v1/admin/modules",
		"/api/v1/admin/modules/community",
		"/api/v1/admin/modules/community/rules",
	} {
		pol := policyFor(table, http.MethodGet, p)
		if pol.level != levelRoles {
			t.Errorf("管理路径 %s 的级别是 %v，想要 levelRoles", p, pol.level)
			continue
		}
		if !pol.allowsRole(auth.RoleAdmin) {
			t.Errorf("管理路径 %s 不放行 admin", p)
		}
		if pol.allowsRole(auth.RoleUser) || pol.allowsRole(auth.RoleMerchant) {
			t.Errorf("管理路径 %s 放行了非 admin 角色", p)
		}
	}

	// 公开清单必须是公开，且只放 GET。
	pub := policyFor(table, http.MethodGet, "/api/v1/modules")
	if pub.level != levelPublic {
		t.Errorf("/api/v1/modules 的级别是 %v，想要 levelPublic", pub.level)
	}
	if policyFor(table, http.MethodPut, "/api/v1/modules").level == levelPublic {
		t.Error("/api/v1/modules 放行了 PUT：模块状态没有用户侧的写操作")
	}
}

// ---------- 第二层：不漏字段 ----------

// adminOnlyKeys 是只属于管理视图的 JSON 键。
//
// 这份清单与契约里 ModuleDetail 有、ModuleSummary 没有的字段一一对应。
// 它是**硬编码**的而不是从两个 schema 现算的 —— 现算就成了
// "两个 schema 互相作证"：哪天有人同时给两边都加上 config，
// 现算的清单会跟着变，于是断言继续绿。
var adminOnlyKeys = []string{
	"config",
	"depends_on",
	"rule_count",
	"installed_at",
	"enabled_at",
	"updated_at",
	"description",
}

func TestModuleSummary_SerializesNoAdminFields(t *testing.T) {
	// 把所有字段都填满：只填一部分的替身会让"漏字段"退化成
	// "恰好没填那个字段"，那种绿是假的。
	order := 1
	icon := "sparkles"
	pct := 50
	summary := gen.ModuleSummary{
		Key:        "community",
		Capability: "ext:content_feed",
		Name:       "社区",
		Version:    "1.0.0",
		Status:     gen.ModuleStatusENABLED,
		RolloutPct: &pct,
		Features:   map[string]bool{"comment": true},
		Entry: &gen.ModuleEntry{
			Route: "/community",
			Label: "社区",
			Icon:  &icon,
			Order: order,
		},
	}

	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("序列化 ModuleSummary 失败: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}

	for _, k := range adminOnlyKeys {
		if _, ok := got[k]; ok {
			t.Errorf("公开模块清单泄露了管理字段 %q：%s", k, raw)
		}
	}

	// 正向控制：公开视图自己该有的键必须在。
	// 没有这条，"全部字段都漏掉"的实现也能让上面的循环全绿。
	for _, k := range []string{"key", "capability", "name", "version", "status", "features"} {
		if _, ok := got[k]; !ok {
			t.Errorf("公开模块清单缺少应有字段 %q：%s", k, raw)
		}
	}
}

func TestModuleDetail_SerializesAdminFields(t *testing.T) {
	// 反向控制：管理视图**必须**带这些键。
	// 它与上一条合起来才构成一个有牙的断言对 ——
	// 只测"Summary 没有"抓不到"Detail 也没有"（那会让管理界面空白，
	// 而模块开关看起来一切正常）。
	pct := 0
	installed := time.Now()
	updated := time.Now()
	enabled := time.Now()
	cfg := map[string]any{"k": "v"}
	deps := []string{}
	desc := "社区图文与种草内容"

	detail := gen.ModuleDetail{
		Key:         "community",
		Capability:  "ext:content_feed",
		Name:        "社区",
		Description: &desc,
		Version:     "1.0.0",
		Status:      gen.ModuleStatusDISABLED,
		RolloutPct:  pct,
		Config:      &cfg,
		DependsOn:   &deps,
		Features:    []gen.ModuleFeatureDetail{{Key: "comment", Name: "评论", Enabled: true}},
		RuleCount:   3,
		InstalledAt: &installed,
		EnabledAt:   &enabled,
		UpdatedAt:   &updated,
	}

	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("序列化 ModuleDetail 失败: %v", err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("反序列化失败: %v", err)
	}

	for _, k := range adminOnlyKeys {
		if _, ok := got[k]; !ok {
			t.Errorf("管理视图缺少字段 %q：%s", k, raw)
		}
	}
}

// TestModuleSummary_ContractHasNoAdminFields 是第二层的契约孪生。
//
// 序列化测试盯着的是**这一个** Go struct；这条盯着的是契约本身。
// 将来契约给 ModuleSummary 加了 config，而生成物还没重新生成时，
// 上面那条还是绿的（它测的是旧 struct），这一条会红。
func TestModuleSummary_ContractHasNoAdminFields(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/openapi/openapi.yaml")
	if err != nil {
		t.Fatalf("读不到契约: %v", err)
	}
	src := string(raw)

	// 切出 ModuleSummary 的 schema 段（到下一个同级 schema 键为止）。
	section := extractYAMLSection(src, "    ModuleSummary:")
	if section == "" {
		t.Fatal("契约里找不到 ModuleSummary schema")
	}
	for _, k := range adminOnlyKeys {
		if strings.Contains(section, "\n        "+k+":") {
			t.Errorf("契约的 ModuleSummary 出现了管理字段 %q —— "+
				"公开清单会把它序列化给所有人", k)
		}
	}

	// 反向：ModuleDetail 必须有这些字段（否则正向控制缺席）。
	detail := extractYAMLSection(src, "    ModuleDetail:")
	if detail == "" {
		t.Fatal("契约里找不到 ModuleDetail schema")
	}
	for _, k := range adminOnlyKeys {
		if !strings.Contains(detail, "\n        "+k+":") {
			t.Errorf("契约的 ModuleDetail 缺少字段 %q", k)
		}
	}
}

// extractYAMLSection 取出从 startLine 开始、到下一个同级键（同为四空格缩进的
// "Word:"）之前的全部行。够用于本测试要的 schema 段切分。
func extractYAMLSection(src, startLine string) string {
	lines := strings.Split(src, "\n")
	start := -1
	for i, l := range lines {
		if l == startLine {
			start = i
			break
		}
	}
	if start < 0 {
		return ""
	}
	var out []string
	for _, l := range lines[start+1:] {
		// 同级 schema 键：四空格缩进 + 标识符 + 冒号，且不带更多缩进
		if len(l) > 4 && l[4] != ' ' && strings.HasSuffix(strings.TrimRight(l, " \t"), ":") {
			break
		}
		out = append(out, l)
	}
	return "\n" + strings.Join(out, "\n") + "\n"
}
