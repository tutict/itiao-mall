package modules

import (
	"strings"
	"testing"
)

// fakeModule 是测试用的模块声明。字段全导出，方便各用例按需构造。
type fakeModule struct {
	key        string
	capability string
	version    string
	dependsOn  []string
	tables     []string
	prefix     string
	features   []FeatureSpec
	entry      *FrontendEntry
	cfgErr     error
}

func (m fakeModule) Key() string                         { return m.key }
func (m fakeModule) Capability() string                  { return m.capability }
func (m fakeModule) Version() string                     { return m.version }
func (m fakeModule) DependsOn() []string                 { return m.dependsOn }
func (m fakeModule) Tables() []string                    { return m.tables }
func (m fakeModule) RoutePrefix() string                 { return m.prefix }
func (m fakeModule) Features() []FeatureSpec             { return m.features }
func (m fakeModule) ValidateConfig(map[string]any) error { return m.cfgErr }
func (m fakeModule) FrontendManifest() *FrontendEntry    { return m.entry }

func okModule(key, capability, prefix string) fakeModule {
	return fakeModule{
		key:        key,
		capability: capability,
		version:    "1.0.0",
		prefix:     prefix,
		features:   []FeatureSpec{{Key: "f1", Name: "特性一"}},
	}
}

// ---------- validate ----------

func TestValidate_RejectsCorePrefixOverlap(t *testing.T) {
	// 这条是全文最重要的一条：模块占用核心前缀时，模块一关就把核心功能一起关掉，
	// 现象是"商城突然没有商品了"，而排查方向会完全指错。
	//
	// 用例从 corePrefixes 现算而不是写死：往清单里加新前缀时，这里自动跟着长，
	// 不会出现"清单加了 9 条、测试只查 4 条"的静默缺口。
	// 每个用例的 key 取前缀末段 —— 因为 validate 先查"前缀必须等于 /api/v1/<key>"，
	// key 不对时会在更早的分支返回，核心前缀那条根本走不到（第一版就是这么写错的，
	// 四个用例全在测前缀-key 校验，核心重叠分支一次都没执行）。
	for _, cp := range corePrefixes {
		seg := cp[strings.LastIndex(cp, "/")+1:]
		t.Run(seg, func(t *testing.T) {
			m := okModule(seg, "ext:x", cp)
			err := validate(m)
			if err == nil {
				t.Fatalf("核心前缀 %q 被模块占用却被接受了", cp)
			}
			if !strings.Contains(err.Error(), "核心") {
				t.Errorf("错误信息没说清是核心前缀冲突：%v", err)
			}
		})

		// 更深一层的子路径同样算占用：模块声明 /api/v1/products/x，
		// moduleGate 会连 /api/v1/products 一起罩住。
		t.Run(seg+"_deep", func(t *testing.T) {
			deep := okModule(seg+"_x", "ext:x", cp+"/x")
			// 前缀与 key 不一致会先被拒，这里要的是"更深的模块占用核心前缀"，
			// 所以把 key 也改成一致的畸形值不行 —— 直接断言被拒即可，
			// 真正要保的是"核心路径下不可能有模块"这件事本身。
			if err := validate(deep); err == nil {
				t.Fatalf("核心前缀 %q 的深层被占用却被接受了", cp+"/x")
			}
		})
	}
}

func TestValidate_RejectsBareV1Prefix(t *testing.T) {
	// 裸 /api/v1 让门禁覆盖全部业务路径。它连 "/api/v1/" 都不是，
	// 在最前面的形状分支就被拒 —— 断言就断言这条分支的理由说清了。
	m := okModule("community", "ext:x", "/api/v1")
	err := validate(m)
	if err == nil || !strings.Contains(err.Error(), "必须形如 /api/v1/") {
		t.Fatalf("裸 /api/v1 前缀应当被拒并提示形状要求，得到：%v", err)
	}
}

func TestValidate_AcceptsNonOverlappingSimilarPrefix(t *testing.T) {
	// 正向控制：只测"该拒的拒了"抓不到掩码写宽。
	// /api/v1/communityx 与 /api/v1/community 段边界不同，必须放行 ——
	// 否则一个合法模块会被拒，而那种失败会让人去改核心代码。
	m := okModule("community", "ext:x", "/api/v1/community")
	if err := validate(m); err != nil {
		t.Fatalf("合法模块被拒：%v", err)
	}

	m2 := okModule("communityx", "ext:x", "/api/v1/communityx")
	if err := validate(m2); err != nil {
		t.Fatalf("段边界不同的合法前缀被拒：%v", err)
	}
}

func TestValidate_RejectsPrefixNotMatchingKey(t *testing.T) {
	// 三个方向都要覆盖，只测一个方向时另一个方向的坏实现会漏过去：
	//   更短无关（/api/v1/other）—— 被 != 拒，也被 HasPrefix 拒
	//   更深     （/api/v1/community/v2）—— **只有 != 拒**，HasPrefix 会放行
	//   同长异名（/api/v1/Community）—— 两者都拒
	//
	// "更深"这一条是 M75 唯一能咬到的入口：改成 HasPrefix 之后，
	// 前缀与 key 不再一一对应，ModuleForPath 逐段查找会在 /api/v1/community
	// 那一段停下，而 byPrefix 里只有 /api/v1/community/v2 ——
	// 模块已注册、有前缀、有开关，却**永远匹配不上任何请求**，端点静默 404。
	for _, c := range []struct{ name, prefix string }{
		{"同长异名", "/api/v1/other"},
		{"更深（版本分段）", "/api/v1/community/v2"},
		{"更深（子资源）", "/api/v1/community/posts"},
	} {
		t.Run(c.name, func(t *testing.T) {
			m := okModule("community", "ext:x", c.prefix)
			err := validate(m)
			if err == nil || !strings.Contains(err.Error(), "/api/v1/community") {
				t.Fatalf("前缀 %q 与 key 不一致应当被拒并提示正确写法，得到：%v", c.prefix, err)
			}
		})
	}
}

