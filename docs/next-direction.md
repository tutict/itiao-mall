# 下一步方向建议（2026-12-22）

> 本文回答一个问题：**参考开源商城标杆，itiao-mall 下一阶段该往哪走、先做什么、不做什么。**
> 现状口径来自 2026-12-22 检出的代码、`README.md`、`docs/production-readiness.md`、OpenAPI 契约与迁移 0001–0008。§4 的差距诊断为当日 M0 落地**前**的初始盘点，落地情况以各单元格「现状」与 §10 为准。
> 标杆信息检索于 2026-12-22，来源见文末。
> 本文不改写 `production-readiness.md` 既定的上线验收顺序；它补的是「与上线并行可做的非资质依赖项」以及「上线之后往哪走」。

## 1. 一句话结论

**工程地基是长板，业务闭环是短板。** 契约、权限、模块化、安全、压测门禁已经强过大多数开源商城；
缺的是「能收钱、能履约、能售后、能结算」的交易闭环和商户经营面。
下一步不加工程复杂度，把地基换成业务宽度：**P0 交易闭环 + 上线前置，P1 运营与内容最小闭环，P2 结算与数字资源深化，P3 规模化按指标触发。**

## 2. 战略取舍

| 判断 | 依据 |
| --- | --- |
| 定位：**多商户平台 + 数字资源**，不是营销驱动型单店商城 | 已有 user/merchant/admin 三角色、商户入驻审核、数字资源全链路、可插拔模块地基；这是差异化，不放弃 |
| 先补「交易与经营闭环」，后补「流量玩法」 | 订单履约/退款/商户端 MVP/用户基础面（P0-1~P0-4、P0-7）已于 2026-12-22 落地（§10）；但真实渠道、结算、搜索与营销仍是空白，此时做秒杀/拼团/分销是把流量引到未打磨的链路上 |
| 支付资质未到不构成停摆 | 状态机收口、商户端、退款流程（沙箱 provider）、地址/评价、搜索都能先做；真实渠道只占 P0 的一个格子 |
| 不加架构，只理边界 | 现单进程实测读接口 ≈10k req/s（`docs/capacity-probe.md`）；pprof 已定位到限流 Redis 往返，不是架构瓶颈 |
| 内容模块（community/video）后置但保留 | 模块注册表 + 开关 + 灰度地基已落地；先让 `resources` 跑通，再让 `community` 有一条最短闭环，`video` 再后置 |

## 3. 标杆项目拆解

| 项目 | 类型 | 值得借鉴 | 不照搬 |
| --- | --- | --- | --- |
| **mall**（macrozheng，Java/Spring Boot，Apache-2.0，8.5 万 Star） | 国内完整开源商城 | 功能清单的完整性：门户、推荐、搜索、购物车、订单、会员、优惠券、评价、售后、后台报表；订单/售后的状态与页面组织 | 单体 CRUD 式分层；大量营销与后台菜单耦合在一个后台；无模块开关与灰度 |
| **litemall**（Java/Vue/小程序） | 轻量商城 | 小团队可维护的商城面：专题、分类、品牌、新品/人气、优惠券、团购、评价、收藏、足迹、订单售后、统计报表 | 营销玩法密集（团购/砍价）但业务不完整；协议与架构偏学习型 |
| **mall4j / Tigshop / CRMEB 多商户版** | 多商户平台 | 平台-商户-用户三端隔离、商户工作台（商品/订单/发货/财务）、平台审核与佣金结算、对账单；Tigshop 的 Nuxt SSR 与多端统一思路 | 拼团/砍价/分销/大转盘等营销堆料（并发与风控成本高，当前无流量验证）；Mall4j 为 AGPL-3.0，商用前需评估 |
| **Medusa v2**（TypeScript，MIT） | 现代 headless 模块化 | 按业务域切模块：Cart / Order / Payment / Fulfillment / Inventory / Promotion / Pricing / Customer / Region / Sales Channel；workflow + 事件扩展点 | 不重写为独立模块系统：本项目「编译期全量 + 注册表 + 四方对账」已达成同等目标，交易域只需把边界和状态机理清 |
| **Saleor**（Python/Django，GraphQL） | 现代 headless 平台 | Channel 渠道/区域/币种模型；Promotions 与 Vouchers；Digital Products 官方 recipe；Marketplace 官方 recipe；3.23 用 PostgreSQL search vectors 做全文检索与排序；Webhooks/Apps 扩展生态 | 不提前做多币种/多区域；GraphQL 不强求；App 生态与 Marketplace 全貌远超当前阶段 |
| **Gumroad / Lemon Squeezy / Payhip / Sellfy** | 数字商品垂直 | **版本更新**：卖家上传新版本后老买家可见/可下载；**下载次数与有效期**限制；**license key** 及其退款后自动失效；明确的退款政策；更新后旧链接行为 | 托管平台的分成与税务代扣模式；本项目的资源走自营平台账本，需自己定义结算 |
| **多商户 marketplace 共性**（Mirakl/Sharetribe/行业指南） | 平台模式 | 卖家入驻与 KYC、商品治理、**佣金与结算/代管（escrow）**、订单拆分与分履约、退货/纠纷仲裁、评价与信任体系 | 实时分账/二清等强合规方案；先做「平台代收 + 周期结算」的账本模型 |

