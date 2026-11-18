package modules

import (
	"fmt"
	"sort"
	"strings"
)

// Registry 是已编译进这个二进制的全部模块。
//
// 刻意是**手写清单**（在 NewRegistry 里逐个传参）而不是反射扫描目录或
// init() 自动注册：前者可 grep、可 review，漏登记是启动即报错；
// 后者会让"这个二进制里到底有哪些模块"变成一个运行期才知的事实，
// 而那个事实恰恰是安全评估要用的第一个输入。
type Registry struct {
	mods     []Module
	byKey    map[string]Module
	byPrefix map[string]Module
}

// NewRegistry 构造注册表并校验全部不变量。
//
// 返回 error 而不是 panic：调用方是 cmd 层，它要决定"模块声明有问题"
// 是该让服务起不来（fail fast）还是降级。对模块系统来说前者才对 ——
// 一个声明不全的模块会在运行期以最难排查的形式出错（比如门禁不生效）。
func NewRegistry(mods ...Module) (*Registry, error) {
	r := &Registry{
		byKey:    make(map[string]Module, len(mods)),
		byPrefix: make(map[string]Module, len(mods)),
	}

	for _, m := range mods {
		if err := validate(m); err != nil {
			return nil, err
		}
		key := m.Key()

		if prev, ok := r.byKey[key]; ok {
			return nil, fmt.Errorf("模块 key %q 被重复注册（%s 与 %s）", key, prev.Key(), key)
		}
		// capability 也要求唯一：两个模块满足同一个 capability 时，
		// "切换"的语义要靠人工判定谁替换谁，而注册表没有足够信息做这个判定。
		// 真出现那种需求时，正确做法是显式声明替代关系，而不是让注册表猜。
		for _, prev := range r.mods {
			if prev.Capability() == m.Capability() {
				return nil, fmt.Errorf("模块 %s 与 %s 声明了同一个 capability %q：\n"+
					"  同一 capability 的模块必须能互相替换，而那需要显式的替代声明，\n"+
					"  注册表不替你做这个决定", key, prev.Key(), m.Capability())
			}
		}

		r.mods = append(r.mods, m)
		r.byKey[key] = m
		r.byPrefix[m.RoutePrefix()] = m
	}

	// 依赖必须已在册。允许"依赖一个还没注册的模块"会让启用检查
	// 在运行期才失败，而那时 admin 已经在界面上点了启用。
	for _, m := range r.mods {
		for _, dep := range m.DependsOn() {
			if _, ok := r.byKey[dep]; !ok {
				return nil, fmt.Errorf("模块 %s 依赖 %s，但它没有注册", m.Key(), dep)
			}
		}
	}

	return r, nil
}

// ModuleForPath 找出拥有这条路径的模块。
//
// 逐段向上查找而不是线性扫全部前缀：路径通常在第 3 或第 4 段就命中，
// 而模块数可能到十几个。更重要的是它在语义上就是"最具体的已注册前缀"，
// 与 validate 里拒绝前缀重叠的规则配合，保证最多命中一个。
func (r *Registry) ModuleForPath(path string) (Module, bool) {
	for p := path; ; {
		if m, ok := r.byPrefix[p]; ok {
			return m, true
		}
		i := strings.LastIndex(p, "/")
		if i <= 0 {
			return nil, false
		}
		p = p[:i]
	}
}

// Module 按 key 取模块。
func (r *Registry) Module(key string) (Module, bool) {
	m, ok := r.byKey[key]
	return m, ok
}

// Modules 返回全部模块，按 key 排序（保证输出稳定，测试才可断言）。
func (r *Registry) Modules() []Module {
	out := make([]Module, len(r.mods))
	copy(out, r.mods)
	sort.Slice(out, func(i, j int) bool { return out[i].Key() < out[j].Key() })
	return out
}

// Keys 返回全部模块 key，按 key 排序。
func (r *Registry) Keys() []string {
	out := make([]string, 0, len(r.mods))
	for _, m := range r.mods {
		out = append(out, m.Key())
	}
	sort.Strings(out)
	return out
}

// CorePrefixes 返回核心前缀清单的副本。
//
// 导出是为了让守卫能对账"模块前缀与核心前缀不重叠"这条不变量 ——
// 那条不变量如果在测试里另抄一份名单，就变成了白名单给自己作证。
func CorePrefixes() []string {
	out := make([]string, len(corePrefixes))
	copy(out, corePrefixes)
	return out
}
