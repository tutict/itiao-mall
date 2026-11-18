# 模块化地基（里程碑 A + B）

> 状态：模块化地基（A+B）已落地；`community` / `video` 保持声明-only，`resources` 模块已接入数字资源业务。
> 本文只讲"现在有什么、为什么这么设计、接下来怎么加模块"。

## 一句话

管理员可以在后台按需启用/关闭功能模块，支持模块级开关、模块内子特性开关、
按用户分组灰度、按租户（商户）单独启用。改完**立即生效，不重启**。

## 三条设计前提

改任何一条都要重估整个地基：

1. **编译期全量** —— 所有模块编译进同一二进制，端点全在同一份契约（`docs/openapi/openapi.yaml`）
   里，统一挂载。漏登记模块 = 启动即报错。
2. **运行期开关** —— 可用性由数据库决定。声明在 Go（注册表），状态在 PG
   （`modules` / `module_features` / `module_rules`），两边由 `contract_test.go` 四方对账。
3. **模块开关不是安全边界** —— 它决定"功能存不存在"，不决定"谁能访问"（后者归路由策略表）。
   刻意分开：否则一次误关模块就变成了一次权限变更。

## 三张表

| 表 | 粒度 | 关键约束 |
|---|---|---|
| `modules` | 模块级 | `modules_one_enabled_per_capability` 部分唯一索引 —— 同 capability 只能一个 ENABLED |
| `module_features` | 子特性 | `(module_key, feature_key)` 唯一 |
| `module_rules` | 分域覆盖 | `(module_key, scope, subject)` 唯一；scope ∈ {user, merchant}，state ∈ {ENABLED, DISABLED} |

## 可见性判定（四步，顺序即优先级）

```
显式规则  >  全局 ENABLED  >  灰度分桶（仅 user scope）  >  不可见
```

- 第 3 步只在 status ≠ ENABLED 时生效 ⇒ **"灰度"与"全量"是两个互不干扰的旋钮**。
  灰度 = 保持 DISABLED + 设 `rollout_pct`；全量 = 置 ENABLED（`rollout_pct` 被忽略）。
- 分桶用 `fnv32a(moduleKey + \x00 + subject) % 100`。模块名**必须**进哈希，
  且与主体之间要有 `\x00` 分隔符 —— 少了任一样，两个模块会被一个旋钮绑死
  （变体 M67/M68 钉住）。
- 调高 `rollout_pct` 只增不减（单调性由 `TestRollout_IsMonotonic` 钉住）。

## 中间件链上的位置

```
CORS → SecurityHeaders → ConcurrencyGate → RequestID → AccessLog
     → authGate → **moduleGate** → rateLimitGate → merchantStatusGate → timeout → 端点
```

`moduleGate` 在 authGate 之后（分域判定要身份）、rateLimitGate 之前（关掉的模块只有探测流量，
不该为每次探测付 364µs 的 Redis 往返）。

不可见回 **404 不回 403** —— 403 等于把模块清单变成存在性探测接口。

## ★ 两条让 moduleGate 真正生效的前提

这两条都是 2026-10-18 端到端冒烟才暴露的，**改策略表或 authGate 前先读完**：

### 1. 模块前缀必须在策略表里，登记成 `levelAnyRole`

`buildRoutePolicy(paymentProvider, reg)` 从注册表**逐条**登记每个模块的前缀。

- 为什么必须登记：authGate 先执行，未登记的路由按 `levelDeny` 回 401，
  **moduleGate 根本没机会执行**。症状是"模块关闭 → 401"而不是 404。
- 为什么是 `levelAnyRole` 而非 `levelPublic`：可见性判定要主体，匿名请求没有主体。
- 为什么不用大前缀：铁律 3 —— 大前缀是 fail-open，将来模块加自己的子接口
  会被顺带放行且毫无信号。注册表驱动正是为了**既逐条登记又不漏**。
  守卫 `TestRoutePolicy_ModuleEntriesAreExact`（变体 M81）钉住"粒度恰好是模块前缀"。

### 2. `levelPublic` 分支也必须尽力注入 claims

`GET /api/v1/modules` 是公开端点（首页形态不能等登录后才决定），
但它的响应**随身份变化**（叠加白名单/黑名单/灰度）。