## 4. 差距诊断（对照本项目现状）

> 以下「现状」列为 2026-12-22 M0 落地**后**的更新；阶段标签保留原始优先级。

| 域 | 标杆共性 | 本项目现状 | 差距 |
| --- | --- | --- | --- |
| 订单流转 | 支付→发货→收货→完成/售后，状态集中管理 | ✅ 7 态状态机 + `domain/order.go` 的 `allowedTransitions`；`TransitionOrder`（带 `from_status` 的 CAS）是唯一状态写入口，回调 / 取消 / 发货 / 确认收货 / 退款 / 超时关单全部走它 | 仅余「状态机规则表全量数据驱动」的收尾，不再阻塞 |
| 履约与拆单 | 多商户按商户拆单/分履约、物流单号 | 一单一商户（`orders.merchant_id`）+ 物流快照已落地；`POST /merchant/orders/{id}/ship` 与用户 `cancel`/`confirm` 可用；无多商户拆单、多包裹/部分发货；物流单号手工填写 | **P1**（拆单粒度待拍板） |
| 支付与退款 | 真实支付、回调核对、退款闭环、幂等 | `PAYMENT_PROVIDER=mock`；真实微信登录/支付与渠道退款未实现（生产模式当前无法启动）；退款申请→商户/平台裁决→驳回恢复→成功撤权已落地（沙箱渠道，P0-4 ✅） | **P0**（真实渠道等资质） |
| 商户经营面 | 商品/订单/发货/售后/财务工作台 | 后端有商户商品管理与审核；`/merchant` 已有资源工作台、订单列表/详情、发货、退款审核；缺实物商品工作台、店铺与财务 | **P0/P1** |
| 用户基础面 | 地址簿、评价、收藏、物流、意见反馈 | 地址簿、评价、收藏、订单取消/售后申请、订单物流展示均已落地（P0-7 ✅）；缺物流轨迹自动查询与意见反馈 | **P1** |
| 售后/纠纷 | 退款申请→审核→退款→撤权，评价可申诉 | 迁移 0006 `order_refunds` + 用户/商户/平台接口与页面已落地；`REFUNDED` 触发器撤销资源下载权益；缺评价申诉/举报、部分退款与仲裁记录 | **P1** |
| 营销与计价 | 优惠券、满减、限时折扣，订单落优惠快照 | 无优惠券/活动表；订单项已快照 `title/unit_price/qty`，无优惠明细字段 | **P1** |
| 商品体系 | 类目/品牌/属性/多规格/SKU、库存流水 | `products` 有 `category`、`skus` 有规格字段；无品牌/属性/类目表、无库存流水、无图片管理确认 | **P1** |
| 搜索与发现 | 全文检索、筛选排序、推荐位 | PG 仅 `lower(title)` 索引；无搜索端点/推荐位 | **P1**（PG 起步，不先上 ES） |
| 内容模块 | 内容种草挂商品、审核、feed、归因 | `community`/`video` 仅模块声明，无端点/表/`FrontendManifest()` | **P1**（community 先行） |
| 运营后台 | 订单/售后/商户/内容审核、经营看板 | admin 只有模块管理与资源审核；资源指标基础已有 | **P1** |
| 资金结算 | 商户余额、佣金、结算周期、对账单 | 无账本/佣金/结算概念 | **P2**（依赖商业模式拍板） |
| 数字资源深化 | 版本更新、下载限制、license、多附件、对象存储 | 已有上传/扫描/审核/权益/一次性票据/审计；单实例本地存储；无版本/多附件/license/S3 | **P2** |
| 跨区域 | 渠道、币种、语言、税费、多仓 | 单区域单币种 | **P3**（仅跨境需求成立时） |

