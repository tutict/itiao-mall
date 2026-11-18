// Package modules 是可插拔模块化的地基：模块声明、注册表、状态快照与可见性判定。
//
// 它**不**依赖 internal/httpapi，也不知道 HTTP 细节 —— 中间件在 httpapi 侧
// （module_gate.go），这里只提供"这个模块对这个人可不可见"的纯判定。
// 这样拆分是为了让判定算法能脱离整个 HTTP 栈被测试，而不必为每条断言
// 起一个真实的服务器。
//
// 三条设计前提，改动任何一条都要重新评估整个包：
//
//  1. **编译期全量。** 所有模块编译进同一个二进制，没有动态加载。
//     代价是加模块要重新发版；收益是类型安全、可 grep、没有版本漂移。
//  2. **运行期开关。** 模块是否可用由数据库决定，改完即生效，不重启。
//  3. **模块开关不是安全边界。** 它决定"这个功能存不存在于这个部署"，
//     不决定"谁能访问"。后者由 httpapi 的前缀策略表负责，两者刻意分开 ——
//     否则一次误关模块就会变成一次权限变更。
package modules

import (
	"fmt"
	"strings"
)

// FeatureSpec 是模块对自己子特性的**声明**。
//
// 声明放在 Go 而不是数据库：子特性的集合是模块代码的一部分
// （模块里到处是 if features.Danmaku 这种分支），它随模块一起发版。
// 数据库只存"这个特性此刻开不开"（module_features.enabled），
// 两边的对账由 TestModuleRegistry_MatchesContractAndTable 负责。
type FeatureSpec struct {
	Key         string
	Name        string
	Description string
	// Default 是种子值。真正生效的是数据库里的 enabled 列 ——
	// Default 只在"这一行还没被 admin 碰过"时有意义，而那种情况下
	// 行本来就不存在，所以 Default 其实是给迁移种子用的。
	Default bool
}

// FrontendEntry 描述模块的前端入口。nil 表示这个模块没有面向用户的入口
// （例如一个只在后台干活的模块）。
type FrontendEntry struct {
	Route string // "/community"
	Label string // "社区"
	Icon  string
	Order int // 入口排序，小者在前
}

// Module 是一个可插拔模块对核心的全部承诺。
//
// 刻意不用更"灵活"的设计（插件配置、反射注册、init 自动注册）：
// 这个接口的每个方法都是一处**必须有人review的决策点**，
// 而自动注册会让"这个二进制里到底有哪些模块"变成一个运行期才知的事实。
type Module interface {
	Key() string
	// Capability 是"这一类功能"的标识。两个模块可以有同一个 capability，
	// 但同一时刻只能启用一个（数据库部分唯一索引保证）—— 这就是"切换"。
	Capability() string
	Version() string
	DependsOn() []string
	// Tables 是本模块自有的表名清单，供归属守卫对账：
	// schema 里所有 <key>_% 的表都必须在这里出现，反之亦然。
	Tables() []string
	// RoutePrefix 是本模块的路径前缀，形如 "/api/v1/community"。
	RoutePrefix() string
	Features() []FeatureSpec
	// ValidateConfig 校验 admin 下发的模块配置。核心不解释 config 的内容 ——
	// 那是模块自己的事，核心只管转发与存储。
	ValidateConfig(map[string]any) error
	FrontendManifest() *FrontendEntry
}

// corePrefixes 是不可被模块占用的路径前缀。
//
// 这条限制防的是一个具体的事故：某模块声明 RoutePrefix() 为 "/api/v1/products"，
// 于是 moduleGate 开始对商品浏览路径生效 —— 模块一关，商品列表 404。
// 这种故障的现象是"商城突然没有商品了"，而排查的人第一反应会去查数据库或缓存，
// 因为模块系统和商品系统看起来毫不相关。
//
// 顺带也挡住 "/api/v1" 与 "/api/v1/modules"：前者会让门禁覆盖全部业务路径，
// 后者会让"管理模块的接口"本身受模块开关支配 —— 模块一关就连开启它的入口
// 都没了，只能改数据库。
var corePrefixes = []string{
	"/api/v1/auth",
	"/api/v1/me",
	"/api/v1/products",
	"/api/v1/cart",
	"/api/v1/orders",
	"/api/v1/pay",
	"/api/v1/merchant",
	"/api/v1/admin",
	"/api/v1/modules",
}

