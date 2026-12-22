package httpapi

import (
	"net/http"
	"strings"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
)

// accessLevel 是一次请求被允许的程度。
//
// 零值刻意是 levelDeny —— 任何「忘了设置」的策略都会落到最严格的一档。
// 这是 fail-closed 的类型化表达：不靠额外的布尔字段兜底，零值本身就是安全的。
type accessLevel int

const (
	// levelDeny 拒绝。未登记的路由归到这里。
	levelDeny accessLevel = iota
	// levelPublic 无需登录。
	levelPublic
	// levelAnyRole 任意已登录角色都可以（用于「看自己的」这类接口）。
	levelAnyRole
	// levelRoles 必须命中 roles 里列举的角色之一。
	levelRoles
)

// access 描述一组路径的访问要求。
type access struct {
	level   accessLevel
	prefix  string
	methods []string // 空 = 不限方法
	roles   []string // 仅 levelRoles 时生效
	// pathTemplate 表示按完整路径段匹配的 OpenAPI 风格模板（如 /x/{id}/y）。
	// 它用于模块内有公开详情和私有操作的情况，避免用大前缀误放行子路由。
	pathTemplate string

	// requireApprovedMerchant 表示这条路径额外要求「商户入驻已通过」。
	//
	// 它是一个**独立的维度**，不并入 level：「需要登录且是商户」与「这个商户已经被平台放行」
	// 是两件事，第一件在 token 里，第二件只有在库里。混成一档的话，
	// 将来加别的审核维度（实名、保证金）就得再改一遍 level 的定义。
	//
	// 零值是 false。这里刻意**没有**做成 fail-closed 的零值，因为零值 false 的含义
	// 是"不做商户审核"，误用了只会漏一道业务闸，而不会绕过身份认证 ——
	// 身份那一层由 level 兜底。为了让这个维度不靠人记，测试里钉了一条不变量：
	// `/api/v1/merchant` 下**除 profile 外**的每一条都必须置 true。
	requireApprovedMerchant bool
}

// matchesPath 按**路径段边界**匹配前缀。
//
// 刻意不用裸 strings.HasPrefix：那样 `/api/v1/me` 会匹配到 `/api/v1/members`，
// 将来随手加一个接口就可能把权限意外放宽。段边界要求 path 恰好等于 prefix，
// 或者以 `prefix + "/"` 开头。
func (a access) matchesPath(path string) bool {
	if a.pathTemplate != "" {
		return matchPathTemplate(a.pathTemplate, path)
	}
	if a.prefix == "" {
		return false
	}
	return path == a.prefix || strings.HasPrefix(path, a.prefix+"/")
}

func matchPathTemplate(pattern, path string) bool {
	want := strings.Split(strings.Trim(pattern, "/"), "/")
	got := strings.Split(strings.Trim(path, "/"), "/")
	if len(want) != len(got) {
		return false
	}
	for i := range want {
		if strings.HasPrefix(want[i], "{") && strings.HasSuffix(want[i], "}") {
			if got[i] == "" {
				return false
			}
			continue
		}
		if want[i] != got[i] {
			return false
		}
	}
	return true
}

func (a access) matchesMethod(method string) bool {
	if len(a.methods) == 0 {
		return true
	}
	for _, m := range a.methods {
		if m == method {
			return true
		}
	}
	return false
}

func (a access) allowsRole(role string) bool {
	for _, r := range a.roles {
		if r == role {
			return true
		}
	}
	return false
}

// routePolicy 构建访问策略表。
//
// 为什么是「表」而不是逐条 if：oapi-codegen 的 `HandlerFromMux` 是**统一挂载**的，
// 没有给部分路由挂中间件的位置。（早先写过一个 `RequireRole`，正因为挂不上而沦为
// 死代码，后来已删除 —— 保留这条记录是因为"为什么不用中间件"这个问题还会再冒出来。）
// 既然挂不上，就只能把「哪段路径要什么角色」收敛成数据，由 authGate 在路由匹配**之前**
// 按前缀查表。表还有个实打实的好处：它能被表驱动测试穷举，而 if 分支只能靠人想全。
//
// 公开端点刻意**逐条列举**，不用 `/api/v1/auth` 这种大前缀。大前缀看着省事，
// 但它是 fail-open 的：将来往 auth 下加一个 `GET /auth/sessions`（查我的登录设备），
// 会被前缀顺带放行成公开接口，而且没有任何信号提醒你。逐条列举时，
// 忘记登记的新接口会被默认拒掉（401）—— 坏的后果从「数据泄露」降级为「功能不通」。
//
// paymentProvider 参与构表：mock 支付回调只在 mock 模式下存在。换成真实支付后
// 这个入口必须当作不存在，绝不能留一个能凭空把订单改成已支付的公开入口。
func routePolicy(paymentProvider string) []access {
	return buildRoutePolicy(paymentProvider, nil)
}

