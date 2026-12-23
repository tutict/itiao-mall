# itiao-mall · 一条商城

一个仓库里的多端商城应用：**用户**逛店买实物、领取或购买数字资源；**商户**入驻后发布数字资源、处理订单发货和退款售后；**管理员**审核资源、开关模块、仲裁退款。前端一套 Expo 代码同时覆盖 Android / iOS / Web，后端是 Go API，数据落在 PostgreSQL 和 Redis。

![Expo SDK 57](https://img.shields.io/badge/Expo-SDK%2057-000020?logo=expo&logoColor=white)
![React Native 0.86](https://img.shields.io/badge/React%20Native-0.86-61DAFB?logo=react&logoColor=black)
![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![PostgreSQL 17](https://img.shields.io/badge/PostgreSQL-17-4169E1?logo=postgresql&logoColor=white)
![OpenAPI 3.0.3](https://img.shields.io/badge/OpenAPI-3.0.3-6BA539?logo=openapiinitiative&logoColor=white)
![k6](https://img.shields.io/badge/Performance-k6-7D64FF?logo=k6&logoColor=white)

> **当前状态（2026-12-22）**
>
> - 隔离环境全量门禁 **12/12 通过**（`bash scripts/gate-isolation.sh run`，耗时 1934.1s）。
> - 在本地 mock 登录与 mock 支付下，商品交易、地址簿、履约发货、退款售后、评价收藏和数字资源的完整流程已通过接口测试与浏览器端到端验证。
> - **真实微信登录、支付与渠道退款尚未接入**，上线前需要补齐，详见 [开发边界](#开发边界) 和 [生产上线准备](docs/production-readiness.md)。

## 目录

- [现在能做什么](#现在能做什么)
  - [用户端](#用户端)
  - [商户端（/merchant）](#商户端merchant)
  - [管理端（/admin）](#管理端admin)
  - [底座与安全](#底座与安全)
- [典型流程](#典型流程)
- [技术栈](#技术栈)
- [目录结构](#目录结构)
- [快速开始](#快速开始)
  - [环境要求](#环境要求)
  - [三步跑起来](#三步跑起来)
  - [Web 静态预览](#web-静态预览)
  - [入口一览](#入口一览)
  - [常用配置](#常用配置)
- [验证与性能门禁](#验证与性能门禁)
  - [日常检查](#日常检查)
  - [完整门禁（一条命令）](#完整门禁一条命令)
  - [两层性能判据](#两层性能判据)
  - [最近一次验证（2026-12-22）](#最近一次验证2026-12-22)
- [开发边界](#开发边界)
  - [已经可用，但仍是本地 mock 的部分](#已经可用但仍是本地-mock-的部分)
  - [还没做的业务与工程项](#还没做的业务与工程项)
- [文档导航](#文档导航)

## 现在能做什么

### 用户端

- **逛商品**：商品列表与详情，展示价格、评分摘要、是否已收藏，可按关键词与分类筛选。
- **下单与收货**：购物车、收货地址簿（新增 / 修改 / 删除 / 设为默认）、提交实物订单；未支付订单可取消，支付后等待商户发货。
- **订单与售后**：查看订单状态与物流；已发货订单可确认收货；已支付 / 已发货订单可申请退款并查看进度。
- **评价与收藏**：已完成订单可逐条明细评价（1–5 星 + 文字），商品详情展示评价列表；可收藏 / 取消收藏并在「我的收藏」查看。
- **数字资源**：浏览与搜索资源、查看详情；免费资源领取、付费资源单独购买；在「我的下载」用一次性下载票据下载文件。

### 商户端（`/merchant`）

- **入驻**：申请成为商户、登录、查看审核状态；审核通过后可进入资源工作台。
- **数字资源管理**：创建 / 编辑资源草稿、上传下载包（带进度与超时）、查看扫描状态、提交平台审核、上下架。
- **订单履约**：查看本店订单列表与详情，填写承运商和物流单号完成发货。
- **退款售后**：查看用户退款申请，同意（发起渠道退款）或驳回并填写理由；驳回后订单回到申请前的履约状态。

### 管理端（`/admin`）

- **独立登录**：管理员使用独立账号与独立会话存储，与其他角色隔离。
- **模块管理**：启用 / 关闭模块，调整灰度规则（状态、白名单 / 黑名单、按用户分桶的灰度比例）。
- **数字资源审核**：查看待审资源，通过上架或填写理由驳回；版本号 CAS 防止并发误操作。
- **退款仲裁**：商户未处理或存在纠纷时，由平台直接同意或驳回退款申请。

### 底座与安全

- **契约唯一**：`docs/openapi/openapi.yaml` 是接口唯一真源，同时生成 Go 服务端接口和 TypeScript 类型；生成物入库。
- **权限默认拒绝**：路由策略表集中登记所有端点的角色要求，未登记即拒绝；商户审核状态每次查库，不放进 JWT；跨租户访问返回 404 而不是 403，避免泄露资源是否存在。
- **交易一致性**：条件扣减库存防超卖、下单 / 支付 / 退款幂等键、支付回调去重、超时订单自动关单、审核版本号 CAS；数字资源支付确认与权益开通在同一事务内完成。
- **会话与限流**：三角色独立 JWT；refresh token 一次性轮换并检测重放（重放会吊销整个会话族）；Redis 滑动窗口限流；请求体大小上限、CORS、安全响应头；错误响应不泄露内部细节；pprof 默认关闭。
- **数字资源安全**：私有本地存储、流式上传与配额、SHA-256 校验、ClamAV 异步扫描、人工审核、一次性下载票据与审计；订单退款进入 `REFUNDED` 时由数据库触发器撤销关联下载权益。
- **模块化地基**：代码里声明模块，数据库里保存开关 / 灰度 / 规则，按角色分域生效；`resources` 已有完整业务，`community` 与 `video` 目前只有声明。

## 典型流程

1. **实物订单**：逛商品 → 加购物车 → 选 / 新增收货地址 → 下单并支付（本地 mock）→ 商户发货 → 用户确认收货 → 评价。期间用户可申请退款，由商户或管理员裁决；驳回则订单恢复到申请前状态。
2. **数字资源**：商户创建草稿并上传下载包 → ClamAV 扫描 → 提交审核 → 管理员通过并上架 → 用户领取或购买 → 用下载票据下载。资源模块默认关闭，管理员需先在 `/admin` 启用 `resources`。
3. **超时未支付订单**：后台 worker 每 30 秒扫描一次过期订单，自动取消并释放预占库存。

## 技术栈

版本以仓库中的 `package.json`、`services/api/go.mod` 和 Compose 配置为准。

| 层 | 选型 | 用途 |
| --- | --- | --- |
| 多端应用 | Expo SDK 57、React Native 0.86、React 19、Expo Router | 用户、商户、管理员共用 `apps/app`，靠路由组和独立会话键区分入口 |
| 类型与工具 | TypeScript 7、pnpm 12、Biome | 工作区管理、类型检查与格式检查 |
| API 服务 | Go 1.26、chi v5 | HTTP 路由、中间件、业务事务与后台 worker |
| API 契约 | OpenAPI 3.0.3、oapi-codegen、openapi-typescript | 从同一份契约生成 Go 服务端接口与 TypeScript 类型 |
| 数据访问 | PostgreSQL 17、pgx/v5、sqlc、goose | 类型化 SQL、数据库迁移、库存与交易一致性 |
| 缓存与限流 | Redis 7.4 | refresh token 加速、滑动窗口限流；refresh token 权威状态保存在 PostgreSQL |
| 文件与扫描 | 私有本地存储、ClamAV 1.5 | 上传配额、对象完整性、隔离扫描与授权下载 |
| 性能验证 | k6、Node.js 比对脚本、pprof | 绝对 SLO、同机基线回归检查与性能剖析 |

修改契约或 SQL 后运行 `bash scripts/gen.sh` 重新生成，不要手改生成物。

## 目录结构

```text
apps/app/                     Expo 多端应用（App + Web）
  app/                        用户端：登录、商品、购物车、地址簿、订单 / 售后 / 评价、收藏、数字资源
  app/merchant/               商户端：入驻登录、资源工作台、订单发货、退款售后
  app/admin/                  管理端：登录、模块开关与灰度、资源审核、退款仲裁
  src/api/                    API 客户端与会话存储
  src/                        会话、格式化、UI、资源与物流组件
packages/api-contract/        从 OpenAPI 生成的 TypeScript 类型
services/api/                 Go API 服务
  cmd/api/                    serve / migrate / version / healthcheck
  db/migrations/              内嵌 goose 迁移（0001–0010）
  db/queries/                 sqlc 查询源文件
  internal/httpapi/           接口、中间件、路由策略表与生成的服务端契约
  internal/service/           认证、商品、订单、地址、履约退款、评价收藏、资源等业务事务
  internal/resources/         资源模块、扫描 worker、扫描器与存储适配器
  internal/modules/           模块注册、配置与可见性判定
  internal/platform/          数据库、缓存、日志、连接限制与剖析
docs/                         契约、设计与上线准备文档
deploy/                       开发 / 压测 Compose 与 ClamAV 配置
scripts/                      启动、代码生成、隔离门禁、验收与守卫脚本
tools/loadtest/               k6 场景、测试数据、基线与比对脚本
```

## 快速开始

### 环境要求

- Node.js 22+、pnpm 12.8.1（根 `package.json` 已指定）。
- Go 1.26+、Docker Compose。
- Bash；Windows 使用 Git Bash，并确保 Node.js、Go、Docker 在 `PATH` 中可用。
- 可选：Python 3（变异守卫）、k6（性能门禁）、Chromium（浏览器验收，可用 `CHROME_PATH` 指定）。

以下命令均在仓库根目录执行。Compose 提供开发用的 PostgreSQL、Redis 和 ClamAV；上线配置见 [生产上线准备](docs/production-readiness.md)。

### 三步跑起来

```bash
# 1. 安装工作区依赖
pnpm install --frozen-lockfile

# 2. 启动 PostgreSQL / Redis / ClamAV 并执行数据库迁移
bash scripts/dev.sh

# 3. 构建并启动 API（默认 http://localhost:8080）
bash scripts/api.sh
```

另开一个终端启动前端：

```bash
pnpm --filter @itiao/app web       # 浏览器开发模式
pnpm --filter @itiao/app android   # Android 模拟器
pnpm --filter @itiao/app ios       # 需要 macOS / Xcode
```

> **Windows 提示**：也可以用 `bash scripts/dev-up.sh --no-web` 一步完成后端启动（构建 API、执行迁移、检查服务）。脚本把运行状态和日志写到 `.tmp/dev/`，可用 `source .tmp/dev/env.sh` 导入当前 shell。脚本不会自动写入演示商品，空库下商品列表为空是正常现象。

默认宿主端口：PostgreSQL `5432`、Redis `6379`、ClamAV `127.0.0.1:3310`、API `8080`。如果 PostgreSQL 端口被占用（或落在 Windows 保留端口段），用 `PG_COMPOSE_OVERRIDE` 指定个人 Compose 端口覆盖文件，并让 `DATABASE_URL` 与映射保持一致；`dev-up.sh` 会探测容器实际端口并给出提示。

### Web 静态预览

```bash
# 显式指定输出目录，与预览脚本一致
pnpm --filter @itiao/app exec expo export --platform web --output-dir dist-web
node scripts/preview-web.mjs --port 8081
```

预览地址为 `http://localhost:8081`。预览脚本会解析 Expo 导出的动态路由占位文件，支持 `/product/:id`、`/order/:id`、`/resource/:id` 等详情路径。已有静态产物时，Windows 可以直接运行 `bash scripts/dev-up.sh` 同时启动后端与预览。

### 入口一览

| 角色 | 路径 | 说明 |
| --- | --- | --- |
| 用户 | `/`、`/products`、`/product/:id`、`/cart`、`/addresses`、`/orders`、`/order/:id`、`/favorites` | 登录、浏览、下单、地址簿、售后、评价、收藏 |
| 数字资源 | `/resources`、`/resource/:id`、`/resource-entitlements` | 资源库、资源详情、我的下载 |
| 商户 | `/merchant/login`、`/merchant`、`/merchant/orders`、`/merchant/order/:id`、`/merchant/refunds` | 入驻登录、资源工作台、订单发货、退款售后 |
| 管理员 | `/admin/login`、`/admin`、`/admin/modules/:key`、`/admin/resources`、`/admin/refunds` | 登录、模块开关与灰度、资源审核、退款仲裁 |

三角色分别使用独立会话键：`itiao.session.v1`（用户）、`itiao.merchant.session.v1`（商户）、`itiao.admin.session.v1`（管理员）。API 默认地址：Android 模拟器为 `http://10.0.2.2:8080`，其他平台为 `http://localhost:8080`；真机调试前设置 `EXPO_PUBLIC_API_BASE_URL=http://<局域网 IP>:8080`。

### 常用配置

| 环境变量 | 本地默认值 | 用途 |
| --- | --- | --- |
| `DATABASE_URL` | `postgres://itiao:itiao@localhost:5432/itiao?sslmode=disable` | API、迁移和集成测试的 PostgreSQL 连接 |
| `REDIS_ADDR` | `localhost:6379` | Redis 地址 |
| `AUTH_PROVIDER` / `PAYMENT_PROVIDER` | `mock` | 本地模拟登录与支付 |
| `CORS_ALLOWED_ORIGINS` | 空 | 逗号分隔的精确 origin；dev 环境额外允许本地回环来源 |
| `EXPO_PUBLIC_API_BASE_URL` | 按平台选择 | 构建时内联的客户端 API 地址 |
| `RESOURCE_STORAGE_ROOT` | `.tmp/resources` | 相对 API 工作目录的私有文件根目录 |
| `RESOURCE_STORAGE_MAX_BYTES` | `10737418240`（10 GiB） | 单机存储总配额 |
| `RESOURCE_MAX_FILE_BYTES` | `104857600`（100 MiB） | 单文件上限，调整时同步修改 ClamAV 配置 |
| `RESOURCE_TRANSFER_TIMEOUT` | `10m` | API 上传 / 下载超时 |
| `EXPO_PUBLIC_RESOURCE_TRANSFER_TIMEOUT_MS` | `600000` | Web 上传超时，与 API 配置对齐 |
| `CLAMD_ADDR` | `127.0.0.1:3310` | ClamAV TCP 地址 |

首次启动 ClamAV 需要初始化病毒特征库。扫描器不可用、文件校验失败或超过扫描限制时，资源不会进入可发布状态。完整配置和备份恢复流程见 [数字资源模块](docs/digital-resources.md)。

## 验证与性能门禁

### 日常检查

```bash
pnpm lint
pnpm typecheck
node --test apps/app/src/api/client.resources.test.mjs tools/loadtest/scripts/compare.test.mjs
bash scripts/gen.sh    # 改了契约或 SQL 后重新生成并核对漂移
```

### 完整门禁（一条命令）

完整入口是 `scripts/check-all.sh`，共 12 项。它会先做「隔离环境校验」：目标数据库必须是可清空的专用库（库名匹配 `itiao_gate*`、库内有 `gate_meta.environment='isolated-gate'` 标记、Redis 使用逻辑库 15、存储目录在 `.tmp/gate*` 下），防止误把开发库或生产库清空。因此推荐直接用一键入口：

```bash
bash scripts/gate-isolation.sh run           # 重建隔离库→迁移→构建→起服务→跑 12 项→写证据→停服务
bash scripts/gate-isolation.sh run --quick   # 跳过需要活服务的 4 项
```

需要手动执行时：

```bash
bash scripts/gate-isolation.sh check     # 只校验当前环境能否作为门禁目标
bash scripts/gate-isolation.sh provision # 只重建隔离库 itiao_gate（并写入隔离标记）

export DATABASE_URL='postgres://itiao:itiao@localhost:25432/itiao_gate?sslmode=disable'
export REDIS_ADDR='localhost:6379' REDIS_DB=15 APP_ENV=dev AUTH_PROVIDER=mock PAYMENT_PROVIDER=mock
export RESOURCE_STORAGE_ROOT='.tmp/gate-resources/manual'
bash scripts/check-all.sh
```

12 项检查覆盖：变异残留自检、隔离环境校验、gofmt 与 go vet、生成物漂移、Go 测试、压测比对单测、变异验证（M1–M114）、依赖漏洞、性能门禁验证、安全探针、用户端端到端验收、模块化冒烟。

几个判定口径：

- Go 测试要求条数下限且 `SKIP=0`，不能只看退出码；`--quick` 仍要求数据库相关测试真实执行。
- 安全探针会在结尾故意把管理员登录打到 429，`check-all.sh` 会在探针与模块冒烟之间清理 `rl:*` 限流键。
- `gate-isolation.sh run` 会把隔离配置、迁移版本、退出码与各项信号写入 `.workbuddy/gate-evidence/<时间戳>/{evidence.json,summary.md,*.log}`。

### 两层性能判据

| 层 | 实现 | 判据 |
| --- | --- | --- |
| 绝对 SLO | `tools/loadtest/scenarios/*.js` 的 k6 thresholds | 延迟、错误率与 checks 的硬上限 |
| 基线回归 | `tools/loadtest/scripts/compare.mjs` | 同机基线中位数：p95 +20%、p99 +25%、吞吐 −10%、错误率绝对上限 0.5%；延迟还须超过绝对最小效应量 |

```bash
RECORD_BASELINE=1 RUNS=3 bash scripts/perf.sh   # 在当前机器建立基线
bash scripts/perf.sh                           # 与基线比对
bash scripts/verify-perf-gate.sh               # 注入延迟，验证门禁能识别回归
```

压测会重置并填充测试数据库（默认取 `DATABASE_URL` 指向的库，可用 `LOADTEST_PG_DB` 覆盖），只能针对隔离环境运行；基线不能跨机器直接比较，换环境后需重新记录。冒烟场景覆盖收藏 / 评价幂等与聚合评分；负载场景包含 `review_read`（匿名读评价 15/s）与 `favorite_write`（登录用户收藏 / 列表 / 取消 5/s）。容量曲线、噪声判据和剖析过程见 [容量探底](docs/capacity-probe.md)、[资源耗尽加固](docs/resource-hardening.md) 与 [pprof 用法](docs/profiling.md)。

### 最近一次验证（2026-12-23，--quick）

- **隔离环境 `--quick` 门禁**（`bash scripts/gate-isolation.sh run --quick`）：**exit 0，已执行 8/8 通过**（活服务 4 项按 `--quick` 跳过），耗时 1994.8s；证据在 `.workbuddy/gate-evidence/20261223-142536/`。隔离环境为 `itiao_gate@localhost:25432`、Redis DB 15、迁移版本 10。
- **Go 测试**：`PASS=772 / SKIP=0 / FAIL=0`（下限 380）；变异体 M1–M114（新增 M101–M114）全部被指定测试抓住；`govulncheck` 0 条可达漏洞；生成物无漂移。
- **前端**：`node --test apps/app/src/api/client.resources.test.mjs` 14/14；`tsc --noEmit` 与 `biome check` 通过。

### 历史验证（2026-12-22）

- **隔离环境全量门禁**（`bash scripts/gate-isolation.sh run`）：**exit 0，12/12 全部通过，耗时 1934.1s**；证据在 `.workbuddy/gate-evidence/20261222-170840/`（`check-all.log`、`evidence.json`、`summary.md`）。隔离环境为 `itiao_gate@localhost:25432`、Redis DB 15、迁移版本 8。
- **Go 测试**：`PASS=758 / SKIP=0 / FAIL=0`（下限 380）；变异体 M1–M100 全部被指定测试抓住；`govulncheck` 0 条可达漏洞；生成物无漂移。
- **性能门禁自证**：注入延迟后门禁正确报红（总 p95 27.25ms vs 基线 3.57ms），还原后转绿。
- **活服务检查**：`security-probe.mjs` 80 PASS / 0 FAIL / 0 WARN / 0 SKIP；`acceptance-app.mjs` 28/28；`module-smoke.mjs` 13/13。
- **补充浏览器回归（本机 raw CDP）**：退款失败保留输入、返回列表焦点刷新、管理端冷刷新、商户真实登录→工作台说明态→订单发货共 10/10；模块关闭说明态 2/2。
- 更早的浏览器业务全流程（24 项、21 张截图、桌面 1280×800）与历史数字保存在 [历史项目全景](docs/project-overview.md) 与 [生产上线准备](docs/production-readiness.md)，不能替代新版本的完整验收。

## 开发边界

### 已经可用，但仍是本地 mock 的部分

- **真实渠道**：微信登录、支付、渠道退款目前都是 mock（`AUTH_PROVIDER=mock`、`PAYMENT_PROVIDER=mock`）。`PAYMENT_PROVIDER=wechat` 尚未实现，生产模式目前无法启动；`ALLOW_MOCK_PROVIDERS_IN_PROD` 不能作为上线方案。
- **退款闭环**：用户申请 → 商户 / 平台裁决 → 订单状态流转 → 资源权益撤销已经实现并验证；真实渠道的退款单号、签名与回调需要接入真实支付 provider 后再验。
- **ClamAV**：扫描队列与降级逻辑可用，但真实恶意样本演练尚未做。

### 还没做的业务与工程项

- **商户经营面**：目前商户端是数字资源工作台 + 订单发货 + 退款售后；实物商品工作台、店铺装修、佣金与结算尚未实现。
- **订单状态机**：取消、确认收货、发货、退款、超时关单均已补齐，并统一经 `TransitionOrder`（`WHERE status = from_status` 的 CAS 单一写入口）流转，状态机规则集中在 `domain/order.go` 的 `allowedTransitions`。
- **内容模块**：`community`（社区图文）与 `video`（短视频）只有模块声明，接口与页面待建设。
- **存储拓扑**：数字资源使用单 API 实例的私有本地存储；多实例部署前需要 S3 兼容存储适配器、旧对象迁移与恢复验证。
- **会话存储**：原生端用 SecureStore，Web 用 localStorage；Web 端的会话方案与 XSS 风险仍需在生产设计中明确。
- **上线前演练**：独立目标的数据库 + 文件恢复演练、监控告警真实触发与恢复、生产配置与发布演练，详见 [生产上线准备](docs/production-readiness.md)。

TypeScript 7 用于应用类型检查；代码生成工具通过 npm 别名 `typescript5` 使用 TypeScript 5.9 的编译器 API。修改契约或 SQL 后运行仓库脚本 `bash scripts/gen.sh`，避免直接调用工具时解析到错误版本。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [OpenAPI 契约](docs/openapi/openapi.yaml) | API 路径、请求响应与前后端生成入口 |
| [数字资源模块](docs/digital-resources.md) | 上传、扫描、审核、交易、下载、监控与备份恢复 |
| [模块化设计](docs/modules.md) | 注册表、模块配置、可见性规则与扩展方法 |
| [生产上线准备](docs/production-readiness.md) | 发布验收顺序、真实渠道接入与历史验证记录 |
| [下一步方向建议](docs/next-direction.md) | 对标开源商城标杆的差距诊断与 P0–P3 路线（2026-12-22） |
| [历史项目全景](docs/project-overview.md) | 项目时间线、规模与历史实测记录 |
| [守卫方法论](docs/guard-methodology.md) | 验证边界、变异测试与防止无效通过 |
| [安全加固](docs/security-hardening.md) | 认证、权限、支付、请求限制与安全响应头 |
| [安全测试报告](docs/security-test-report.md) | 活服务攻击面探针与历史结果 |
| [安全实施计划](docs/security-plan.md) | 分阶段加固与执行记录 |
| [资源耗尽加固](docs/resource-hardening.md) | 连接、并发、熔断与过载行为 |
| [容量探底](docs/capacity-probe.md) | 阶梯压测、容量曲线与基线选择 |
| [性能剖析](docs/profiling.md) | pprof 配置、抓取与分析 |
| [商户与认证交付](docs/task13-delivery.md) | refresh 轮换、限流、商品审核与并发验证 |
