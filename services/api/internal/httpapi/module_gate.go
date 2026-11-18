package httpapi

import (
	"net/http"

	"github.com/tutic/itiao-mall/services/api/internal/auth"
	"github.com/tutic/itiao-mall/services/api/internal/domain"
	"github.com/tutic/itiao-mall/services/api/internal/modules"
)

// moduleGate 是模块的**存在性开关**：路径属于某个模块，而该模块对当前调用方
// 不可见时，返回 404。
//
// 位置：authGate 之后、rateLimitGate 之前。三条理由，改动位置前先读完：
//
//  1. **必须在 authGate 之后**，因为分域判定要身份。模块可以对单个用户或
//     单个商户灰度，而 claims 只有 authGate 之后才在 context 里。
//     放前面就只能做全局开关，"按用户分组灰度"这个需求直接不成立。
//
//  2. **必须在 rateLimitGate 之前**，而且这不是为了省事。关掉的模块正常流量
//     接近于零，打过来的只有探测；若门禁在限流之后，每次探测都要付一次
//     Redis 往返 —— pprof 实测那是 364µs，也正是 10k QPS 天花板的成因本身。
//     放之前，成本只剩一次 JWT 解析（约 2µs）。
//     代价是"打一个已关闭模块不计入限流额度"，这个代价可接受：被保护的
//     handler 根本没有被触达，没有资源需要保护，也就没有额度需要记。
//
//  3. 不能插进 authGate / rateLimitGate / merchantStatusGate 三者之间 ——
//     它们已有的相对顺序被 router.go 的注释详细论证过，不要动。
//
// 为什么回 404 而不是 403：403 会确认"这个功能存在，只是你不配用"。
// 而模块不可见要表达的恰恰是"这个部署上没有这个东西"。
// 用 403 会把模块清单变成一个存在性探测接口。
func moduleGate(store *modules.Store, reg *modules.Registry) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mod, ok := reg.ModuleForPath(r.URL.Path)
			if !ok {
				// 不属于任何模块。这是绝大多数请求（核心交易链路）走的路，
				// 所以这一枪必须 cheapest：一次 map 未命中就放行。
				next.ServeHTTP(w, r)
				return
			}

			scope, subject := "", ""
			if claims, ok := auth.FromContext(r.Context()); ok {
				scope = modules.ScopeForRole(claims.Role)
				subject = claims.UserID
			}

			if !store.Visible(mod.Key(), scope, subject) {
				// 走 WriteProblem 而不是裸 WriteHeader：问题响应也要带上
				// 安全响应头与请求 ID，形状必须与其它错误一致。
				WriteProblem(w, r, domain.ErrNotFound)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