// buildRoutePolicy 构造路由策略表。
//
// reg 是模块注册表，可为 nil。传进来的作用只有一个：**把每个模块的前缀
// 登记成「任意已登录角色可访问」**。
//
// 为什么模块前缀要单独登记，而不是靠加一条大前缀通配：
//
//  1. 铁律 3 说「公开端点逐条列举，绝不用大前缀」—— 大前缀是 fail-open，
//     将来模块加自己的子接口（比如 `/api/v1/community/admin`）会被顺带放行，
//     而毫无信号。逐条登记意味着"新增端点忘了登记 = 401"，那才是我们要的方向。
//  2. 但模块前缀是**一个 key 对应一整棵子树**，手工逐条登记必然漏 —— 而漏了
//     的后果正是我们这轮踩到的：moduleGate 排在 authGate 之后，
//     未登记的模块路径在 authGate 就被 401 挡掉，**门禁根本没机会执行**。
//     于是"模块关闭 → 404"永远观察不到，只看到"模块关闭 → 401"。
//  3. 登记成 levelAnyRole（而非 levelPublic）意味着：模块端点必须登录，
//     但**任何角色都能进** —— 可见性由 moduleGate 按分域规则判定。
//     两者分工明确：authGate 答"这个请求有没有身份"，moduleGate 答
//     "这个身份能不能看到这个模块"。
//
// 模块 role 的细粒度（社区图文给 user、商户后台给 merchant）留给里程碑 C：
// 那时模块需要自己的 AccessRoles()，策略表按模块 key 生成不同 level。
// 现在统一 levelAnyRole 是**更严**的一档 —— 至少身份必须存在。
func buildRoutePolicy(paymentProvider string, reg *modules.Registry) []access {
	table := []access{
		// 探针。只放 GET —— 探针永远只用 GET，能收窄就收窄。
		{level: levelPublic, prefix: "/healthz", methods: []string{http.MethodGet}},
		{level: levelPublic, prefix: "/readyz", methods: []string{http.MethodGet}},

		// 认证：本身就是为了拿凭证，不能要求先有凭证。
		// 只用 POST —— 这些动作都是「提交凭证换取结果」，没有 GET 的余地。
		{level: levelPublic, prefix: "/api/v1/auth/wechat/login", methods: []string{http.MethodPost}},
		{level: levelPublic, prefix: "/api/v1/auth/merchant/login", methods: []string{http.MethodPost}},
		{level: levelPublic, prefix: "/api/v1/auth/admin/login", methods: []string{http.MethodPost}},
		{level: levelPublic, prefix: "/api/v1/auth/merchant/register", methods: []string{http.MethodPost}},
		{level: levelPublic, prefix: "/api/v1/auth/refresh", methods: []string{http.MethodPost}},
		{level: levelPublic, prefix: "/api/v1/auth/logout", methods: []string{http.MethodPost}},

		// 商品浏览对未登录用户开放，但**只限 GET**。
		// 商户的写操作走 /api/v1/merchant/products，不在这条里。
		{level: levelPublic, prefix: "/api/v1/products", methods: []string{http.MethodGet}},

		// 看自己的信息：三个角色的前端都要用，所以是「任意已登录」。
		{level: levelAnyRole, prefix: "/api/v1/me"},

		// 模块清单：公开。未登录浏览商品是既定行为，首页形态不能等登录后才决定；
		// 它泄露的只是"这个部署有哪些功能"。
		// 只放 GET —— 模块状态只能由 admin 改，用户侧没有任何写操作。
		//
		// ★ 这条必须存在：模块化之后 /api/v1/modules 是核心端点，
		//   若漏登记，未登录的用户打它会得到 401 而不是模块清单，
		//   而前端会以为"这个部署没有任何模块"。
		{level: levelPublic, prefix: "/api/v1/modules", methods: []string{http.MethodGet}},

		// 用户端业务。刻意只放 user —— 商户账号去加购物车、下单没有业务意义，
		// 放进来只会让「这个 token 到底能干什么」变模糊，也让越权测试多一堆无意义的组合。
		{level: levelRoles, prefix: "/api/v1/cart", roles: []string{auth.RoleUser}},
		{level: levelRoles, prefix: "/api/v1/addresses", roles: []string{auth.RoleUser}},
		{level: levelRoles, prefix: "/api/v1/orders", roles: []string{auth.RoleUser}},
		// 收藏是用户个人数据（/favorites 列表与 PUT/DELETE /favorites/{productId}），
		// 整段只给 user —— 商户/管理员没有"收藏商品"这个业务动作。
		{level: levelRoles, prefix: "/api/v1/favorites", roles: []string{auth.RoleUser}},

		// 商户端业务。
		//
		// ★ 顺序要紧：/api/v1/merchant/profile 必须排在 /api/v1/merchant 之前。
		//   policyFor 返回**第一个**命中的条目，把通用条目放前面会让 profile 也吃上
		//   「必须已通过审核」，于是被驳回的商户连自己的驳回理由都读不到 ——
		//   他和平台的沟通渠道被彻底切断，只能重新注册一个号。
		//
		// profile 是唯一豁免入驻审核的商户接口：它是"查进度 / 看驳回理由 / 重新提交"
		//   这三个动作的载体，必须对 PENDING 和 REJECTED 也开放。
		{level: levelRoles, prefix: "/api/v1/merchant/profile", roles: []string{auth.RoleMerchant}},
		// 其余商户业务一律要求入驻已通过。
		//   注意这里**含 SUSPENDED 也被挡住**：SUSPENDED 是平台事后处置（违规、纠纷），
		//   它存在的意义就是立刻停掉这个商户的经营动作。如果它还能照常卖货，这个状态就是摆设。
		//
		//   /api/v1/merchant/products 由这条覆盖：商户没通过入驻审核时，
		//   建的商品也不可能通过商品审核（审核队列里会出现一个店名都读不全的条目），
		//   放他进来只会给审核员添垃圾。
		{level: levelRoles, prefix: "/api/v1/merchant", roles: []string{auth.RoleMerchant}, requireApprovedMerchant: true},

		// 平台运营。管理员**不能**走商户端接口 —— 平台身份与商户身份刻意不重叠，
		// 否则「这次操作到底是谁干的」在审计上说不清。
		// 真要代操作应该另做 impersonation（带显式授权与痕迹），而不是默认放行。
		{level: levelRoles, prefix: "/api/v1/admin", roles: []string{auth.RoleAdmin}},
	}

	if paymentProvider == "mock" {
		table = append(table, access{
			level:   levelPublic,
			prefix:  "/api/v1/pay/mock/notify",
			methods: []string{http.MethodPost},
		})
	}

	// 资源模块拥有公开目录/详情、用户操作、商户管理与管理员审核。
	// 这些精确路由必须先于模块前缀的 levelAnyRole 回退项，特别是公开详情模板
	// 不能覆盖 /mine、/review-queue 或详情下的购买/下载操作。
	if reg != nil {
		if _, ok := reg.Module("resources"); ok {
			table = append(table, resourceRoutePolicies()...)
		}
	}

	// 模块前缀：逐条登记，来源是注册表而不是硬编码。
	//
	// 排在最后 —— policyFor 返回**第一个**命中项，而模块前缀已被
	// validate 保证不与任何核心前缀重叠，所以顺序不影响结果；
	// 放最后是为了读代码时先看到核心策略。
	if reg != nil {
		for _, m := range reg.Modules() {
			table = append(table, access{
				level:  levelAnyRole,
				prefix: m.RoutePrefix(),
			})
		}
	}

	return table
}