## 5. 现在不建议做（以及理由）

| 不做 | 理由 |
| --- | --- |
| 拆微服务、换语言、重写模块系统 | 单进程读接口 ≈10k req/s 未饱和；模块地基已完成目标；拆分带来的分布式一致性成本远大于收益 |
| 秒杀/拼团/砍价/分销/大转盘 | 需要高并发库存/风控/反刷与结算体系支撑；当前发货与退款都没闭环，先做只会放大坏账与售后 |
| 先上 Elasticsearch / Kafka / 数仓 | PG 全文（trigram/tsvector）与现有后台足以支撑首期；Saleor 3.23 也回落到 PG search vectors；有实测瓶颈再引入 |
| 先做 `video` 模块与内容全量 | 无内容供给与审核运营前，先做 `community` 的单一「图文挂商品」闭环即可验证价值 |
| 做实时分账/代付/二清 | 涉及支付合规与资金安全，需先定商业模式与渠道方案；P2 先做可对账的账本 |
| 提前上多币种/多语言/多仓 | 无跨境需求证据；先保持单区域简单模型 |
| 为支付资质停掉其余工作 | 大量 P0/P1 工作不依赖真实渠道（沙箱 provider 即可验证状态与幂等） |

## 6. 分阶段路线

> 出口约定（每阶段都必须满足，沿用本项目铁律）：
> 改契约必 `bash scripts/gen.sh` 且生成物无漂移；新端点必须登记路由策略表（默认拒绝）；
> 新增迁移与契约 enum 的 CHECK 同步；测试 `SKIP=0`；新增守卫配变异体；
> 用户端/商户端主线补进 `scripts/acceptance-app.mjs`；跨商户越权回 404。

### P0：交易闭环 + 上线前置（不依赖新资质部分优先）

| # | 工作 | 交付 | 验收 |
| --- | --- | --- | --- |
| P0-1 | **订单状态机收口** | 所有状态改写只经单一事务函数（`WHERE status = $from` CAS + 审计）；补齐超时关单 worker、用户取消、发货、确认收货、退款申请→审核→退款 的写入路径；消除回调/取消的手写 SQL 白名单 | 表驱动状态机测试；并发双写仅一个成功；状态与库存/权益副作用同事务；集成测试 `SKIP=0` |
| P0-2 | **按商户履约** | 下单按商户拆分履约单元（或 order_items 级履约状态）；商户订单列表/发货接口（单号、承运商）；用户订单详情展示物流单号与状态 | 拆单/部分发货/越权（A 商户操作 B 商户订单回 404）测试；`acceptance-app.mjs` 加主线 |
| P0-3 | **商户端 MVP** | 复用 `apps/app` 的 `/merchant` 路由组（不另起代码库，与 admin 决策一致）：商户订单、发货、售后处理、实物商品工作台；后端补 `GET /merchant/orders`、`POST /merchant/orders/{orderId}/ship` 等 | 路由策略表逐条登记；商户商品→用户下单→商户发货→用户确认收货 端到端通过 |
| P0-4 | **退款/售后闭环** | 退款申请表 + 退款单状态机（申请/驳回/退款中/成功/失败）+ 幂等键 + 支付 provider 退款接口 + 回调；订单 `REFUNDED` 后撤销资源权益（已有触发器）并拒签发票据；平台可介入 | 重复申请/并发审核/金额不符/退款后下载拒绝 回归；退款审计可查 |
| P0-5 | **真实支付/登录 provider 适配** | 微信登录与支付 APIv3 实现（provider 接口已存在，mock/生产校验已有）；资质未到则先完成沙箱/测试 provider 并对齐回调验签、金额核对、幂等 | 生产配置校验通过；回调乱序/重复/金额不符测试；资质到位后最小真实交易 |
| P0-6 | **上线验收**（沿用 `production-readiness.md` 1–5） | 隔离环境全量门禁、真实渠道、恢复演练、监控告警、S3 兼容 Storage 适配器（多实例前提） | `check-all.sh` 全绿且 `SKIP=0`；恢复演练与告警证据齐全 |
| P0-7 | **用户基础面**（可与 P0-2/3 并行） | 收货地址簿（订单落地址快照）✅；订单取消/退款入口 ✅；评价（仅已完成订单、一单一评）✅；收藏（收藏/取消 + 我的收藏）✅ | 快速下单带地址快照、地址修改不影响历史订单；评价越权/重复测试 |