// overlapsPrefix 按路径**段边界**判断 a 是否与 b 重叠。
//
// 刻意不用裸 strings.HasPrefix：那样 "/api/v1/community" 会被认为与
// "/api/v1/communityx" 重叠，于是一个合法模块被拒；反过来
// "/api/v1/products" 与 "/api/v1/products-archive" 不重叠是对的，
// 但 "/api/v1/products" 与 "/api/v1/products/x" 重叠也是对的。
func overlapsPrefix(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/")
}

// validate 校验单个模块的声明是否自洽。错误信息刻意带上"该怎么做"——
// 注册表在启动时构造，一条看不懂的报错会让人去改核心代码而不是改自己的模块。
func validate(m Module) error {
	key := m.Key()
	if key == "" {
		return fmt.Errorf("模块 Key 为空")
	}
	if !isSafeKey(key) {
		return fmt.Errorf("模块 Key %q 含非法字符：只允许小写字母、数字与下划线，"+
			"且必须以字母开头（它会进路径前缀、表名前缀与 Redis key）", key)
	}
	if m.Capability() == "" {
		return fmt.Errorf("模块 %s 未声明 Capability", key)
	}
	if m.Version() == "" {
		return fmt.Errorf("模块 %s 未声明 Version", key)
	}

	prefix := m.RoutePrefix()
	if !strings.HasPrefix(prefix, "/api/v1/") {
		return fmt.Errorf("模块 %s 的 RoutePrefix %q 必须形如 /api/v1/<模块名>", key, prefix)
	}
	// 前缀必须恰好是 /api/v1/<key>，不能更深也不能更浅。
	// 更浅（如 /api/v1）会覆盖全部业务路径；与 key 不一致会让
	// "从路径反推模块"这件事失去依据。
	if want := "/api/v1/" + key; prefix != want {
		return fmt.Errorf("模块 %s 的 RoutePrefix 必须是 %q（当前 %q）："+
			"前缀与 key 一一对应，路径反查才不需要第二张表", key, want, prefix)
	}
	for _, cp := range corePrefixes {
		if overlapsPrefix(prefix, cp) {
			return fmt.Errorf("模块 %s 的 RoutePrefix %q 与核心前缀 %q 重叠：\n"+
				"  模块不能占用核心路径。要扩展核心能力，请在核心里做；\n"+
				"  否则模块一关就会把核心功能一起关掉（现象是商品/订单 404）",
				key, prefix, cp)
		}
	}

	for _, t := range m.Tables() {
		if !strings.HasPrefix(t, key+"_") {
			return fmt.Errorf("模块 %s 声明的表 %q 不以 %q 开头：\n"+
				"  表名前缀是归属守卫的唯一依据，改了它 G3 就再也查不出越界建表",
				key, t, key+"_")
		}
	}

	seen := map[string]bool{}
	for _, f := range m.Features() {
		if f.Key == "" {
			return fmt.Errorf("模块 %s 有空白的子特性 key", key)
		}
		if !isSafeKey(f.Key) {
			return fmt.Errorf("模块 %s 的子特性 key %q 含非法字符（只允许小写字母、数字与下划线）", key, f.Key)
		}
		if seen[f.Key] {
			return fmt.Errorf("模块 %s 重复声明子特性 %q", key, f.Key)
		}
		seen[f.Key] = true
	}

	for _, dep := range m.DependsOn() {
		if dep == key {
			return fmt.Errorf("模块 %s 依赖自己", key)
		}
	}
	return nil
}

// isSafeKey 限制模块 key 与子特性 key 的字符集。
//
// 这两个值会出现在三个地方：路径前缀、表名前缀、Redis key。
// 放进路径的字符必须不能改变路径结构（不能有 / ? #），
// 放进表名的必须能直接做标识符（不能有引号、空格）。
// 取两者的交集就是"小写字母、数字、下划线，且不以数字开头"。
func isSafeKey(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '_':
		default:
			return false
		}
	}
	return true
}