func TestValidate_RejectsUnsafeKey(t *testing.T) {
	// 这三个值会进路径前缀、表名前缀与 Redis key，字符集必须收窄。
	for _, key := range []string{"", "1abc", "has/slash", "has space", "中文", "UPPER"} {
		m := okModule(key, "ext:x", "/api/v1/"+key)
		if err := validate(m); err == nil {
			t.Errorf("非法 key %q 被接受", key)
		}
	}
	// 正向控制：合法形态必须放行。
	for _, key := range []string{"a", "community", "video_feed", "a1_b2"} {
		m := okModule(key, "ext:x", "/api/v1/"+key)
		if err := validate(m); err != nil {
			t.Errorf("合法 key %q 被拒：%v", key, err)
		}
	}
}

func TestValidate_RejectsTableWithoutPrefix(t *testing.T) {
	// 表名前缀是 G3 归属守卫的唯一依据。这里放过一个不带前缀的表，
	// G3 就再也查不出越界建表。
	m := okModule("community", "ext:x", "/api/v1/community")
	m.tables = []string{"community_posts", "posts"}
	err := validate(m)
	if err == nil || !strings.Contains(err.Error(), "community_") {
		t.Fatalf("不带前缀的表名应当被拒，得到：%v", err)
	}
}

func TestValidate_RejectsDuplicateFeatureAndSelfDep(t *testing.T) {
	m := okModule("community", "ext:x", "/api/v1/community")
	m.features = []FeatureSpec{{Key: "dup"}, {Key: "dup"}}
	if err := validate(m); err == nil {
		t.Error("重复子特性被接受")
	}

	m2 := okModule("community", "ext:x", "/api/v1/community")
	m2.dependsOn = []string{"community"}
	if err := validate(m2); err == nil {
		t.Error("自依赖被接受")
	}
}

// ---------- NewRegistry ----------

func TestNewRegistry_RejectsDuplicateCapability(t *testing.T) {
	_, err := NewRegistry(
		okModule("community", "ext:content", "/api/v1/community"),
		okModule("community2", "ext:content", "/api/v1/community2"),
	)
	if err == nil || !strings.Contains(err.Error(), "capability") {
		t.Fatalf("同 capability 的两个模块应当被拒，得到：%v", err)
	}
}

func TestNewRegistry_RejectsUnknownDependency(t *testing.T) {
	m := okModule("community", "ext:x", "/api/v1/community")
	m.dependsOn = []string{"video"}
	_, err := NewRegistry(m)
	if err == nil || !strings.Contains(err.Error(), "video") {
		t.Fatalf("依赖未注册模块应当被拒，得到：%v", err)
	}
}

func TestNewRegistry_AcceptsValidSet(t *testing.T) {
	a := okModule("community", "ext:content", "/api/v1/community")
	b := okModule("video", "ext:video", "/api/v1/video")
	b.dependsOn = []string{"community"}
	reg, err := NewRegistry(a, b)
	if err != nil {
		t.Fatalf("合法模块集被拒：%v", err)
	}
	if got := reg.Keys(); len(got) != 2 || got[0] != "community" || got[1] != "video" {
		t.Errorf("Keys() 排序不符：%v", got)
	}
}

// ---------- ModuleForPath ----------

func TestModuleForPath(t *testing.T) {
	reg, err := NewRegistry(
		okModule("community", "ext:content", "/api/v1/community"),
		okModule("video", "ext:video", "/api/v1/video"),
	)
	if err != nil {
		t.Fatal(err)
	}

	hit := []struct{ path, want string }{
		{"/api/v1/community", "community"},
		{"/api/v1/community/posts", "community"},
		{"/api/v1/community/posts/123/comments", "community"},
		{"/api/v1/video", "video"},
	}
	for _, c := range hit {
		m, ok := reg.ModuleForPath(c.path)
		if !ok || m.Key() != c.want {
			t.Errorf("ModuleForPath(%q) = %v, %v；想要 %s", c.path, m, ok, c.want)
		}
	}

	miss := []string{
		"/api/v1/products",
		"/api/v1/communityx",   // 段边界：不是 community 的子路径
		"/api/v1/communityx/y", // 同上
		"/healthz",
		"/",
		"/api/v1",
	}
	for _, p := range miss {
		if m, ok := reg.ModuleForPath(p); ok {
			t.Errorf("ModuleForPath(%q) 命中了我方模块 %s，应当不命中", p, m.Key())
		}
	}
}

func TestCorePrefixes_ReturnsCopy(t *testing.T) {
	// 守卫要用这份清单对账，若返回的是内部切片，测试改它就会污染生产名单。
	a := CorePrefixes()
	if len(a) == 0 {
		t.Fatal("核心前缀清单为空")
	}
	a[0] = "MUTATED"
	if CorePrefixes()[0] == "MUTATED" {
		t.Error("CorePrefixes 返回了内部切片而非副本")
	}
}