```
依赖顺序：P0-1 → P0-2 → (P0-3 与 P0-4 并行) → P0-5 → P0-6
P0-7 无依赖，可插空做
```

### P1：可运营、可增长

| # | 工作 | 关键点 | 验收 |
| --- | --- | --- | --- |
| P1-1 | **营销与计价基础** | 优惠券（平台券/店铺券、满减/固定减）+ 商品限时折扣；**订单落原价/优惠/实付快照**，退款按实付比例退；先不做秒杀/拼团 | 计价规则表驱动测试；同一券并发核销唯一；退部分商品金额不错账 |
| P1-2 | **商品体系补齐** | 类目/品牌/属性/商品图片、多规格 SKU 选择器、库存流水与预警；审核版本与在售版本隔离 | 规格组合唯一、库存流水可对账、审核中不可改在售版 |
| P1-3 | **搜索与推荐（PG 起步）** | PG `tsvector`/trigram + 分类/价格筛选排序；首页新品/热门/关联商品位；先不引入 ES | 搜索契约与分页边界测试；索引与查询计划实测 |
| P1-4 | **community 最小闭环** | 图文发帖→挂商品→审核→feed→商品详情引流→下单归因；补 `community_*` 表与端点、`FrontendManifest()` 真实清单；复用模块开关/灰度/规则（按 `docs/modules.md` 加模块四步） | 模块关闭 404 / 开启可见；四方对账（契约 tag ↔ registry ↔ 表 ↔ 模块表）通过；内容越权与审核 CAS |
| P1-5 | **运营后台** | 订单/售后/商户/内容审核工作台；基础经营看板（GMV、订单量、退款率、商户排行、资源扫描与下载指标）；从 PG 聚合 + 缓存 | 看板口径写进文档；指标查询不拖慢交易链路（压测对比） |
| P1-6 | **用户信任面增强** | 物流轨迹（先手工单号展示，有单量再接快递 API）、意见反馈、店铺主页（商户资料/在售商品） | 端到端用例；隐私字段不进公开响应 |

### P2：平台化与差异化

| # | 工作 | 关键点 |
| --- | --- | --- |
| P2-1 | **资金结算** | 双录账本（订单入账、佣金扣减、退款冲正、结算单/提现）；佣金规则按商户/类目；周期结算与对账单；先「平台代收 + 周期结算」，不做实时分账/二清 |
| P2-2 | **数字资源深化** | 资源版本（新版本老买家可见/可选）、多附件、下载次数与有效期策略、license key（如卖软件）、S3 存储与多实例、可选水印/防扩散 |
| P2-3 | **内容与社区完整化** | 短视频（`video` 模块业务）、内容与商品关联运营、创作者激励（如需要）、内容治理与举报 |
| P2-4 | **开放与集成** | 商户 Webhook/事件订阅、API Key、ERP/物流服务商对接、导出对账单 |

### P3：规模化（按指标触发，不预做）