原实现在 public 分支直接 `ServeHTTP` ⇒ claims 缺席 ⇒ handler 只能按匿名判定
⇒ **分域规则对所有登录用户全部失效**。症状是「运营开了白名单，用户却看不到」，
而这与「规则没写进库」**完全同形** —— 从外部无法区分。

修法：token 存在且能解析就 `auth.WithClaims`；解析失败仍按匿名放行
（拿过期 token 打公开端点应看到公开内容，而不是 401）。
守卫 `TestAuthGate_PublicPathStillCarriesClaims`（变体 M80）钉住，三个方向：
带合法 token / 不带 / 带损坏 token。

## 状态同步

写库 → `publishModuleChange` → 广播（通知其它实例）+ 本实例 `Reload`（立即生效）。
Redis 订阅断了由 TTL（默认 30s）兜底。**绝不每请求查库或查 Redis** ——
pprof 已证明每请求一次 Redis 往返就是 10k QPS 的天花板。

## 端点

| 端点 | 谁能访问 |
|---|---|
| `GET /api/v1/modules` | 公开（但会叠加调用方身份） |
| `GET /api/v1/admin/modules` | admin |
| `PUT /api/v1/admin/modules/{moduleKey}` | admin |
| `GET /api/v1/admin/modules/{moduleKey}/rules` | admin |
| `PUT /api/v1/admin/modules/{moduleKey}/rules` | admin |

## 前端

`apps/app/app/admin/`：`_layout.tsx`（未登录重定向）、`login.tsx`、`index.tsx`（模块列表）、
`modules/[key].tsx`（开关 + 灰度 + 子特性 + 分域规则）。

管理端会话用**独立存储键** `itiao.admin.session.v1`（用户端是 `itiao.session.v1`），
靠 `src/api/storage.ts` 里的**编译期断言**钉住两键不等 —— apps/app 没有测试框架，
沙箱装不了包，所以选了"编译不过就是守卫"这种零依赖形态。

## 加一个新模块要做什么

> 动手前先读 **`docs/guard-methodology.md`** —— 本项目加一条守卫要过几道关
> （三方向 + 正控制、正控制在同一路径上、过滤字面量问最坏绕过形态），
> 跳过那几道会写出"看着有牙其实没牙"的守卫。

1. 建 `internal/<name>/module.go`，实现 `modules.Module`：
   `Key` / `Capability` / `Version` / `DependsOn` / `Tables` / `RoutePrefix` / `Features` /
   `ValidateConfig` / `FrontendManifest`。
   - `RoutePrefix` **必须**恰好等于 `/api/v1/<Key>`，且不与任何核心前缀重叠。
2. 在 `cmd/api/main.go` 的 `modules.NewRegistry(...)` 里登记。
   **漏登记 = 启动即报错**（这是有意的）。
3. 加迁移文件：`<key>_*` 前缀的表 + `modules` / `module_features` 种子行。
   表名前缀是归属守卫 G3 的唯一依据。
4. 契约里加端点（`docs/openapi/openapi.yaml`，tag 用模块 key），然后 `bash scripts/gen.sh`。
5. 门禁会自动对账：契约 tag ↔ registry ↔ `modules` 表 ↔ `module_features` 表。

## 验证

```bash
node scripts/module-smoke.mjs   # 活服务器上跑开关的完整生命周期，跑完自动还原
```

13 项断言，覆盖：匿名可读、管理面角色隔离、门禁在链上（判别信号是 **body 形状**
不是状态码 —— 关闭时 problem+json 404、开启后 chi 的纯文本 404）、
启用后清单立刻包含它、白名单/黑名单压过全局、灰度不波及商户、子特性可改。

它**会写**模块状态，只对本地跑（脚本内有生产防呆：非回环目标直接 exit 2）。

## 还没做的（里程碑 C）

- `community` / `video` 两个模块**没有业务端点**（路由一个都没注册）。
- `resources` 模块已有用户目录/详情、商户资源工作台、平台审核和授权下载；首期本地私有存储仅支持单实例。
- `resources` 模块的目录/详情按需要公开，其写接口在访问策略表中分别约束用户、已审核商户和管理员；通用未声明端点仍由 `levelAnyRole` 回退处理。
- 对象存储实现与多实例迁移仍未完成。
