# itiao-mall · 一条商城

基于 Expo / React Native 与 Go 的多端商城，统一用户、商户和管理员入口，支持商品交易、数字资源上传审核与授权下载，并配备 OpenAPI 契约、PostgreSQL / Redis 和 k6 性能门禁。

![Expo SDK 57](https://img.shields.io/badge/Expo-SDK%2057-000020?logo=expo&logoColor=white)
![React Native 0.86](https://img.shields.io/badge/React%20Native-0.86-61DAFB?logo=react&logoColor=black)
![Go 1.26](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
![PostgreSQL 17](https://img.shields.io/badge/PostgreSQL-17-4169E1?logo=postgresql&logoColor=white)
![OpenAPI 3.0.3](https://img.shields.io/badge/OpenAPI-3.0.3-6BA539?logo=openapiinitiative&logoColor=white)
![k6](https://img.shields.io/badge/Performance-k6-7D64FF?logo=k6&logoColor=white)

面向 Android、iOS 和 Web，共用一个 Expo 应用与一套 Go API。当前已实现商城核心和数字资源流程，正在准备完整环境验收；真实微信登录、支付和退款仍待接入。

[项目能力](#项目能力) · [技术栈](#技术栈) · [目录结构](#目录结构) · [快速开始](#快速开始) · [验证与性能门禁](#验证与性能门禁) · [开发边界](#开发边界) · [文档导航](#文档导航)

## 项目能力

| 领域 | 当前实现 |
| --- | --- |
| 用户商城 | 登录、商品列表与详情、购物车、下单、模拟支付、订单查看 |
| 商户入口 | 入驻申请与登录、数字资源草稿、文件上传、扫描状态、提交审核、上下架；后端另有商品管理与审核接口 |
| 管理员入口 | 独立登录会话、模块管理、数字资源审核与驳回 |
| 数字资源 | 私有存储、流式 multipart 上传、SHA-256 校验、ClamAV 扫描队列、人工审核、免费领取、单独购买、下载权益、一次性下载票据和审计 |
| 交易一致性 | 条件扣减库存、下单幂等、支付回调去重、审核版本 CAS；数字资源支付确认与授权在同一事务内完成 |
| 身份与访问控制 | `user / merchant / admin` 三角色、JWT、refresh token 一次性轮换与重放检测、跨商户权限校验 |
| 扩展模块 | 注册表、模块开关、能力声明与可见性判定；`resources` 已有业务实现，`community / video` 目前仅有声明 |
| 工程验证 | Go 单元与集成测试、变异守卫、活服务安全探针、浏览器验收、k6 性能基线与回归比对 |

数字资源按「草稿 → 上传 → 扫描 → 提交审核 → 发布 → 领取或购买 → 授权下载」流转。资源模块默认关闭，由管理员在 `/admin` 启用 `resources` 后使用。

数字资源单独下单，数量固定为 1，不进入实物购物车，也不扣实物库存。订单进入 `REFUNDED` 时，数据库触发器撤销关联下载权益；可操作的退款申请与支付渠道退款流程仍待实现。

## 技术栈

版本以仓库中的 `package.json`、`services/api/go.mod` 和 Compose 配置为准。

| 层 | 选型 | 用途 |
| --- | --- | --- |
| 多端应用 | Expo SDK 57、React Native 0.86、React 19、Expo Router | 用户、商户、管理员共用 `apps/app`，以路由组和独立会话键区分入口 |
| 类型与工具 | TypeScript 7、pnpm 12、Biome | 工作区管理、类型检查和格式检查 |
| API 服务 | Go 1.26、chi v5 | HTTP 路由、中间件、业务事务与后台扫描 worker |
| API 契约 | OpenAPI 3.0.3、oapi-codegen、openapi-typescript | 从同一契约生成 Go 服务端接口与 TypeScript 类型 |
| 数据访问 | PostgreSQL 17、pgx/v5、sqlc、goose | 类型化 SQL、数据库迁移、库存与交易一致性 |
| 缓存与限流 | Redis 7.4 | refresh token 加速、滑动窗口限流与熔断；refresh token 的权威状态保存在 PostgreSQL |
| 文件与扫描 | 私有本地存储、ClamAV 1.5 | 上传配额、对象完整性、隔离扫描与授权下载 |
| 性能验证 | k6、Node.js 比对脚本、pprof | 绝对 SLO、同机基线回归检查与性能剖析 |

`docs/openapi/openapi.yaml` 是 API 契约真源。生成代码已纳入版本管理；修改契约或 SQL 后运行 `bash scripts/gen.sh`，不要手改生成物。

## 目录结构

```text
apps/app/                   Expo 多端应用
  app/                      用户商城与数字资源页面
  app/merchant/             商户入驻、登录与资源工作台
  app/admin/                管理员登录、模块管理与资源审核
  src/api/                  API 客户端与三角色会话存储
packages/api-contract/      从 OpenAPI 生成的 TypeScript 类型
services/api/              Go API 服务
  cmd/api/                  serve / migrate / version / healthcheck
  db/migrations/            内嵌 goose 迁移（0001–0005）
  db/queries/               sqlc 查询源文件
  internal/httpapi/         接口、中间件与生成的服务端契约
  internal/service/         认证、商品、订单与资源业务事务
  internal/resources/       资源模块、扫描 worker、扫描器与存储适配器
  internal/modules/         模块注册、配置与可见性判定
  internal/platform/        数据库、缓存、日志、连接限制与剖析
docs/                      契约、设计、历史验证与上线准备
deploy/                    开发 / 压测 Compose 与 ClamAV 配置
scripts/                   启动、代码生成、验收与守卫入口
tools/loadtest/            k6 场景、测试数据、基线与比对脚本
```

## 快速开始

### 环境要求

- Node.js 22+、pnpm 12.8.1（根 `package.json` 已指定）。
- Go 1.26+、Docker Compose。
- Bash；Windows 使用 Git Bash，并确保 Node.js、Go 和 Docker 在其 `PATH` 中可用。
- Python 3 用于变异守卫，k6 用于性能验收；浏览器验收需要 Chromium，可通过 `CHROME_PATH` 指定。

以下命令均从仓库根目录执行。Compose 提供本地 PostgreSQL、Redis 和 ClamAV，使用开发配置；生产部署要求见 [上线准备](docs/production-readiness.md)。

### 启动后端与应用

```bash
# 1. 安装工作区依赖
pnpm install --frozen-lockfile

# 2. 启动依赖并执行数据库迁移
bash scripts/dev.sh

# 3. 构建并启动 API，默认 http://localhost:8080
bash scripts/api.sh
```

另开终端启动前端：

```bash
pnpm --filter @itiao/app web       # Web 开发服务
# 或选择原生端
pnpm --filter @itiao/app android
pnpm --filter @itiao/app ios       # 需要 macOS / Xcode
```

Windows 上也可用 `bash scripts/dev-up.sh --no-web` 代替后端的两步启动。它包含 Windows 端口与进程探测，会构建 API、执行迁移并检查服务；运行状态与日志保存在 `.tmp/dev/`。脚本不自动填充演示商品，空数据库下商品列表为空是正常状态。

默认宿主端口为 PostgreSQL `5432`、Redis `6379`、ClamAV `127.0.0.1:3310`、API `8080`。若 PostgreSQL 端口需要覆盖，通过 `PG_COMPOSE_OVERRIDE` 指定个人 Compose 文件，并让 `DATABASE_URL` 与映射一致；`dev-up.sh` 会记录实际配置，可用 `source .tmp/dev/env.sh` 导入当前 shell。

### Web 静态预览

```bash
# 显式指定目录，与预览脚本保持一致
pnpm --filter @itiao/app exec expo export --platform web --output-dir dist-web
node scripts/preview-web.mjs --port 8081
```

预览地址为 `http://localhost:8081`。该脚本解析 Expo 导出的动态路由占位文件，支持 `/product/:id`、`/order/:id` 和 `/resource/:id` 等详情路径。已有静态产物时，Windows 可运行 `bash scripts/dev-up.sh` 启动后端与预览。

### 三角色入口

| 入口 | 路径 | 说明 |
| --- | --- | --- |
| 用户 | `/`、`/products`、`/cart`、`/orders` | 商城浏览与交易 |
| 数字资源 | `/resources`、`/resource/:id`、`/resource-entitlements` | 资源目录、详情与已领取 / 已购买资源 |
| 商户 | `/merchant/login`、`/merchant` | 入驻登录与资源工作台 |
| 管理员 | `/admin/login`、`/admin`、`/admin/resources` | 管理员登录、模块开关与资源审核 |

三角色分别使用 `itiao.session.v1`、`itiao.merchant.session.v1` 和 `itiao.admin.session.v1`。API 默认地址在 Android 模拟器中为 `http://10.0.2.2:8080`，其余平台为 `http://localhost:8080`；真机调试在启动或构建前设置 `EXPO_PUBLIC_API_BASE_URL=http://<局域网 IP>:8080`。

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

### 检查入口

```bash
pnpm lint
pnpm typecheck
node --test apps/app/src/api/client.resources.test.mjs tools/loadtest/scripts/compare.test.mjs
bash scripts/gen.sh
```

完整守门入口为 `scripts/check-all.sh`，共 12 项，覆盖**隔离环境门禁**、变异残留、格式与静态检查、生成物漂移、Go 测试、压测比对单测、变异验证、依赖漏洞、性能门禁验证、安全探针、用户端验收和模块冒烟。仓库目前以本地脚本执行这些检查。

```bash
# 推荐：一键准备隔离库、校验隔离环境、起服务、跑全量门禁并写证据（结束自动停服务）
bash scripts/gate-isolation.sh run
bash scripts/gate-isolation.sh run --quick   # 跳过需活服务的 4 项

# 单独校验当前环境是否可作门禁目标；单独重建隔离库 itiao_gate
bash scripts/gate-isolation.sh check
bash scripts/gate-isolation.sh provision

# 手动跑（先设隔离环境变量）
export DATABASE_URL='postgres://itiao:itiao@localhost:25432/itiao_gate?sslmode=disable'
export REDIS_ADDR='localhost:6379' REDIS_DB=15 APP_ENV=dev AUTH_PROVIDER=mock PAYMENT_PROVIDER=mock
export RESOURCE_STORAGE_ROOT='.tmp/gate-resources/manual'
bash scripts/check-all.sh --quick
bash scripts/check-all.sh
```

**隔离环境门禁（P0-6）**：`check-all.sh` 会先拒绝开发库/非回环数据库/非专用 Redis 逻辑库（必须 `REDIS_DB=15`）/非 `.tmp/gate*` 存储目录，并检查目标库带 `gate_meta.environment.kind='isolated-gate'` 标记；`provision` 只允许重建 `itiao_gate*` 库。`gate-isolation.sh run` 把迁移版本、check-all 退出码、Go 测试信号、探针、验收与模块冒烟结果写成 `.workbuddy/gate-evidence/<时间戳>/{evidence.json,summary.md,*.log}`。`check-all.sh` 在安全探针与模块冒烟之间会清理 `rl:*` 限流键（探针末尾故意把 admin 登录打到 429）。

`--quick` 跳过 4 项活服务检查（性能门禁验证、安全探针、用户端验收、模块冒烟），仍要求数据库集成测试执行。Go 测试必须满足数量下限且 `SKIP=0`，不能只依据退出码判定完整通过。性能脚本会重置并填充测试数据库（默认目标库取自 `DATABASE_URL`，可用 `LOADTEST_PG_DB` 覆盖），完整门禁只能针对可清空的隔离环境运行。压测场景含评价/收藏打点：冒烟覆盖收藏幂等/列表/详情状态、商户发货→确认收货→评价→聚合评分；负载新增 `review_read`（匿名读评价 15/s）与 `favorite_write`（登录用户收藏/列表/取消 5/s）。

### 两层性能判据

| 层 | 实现 | 判据 |
| --- | --- | --- |
| 绝对 SLO | `tools/loadtest/scenarios/*.js` 的 k6 thresholds | 延迟、错误率与 checks 的硬上限 |
| 基线回归 | `tools/loadtest/scripts/compare.mjs` | 同机基线中位数：p95 +20%、p99 +25%、吞吐 −10%、错误率绝对上限 0.5%；延迟还须超过绝对最小效应量 |

```bash
RECORD_BASELINE=1 RUNS=3 bash scripts/perf.sh   # 在当前机器建立基线
bash scripts/perf.sh                          # 与基线比对
bash scripts/verify-perf-gate.sh              # 注入延迟，验证门禁能识别回归
```

缺失指标会导致比对失败。基线不能跨机器直接比较；换环境后重新记录。容量曲线、噪声判据和剖析过程见 [容量探底](docs/capacity-probe.md)、[资源耗尽加固](docs/resource-hardening.md) 与 [pprof 用法](docs/profiling.md)。

### 最近记录的验证结果

以下为 [2026-12-22 隔离环境全量门禁记录](docs/production-readiness.md)（`.workbuddy/gate-evidence/20261222-161430/`）：

- **`scripts/check-all.sh` 12/12 通过**（隔离环境 `itiao_gate`、Redis DB 15、迁移版本 8，耗时 1939.8s）。
- Go 测试 `PASS=758 / SKIP=0 / FAIL=0`；变异体 M1–M100 全部被指定测试抓住，audit 残留自检通过。
- `verify-perf-gate.sh` 注入 25ms 后报红（总 p95 27.38ms vs 基线 3.57ms），还原后转绿；`govulncheck` 0 条可达漏洞。
- 活服务项：`security-probe.mjs` `80 PASS / 0 FAIL / 0 SKIP`；`acceptance-app.mjs` `28/28`；`module-smoke.mjs` `13/13`。
- 浏览器 UI 业务实测（computer use 独立桌面截图 + raw CDP 交互）`24/24`、21 张截图；桌面 1280×800 无横向溢出。
- 仍待完成：真实微信支付/登录 provider、恢复演练、监控告警、S3 兼容 Storage 与真实 ClamAV 样本演练；详见 [生产上线准备阶段](docs/production-readiness.md)。

更早的测试计数和性能数字保存在 [历史项目全景](docs/project-overview.md)，不能替代当前候选版本的完整验收。

## 开发边界

- **真实渠道**：微信登录与支付仍为 mock，真实退款流程待实现。生产默认拒绝 mock provider；上线需要真实渠道和交易验证，见 [上线准备](docs/production-readiness.md)。
- **前端覆盖**：已包含商户资源工作台与管理员模块 / 资源审核；完整商户店铺、实物商品工作台和订单履约界面尚未实现。
- **订单流转**：发货、完成、退款等状态尚无完整业务写入路径；领域状态机与实际 SQL 流转的统一仍是待处理项。
- **存储拓扑**：资源采用单 API 实例的私有本地存储；多实例部署前需要 S3 兼容存储适配器及迁移、恢复验证。
- **会话存储**：原生端使用 SecureStore，Web 使用 localStorage；Web 的会话方案与 XSS 风险需在生产设计中明确。
- **模块范围**：社区图文与短视频仅有模块声明，业务接口与前端入口待建设；多附件与资源版本管理也未纳入当前阶段。

TypeScript 7 用于应用类型检查；代码生成工具通过 npm 别名 `typescript5` 使用 TypeScript 5.9 的编译器 API。运行仓库包装脚本 `scripts/gen.sh`，避免直接调用工具时解析到错误版本。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [OpenAPI 契约](docs/openapi/openapi.yaml) | API 路径、请求响应与前后端生成入口 |
| [数字资源模块](docs/digital-resources.md) | 上传、扫描、审核、交易、下载、监控与备份恢复 |
| [模块化设计](docs/modules.md) | 注册表、模块配置、可见性规则与扩展方法 |
| [生产上线准备](docs/production-readiness.md) | 最近验证记录、真实渠道接入与发布验收清单 |
| [历史项目全景](docs/project-overview.md) | 截至 2026-10-23 的项目时间线、规模与实测记录 |
| [下一步方向建议](docs/next-direction.md) | 对标开源商城标杆的差距诊断与 P0–P3 路线（2026-12-22） |
| [守卫方法论](docs/guard-methodology.md) | 验证边界、变异测试与防止无效通过 |
| [安全加固](docs/security-hardening.md) | 认证、权限、支付、请求限制与安全响应头 |
| [安全测试报告](docs/security-test-report.md) | 活服务攻击面探针与历史结果 |
| [安全实施计划](docs/security-plan.md) | 分阶段加固与执行记录 |
| [资源耗尽加固](docs/resource-hardening.md) | 连接、并发、熔断与过载行为 |
| [容量探底](docs/capacity-probe.md) | 阶梯压测、容量曲线与基线选择 |
| [性能剖析](docs/profiling.md) | pprof 配置、抓取与分析 |
| [商户与认证交付](docs/task13-delivery.md) | refresh 轮换、限流、商品审核与并发验证 |