- 多区域/多币种/多语言（参考 Saleor channel / Medusa region），仅跨境需求成立时。
- 搜索独立化（Meilisearch/ES）、读缓存、异步队列、读写分离——由 pprof/k6 实测触发。
- 会员/积分/订阅、B2B 批发、强营销玩法（秒杀/拼团/分销）。

## 7. 关键路径与里程碑

```
M0（P0-1~P0-4）  交易闭环 + 商户端可发货可退款，沙箱渠道端到端可演示
M1（P0-5~P0-7）  真实渠道（等资质）+ 上线验收 + 用户基础面
M2（P1）         可运营：营销计价、搜索、community 闭环、运营看板
M3（P2）         可扩展：结算账本、数字资源版本化、视频与开放能力
M4（P3）         按数据触发规模化
```

## 8. 待工程师拍板

1. **商户端形态**：沿用 `apps/app` 的 `/merchant` 路由组（与 admin 决策一致，推荐），还是另起 `apps/merchant` 代码库？
2. **拆单粒度**：按商户拆子订单，还是订单项级履约状态？（影响订单表、商户查询与结算模型）
3. **资金结算**：是否做平台代收 + 周期结算？佣金规则按商户还是按类目？这决定 P2-1 的合规模板与账本设计。
4. **差异化优先级**：先做实物履约（地址/物流/退款）还是数字资源版本化/license？两者可并行但资源有限时需排先后。
5. **`community` 进入 P1 还是 P2**：取决于是否有内容供给与审核运营人手。
6. **沿用四条旧待拍板**（订单状态机收归、压测限流放宽、限流对 p99 的影响、Web token 存储方式）——订单状态机收归已随 P0-1 落地（`TransitionOrder` 单一 CAS 写入口）；**其余三条仍待拍板**：压测 / 生产限流是否放宽、限流对 p99 的影响是否在 SLO 预算内、Web 端 token 继续存 `localStorage` 还是改 BFF / httpOnly Cookie。

## 9. 参考来源（检索于 2026-12-22）

- macrozheng/mall：<https://github.com/macrozheng/mall>
- linlinjava/litemall：<https://github.com/linlinjava/litemall>
- 开源商城技术与功能对比（Tigshop / CRMEB / Mall4j / DSMall / VortMall）：<https://developer.aliyun.com/article/1772127>、<https://cloud.tencent.com.cn/developer/article/2778013>、<https://bbs.huaweicloud.cn/blogs/503841>
- Medusa Commerce Modules：<https://docs.medusajs.com/resources/commerce-modules>、<https://medusajs.com/modules/>
- Saleor Core Concepts / 3.23 版本说明：<https://docs.saleor.io/developer/>、<https://saleor.io/blog/3.23>
- Gumroad / Lemon Squeezy / Payhip 数字商品交付对比：<https://narwhalthepong.github.io/gumroad-license-check/delivering-digital-files-gumroad-lemon-squeezy-payhip-sellfy-etsy>
- 多商户 marketplace 运营模型与资金流：<https://elogic.co/?p=471685/>、<https://www.aktasdigital.com/en/blog/building-a-multi-vendor-marketplace-commission-and-seller-management>

## 10. 实施进展（2026-12-22，M0 已落地）

工程师拍板：**商户端沿用 `apps/app` 的 `/merchant` 路由组**（不另起 `apps/merchant`），先做 P0 交易闭环。