func resourceRoutePolicies() []access {
	const base = "/api/v1/resources"
	merchant := func(method, path string) access {
		return access{level: levelRoles, pathTemplate: path, methods: []string{method}, roles: []string{auth.RoleMerchant}, requireApprovedMerchant: true}
	}
	user := func(method, path string) access {
		return access{level: levelRoles, pathTemplate: path, methods: []string{method}, roles: []string{auth.RoleUser}}
	}
	admin := func(method, path string) access {
		return access{level: levelRoles, pathTemplate: path, methods: []string{method}, roles: []string{auth.RoleAdmin}}
	}
	public := func(method, path string) access {
		return access{level: levelPublic, pathTemplate: path, methods: []string{method}}
	}
	return []access{
		// Static routes precede the public one-segment detail pattern.
		merchant(http.MethodGet, base+"/mine"),
		user(http.MethodGet, base+"/entitlements"),
		admin(http.MethodGet, base+"/review-queue"),
		public(http.MethodGet, base),
		public(http.MethodGet, base+"/download"),
		public(http.MethodGet, base+"/{resourceId}"),
		merchant(http.MethodPost, base),
		merchant(http.MethodPut, base+"/{resourceId}"),
		merchant(http.MethodPost, base+"/{resourceId}/upload"),
		merchant(http.MethodPost, base+"/{resourceId}/submit"),
		merchant(http.MethodPost, base+"/{resourceId}/withdraw"),
		merchant(http.MethodPost, base+"/{resourceId}/off-shelf"),
		merchant(http.MethodPost, base+"/{resourceId}/on-shelf"),
		user(http.MethodPost, base+"/{resourceId}/claim"),
		user(http.MethodPost, base+"/{resourceId}/purchase"),
		user(http.MethodPost, base+"/{resourceId}/download-ticket"),
		admin(http.MethodPost, base+"/{resourceId}/review"),
	}
}

// policyFor 查出某次请求适用的访问策略。查不到返回零值（levelDeny），即拒绝。
func policyFor(table []access, method, path string) access {
	// 预检请求按规范不带 Authorization 头 —— 它本身就是用来问「我能不能带这个头」的，
	// 对它做认证没有意义。正常情况下 CORS 中间件已经在 authGate 之前短路掉了，
	// 这里再放行一次是**纵深防御**：万一将来有人调整中间件顺序，也不会退化成
	// 「所有跨域请求 401」。
	//
	// 注意：正因为有这一条，「中间件顺序被改错」单靠这一层是掩盖得住的。
	// 真正把它钉死的是 smoke.js 里的预检断言 —— 实测同时改掉顺序和这一条，
	// 预检才会退回 401。
	if method == http.MethodOptions {
		return access{level: levelPublic}
	}

	for _, a := range table {
		if a.matchesPath(path) && a.matchesMethod(method) {
			return a
		}
	}
	return access{}
}