| 项 | 状态 | 落点 |
| --- | --- | --- |
| P0-1 订单状态机收口 | ✅ | `db/queries/fulfillment_refunds.sql` 的 `TransitionOrder` 是唯一状态写入口（带 `from_status` 的 CAS），`HandleNotify` / 取消 / 发货 / 确认收货 / 退款 / 超时关单全部走它；`domain/order.go` 补 `REFUNDING → PAID/SHIPPED` 恢复边；`service/fulfillment.go` 的 `RunOrderExpiryLoop` 在 `cmd/api/main.go` 启动，取消超时未支付单并释放实物库存 |
| P0-2 一单一商户 + 发货 + 确认收货 | ✅ | 迁移 0006：`orders.merchant_id`（回填仅单一商户历史单）+ 物流快照列；下单校验明细同商户；`POST /api/v1/merchant/orders/{id}/ship`（PAID→SHIPPED，同事务写物流，跨商户 404）；用户 `cancel` / `confirm` |
| P0-3 商户端 MVP（`/merchant`） | ✅ | 后端 `GET /api/v1/merchant/orders`、`GET /merchant/orders/{id}`、`POST /merchant/orders/{id}/ship`、`GET /merchant/refunds`、`POST /merchant/refunds/{id}/review`；前端 `app/merchant/{orders,order/[id],refunds}.tsx`，工作台加入口 |
| P0-4 退款售后闭环 | ✅（沙箱渠道） | 迁移 0006 `order_refunds`（部分唯一索引保证同一订单仅一张进行中退款单）+ `domain/refund.go` 状态机；`payment.Provider` 增加 `Refund`，Mock 以 `refund_no` 幂等返回；用户申请/查询、商户/平台裁决、驳回或渠道失败回退 `resume_status`、成功后 `REFUNDING→REFUNDED` 同事务触发撤权；平台 `GET /api/v1/admin/refunds`、`POST /api/v1/admin/refunds/{id}/review` 与 `admin/refunds.tsx` |
| P0-5 真实渠道适配 | ⏳ 未做（资质依赖） | `PAYMENT_PROVIDER=wechat` 仍显式启动失败；需微信支付 APIv3 商户号/证书后实现 `Prepay/ParseNotify/Refund` |
| P0-6 上线验收 | 🟡 隔离全量门禁已通过（2026-12-22 17:08） | `scripts/gate-isolation.sh check/provision/run`（隔离 env 校验、专用库 `itiao_gate` + 标记 `gate_meta.environment`、Redis DB 15、`.tmp/gate-resources` 存储、迁移版本校验、证据落 `.workbuddy/gate-evidence/<ts>/`）；`check-all.sh` 扩为 **12 项**（含隔离校验与探针后清 `rl:*`）。最新证据 `.workbuddy/gate-evidence/20261222-170840/`：**12/12 通过**，耗时 1934.1s，Go `PASS=758/SKIP=0`，M1–M100 全抓住，perf-gate 注入红（总 p95 27.25ms vs 基线 3.57ms）/还原绿，security-probe 80/0/0，acceptance 28/28，module-smoke 13/13；补充浏览器回归 10/10（含真实商户登录→工作台说明态→订单发货）与模块关闭说明态 2/2，更早一次业务全流程 24/24、21 张截图见 `20261222-161430`。改动已拆 5 个提交推送（`5e87b44`…`1a999a5`）。**剩余**：P0-5 真实支付/登录、独立目标恢复演练、监控告警、S3 兼容 Storage；从干净检出复现门禁待重跑 |
| P0-7 用户基础面 | ✅ 地址簿 + 评价 + 收藏均已做 | **地址簿**：迁移 0007 `user_addresses`（部分唯一索引 `user_addresses_default_uniq` 保证每用户最多一个默认地址）+ `db/queries/addresses.sql`（写操作先 `LockUserForAddress` 行锁串行化）；`service/address.go`：CRUD/设默认/删默认自动提升最新地址/每用户 20 条上限/手机号与长度校验，跨用户一律 404；`GET/POST /api/v1/addresses`、`PUT/DELETE /api/v1/addresses/{id}`、`POST /api/v1/addresses/{id}/default`（路由策略 `levelRoles user`、限流 `address.write`）。`CreateOrderRequest.address_id` 可选：实物订单必填（缺省取默认地址，无地址 400）、数字资源忽略；在扣库存前解析并快照进 `orders.shipping_name/phone/address`，改/删地址簿不影响历史订单。前端 `addresses.tsx`、`src/shipping.tsx`、结算必须选定默认地址；订单详情未发货也展示收货快照。**评价**：迁移 0008 `product_reviews`（`order_item_id UNIQUE` 保证一明细一评；rating CHECK 1–5、content ≤1000 字）+ `db/queries/reviews_favorites.sql`；`service/reviews_favorites.go` 仅 `COMPLETED` 订单可评（未完成 409、跨用户/未知订单/未知明细 404、重复评价 409、评分/内容校验 400）；`GET /api/v1/products/{id}/reviews` 公开分页（返回 `rating_avg/rating_count`），`POST /api/v1/orders/{id}/reviews` 仅 user；`ProductSummary`/`ProductDetail` 聚合 `rating_avg/rating_count`，`Order.reviews` 在用户订单详情/列表带出本单评价、`OrderItem.id` 为映射键。**收藏**：迁移 0008 `user_favorites(PK(user_id,product_id))`；`PUT/DELETE /api/v1/favorites/{productId}` 幂等（仅实物商品，未知/数字 404）、`GET /api/v1/favorites` 分页（`FavoriteItem.product` 摘要 + `favorited_at`），`ProductSummary.is_favorited` 匿名恒 false、登录后按 `optionalUserID` 注入；整段仅 user 角色 + 单一 `favorite.write` 限流档。前端：商品详情/列表展示评分摘要与收藏按钮（`product/[id].tsx` 含评价列表与评价空态）、`favorites.tsx` 我的收藏页、订单详情已完成明细可展开评分（1–5 星）+ 选填内容并提交、展示「我的评价」。压测/冒烟/安全探针/端到端脚本与 `tools/loadtest/lib/address.js` 已同步（在首次下单前建/取地址） |

已知缺口（诚实记录）：
- 退款渠道调用成功后若进程在落库前崩溃，退款单会停在 `PROCESSING`：已由后台补偿扫描（`cmd/api` 启动 `RunRefundCompensationLoop`，默认 1 分钟扫描、2 分钟 stale 门槛）与裁决接口对 `PROCESSING` 的 APPROVE 以同一 `refund_no` 幂等重放（S2）；真实渠道仍需保证按 `refund_no` 幂等。
- 前端未新增仓库内自动化测试（既有前端测试只覆盖 API client 资源方法，P0-7 起补了地址/评价/收藏方法 + 下单带 `address_id` 的 client 用例）；本轮以 `tsc --noEmit` 通过 + Go 集成测试（PASS=758 / SKIP=0）+ 变异体 M1–M100（新增 M92–M100 全被抓住）+ 活服务验收（acceptance-app 28/28、security-probe 80/0/0、module-smoke 13/13）为验证。浏览器回归脚本在 `.tmp/frontend-regression.mjs`（未入库）。
- 2026-12-22 追加修复（随 `1a999a5` 入库）：并发 401 刷新改为单飞、订单详情等页面水合竞态、`resources` 模块关闭时三端显示**说明态**（不再红字「资源不存在」）、`merchant/login.tsx` 表单校验与回归脚本商户密码；均已重新跑隔离门禁（`20261222-170840` 12/12）与浏览器回归（10/10 + 2/2）。
- 评价与收藏的已知缺口（本轮故意不做）：评价不支持修改/删除/追评/晒图、商户回复与申诉；匿名/非购买用户不能评价（按既定规则仅已完成订单可评）。收藏仅支持实物商品；`product_reviews` 点赞/举报等治理能力未做。
- 本轮额外修复：`service.go` 的 `normalizePage` 在 `pageSize=1` 且 `page` 较大时 `int32` 溢出（偏移绕回导致分页永远空集），已改为 `page-1 > MaxInt32/pageSize` 比较并补 3 条单测；订单详情页直接打开/刷新时会话尚未从 localStorage 水合就发请求得到 401「未登录」且不再重拉，已按其它页面模式等 `state.status === 'authed'` 再请求（acceptance 直接 `goto('/order/<id>')` 覆盖）。
- 压测脚本验收后注意：security-probe 末尾限流段会把 admin 入口额度打满 60s，紧接着跑 module-smoke 会 429（先等窗口过期或清 `rl:*`）。`apps/app` 的 Web 验收产物在 `dist-web`（需 `expo export --platform web --output-dir dist-web`；默认 `expo export` 输出到 `dist`，preview-web 不读它）。
