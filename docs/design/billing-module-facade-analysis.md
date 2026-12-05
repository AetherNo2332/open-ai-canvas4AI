# 财务计费内聚与门面/SDK 设计分析（2026-12-05 实测）

> 只读分析，未改生产代码、未提交、未 push。与 `module-extraction-opportunities-codegraph-survey.md` §3D 配套，本文回答「是否应内聚成独立模块、门面形态、复合根如何落地」。
> 证据源：`.codegraph/codegraph.db`（`node:sqlite` 只读聚合，脚本 `F:/tmp/cg-billing.mjs`）、源码逐行核对、git history、本地 `F:/Trae projects/open-ai-canvas4AI` fork。

## 0. 结论先行

1. **应内聚，但不是「把 15 个文件搬进一个包」**。15 个生产文件之间只有 **58 条跨文件调用边**，而计费簇对其他 app 簇有 **280 次调用**、被其他 app 簇调 **61 次**。真正的问题是**计费决策散落在 task / creation / ecommerce / provider 等调用点**，不是文件之间缺内聚。抽包的价值是**收口这些决策点**，不是搬运文件。
2. **三套协调器裁决：合法分层门面链，不是三份重复实现**——但存在**一层多余转发**。`finance_estimates.go:115-133`（5 个 Service 方法）与 `task_billing.go`（9 个方法）合计 14 个方法**零策略、零分支**，全部单行转发；唯一含策略的实现是 `taskruntime/billing.go`（空订单 no-op、错误脱敏截断、重试资格 fail-closed、待核对判定）。可压平一层，不可按「同名函数」判重。
3. **门面形态：`internal/billing` 单一入口 `*billing.Service`**，内部组合 `credit` / `order` / `payment` / `settlement` 子域；对外只暴露一个入口。`billing` 不 import `app` / `taskruntime`；`taskruntime` 保留 `BillingLifecycle` 端口，由 app 组合根把 billing 实例**反向注入**（现有 `task_terminal.go:53` 已是此形态）。
4. **「计费系统属于复合根」的落地**：项目术语为「组合根」（`AGENTS.md:62,72`；`browser-first-media-delivery-design.md:130` 用「复合根之一」）。含义是：计费是 app 组合根**一次性构造并注入**的内聚单元，它自身**不持有组合根、不 import app**。体现为三点：内部组合子域（composite）、外部一个入口（facade）、由 app 装配（wiring）。
5. **上游无更体系化实现，无需全取**。4AI fork 的 `finance.go` / `finance_estimates.go` / `payment.go` / `task_billing.go` / `taskruntime/billing.go` 与本地**忽略行尾后字节相同**；git history 的 `a11583e5a`（来源 2507eea2）与 `b2cf70177` 证明当前内核本身就是上游架构治理结果。
6. **第一步**：只搬纯函数建 `internal/billing` 骨架 + 登记 `package_roles.go`，**不动任何调用点**（可独立编译提交）。

## 1. 口径修正与 36.1% 的还原

| 口径 | 先前侦察 | 本次实测 | 说明 |
| --- | --- | --- | --- |
| 生产文件 / 行数 | 15 文件 / 5972 行 | **15 文件 / 3983 行** | `wc -l` 逐文件（finance/billing/credit/order/payment 前缀）；5972 应为「含测试」混合口径 |
| 含测试 | — | 30 文件 / 6032 行 | 16 生产（上述 15 + `task_billing.go` 60 行）+ 14 测试（1989 行）；3983+60+1989=6032 |
| 生产符号数 | 220 | 231 | codegraph `kind not in ('file','import')` 且非 `_test.go` |
| 簇内调用 | 240 | 240 = **182 单文件自调用 + 58 跨文件边** | 自调用计入内聚是内聚度虚高的主因 |
| 内聚度 | 36.1% | 240 / (240+280+26+118) = **36.1%** | 分母还原成功 |

**推论**：36.1% 里 **76%（182/240）来自 finance.go / payment.go / payment_export.go 等巨型文件的内部自调用**（分别 19 / 31 / 40 次）。跨文件内聚极弱。因此「低内聚」的真实含义是**策略外溢到 280 个跨簇调用点**，而非「15 个文件各干各的」。任何只做「文件搬家」的方案都不会改善这 280 次调用。

## 2. 真实边界

### 2.1 15 个生产文件职责分组

| 组 | 文件（行数） | 职责证据（codegraph 符号 / 函数定位） |
| --- | --- | --- |
| **估价 / 定价** | `finance_estimates.go`(148)、`credit_cost.go`(82)、`credit_policy.go`(169) | token 估算 `estimatedTokens:36`、`tokenEstimateAmount:62`、`requestedBillingQuantity:98`；成本快照 `snapshotCreditCost:23`、成本计算 `billingCreditCost:51`；策略 `validateCreditPolicy:34`、整数换算 `creditAmount:153`。⚠ `finance_estimates.go:115-133` 混入了 5 个计费转发方法，`:135-148` 混入兑换码函数 |
| **账变 / 订单** | `finance.go`(877) | 钱包/兑换/调整 `Wallet:110`、`RedeemCredits:143`、`AdminAdjustCredits:273`；下单 `taskBillingOrder:446`、`newBillingOrder:587`、`quoteBillingUsage:854`；人工核对 `ResolveBillingOrder:327`。**跨 4 职责**：账变+订单+定价+人工结算 |
| **结算 / 状态机** | `task_billing.go`(60) + `taskruntime/billing.go`(153) | app 侧 9 个单行转发；taskruntime 侧唯一策略内核（`CheckRetryEligibility:103`、`BillingFailureRequiresReview:123`、`BillingFailureUncertain:141`） |
| **退款 / 核对** | `billing_review.go`(48)、`billing_auto_refund.go`(190) | 只读巡检 `AuditBillingReview:13`；自动退回开关/扫描/退避 `billingAutoRefundSetting:33`、`autoRefundReviewBilling:138`。**与 15 文件内其他文件零跨文件调用** |
| **支付通道** | `payment.go`(633)、`payment_providers.go`(438)、`payment_reconciliation.go`(373)、`payment_export.go`(256)、`payment_products.go`(212)、`payment_settings.go`(212)、`payment_worker.go`(118)、`payment_plugins.go`(115)、`payment_order_create.go`(112) | 通知/查询/关单 `AcceptPaymentNotification:330`、`applyPaymentResult:474`；provider 配置；对账；CSV 导出；商品/汇率；worker；插件清单；下单准备。**内部自成一簇（约 33 条内部边）** |

**关键结构发现**：`finance.go`（积分账变/订单）与 `payment.go`（充值支付通道）之间**没有任何调用边**。二者只通过 repository 在「用户余额」处汇合。这支持「billing 是复合根、内部 credit/order/payment 低耦合子域」的设计，而不支持「一个庞大计费类」。

### 2.2 调用次数表（codegraph `edges(kind='calls')`，生产代码）

**簇间出入（顶层包）**

| 方向 | 包 | 次数 | 备注 |
| --- | --- | ---: | --- |
| OUT | app（其他簇） | 280 | **主要风险面**：策略散落点 |
| OUT | repository | 118 | 写库仍走既有 repository |
| OUT | production / platform / canvas / canvascommand / workbench / model / protocol / payment | 9 / 5 / 5 / 2 / 2 / 1 / 1 / 1 | 合计 26（域包） |
| IN | app（其他簇） | 61 | creation / ecommerce / provider 等入口 |
| IN | handler | 41 | HTTP 入口 |
| IN | taskruntime | 10 | **⚠ 同名误报，真实为 0**，见下 |
| IN | repository | 1 | — |

**簇内跨文件调用（top，完整 58 条）**

| 源 → 目标 | 次数 | 源 → 目标 | 次数 |
| --- | ---: | --- | ---: |
| finance.go → finance_estimates.go | 13 | payment_products.go → payment.go | 5 |
| payment_products.go → payment_settings.go | 4 | finance.go → credit_policy.go | 3 |
| payment.go → payment_order_create.go | 3 | payment.go → payment_worker.go | 3 |
| payment_order_create.go → payment_providers.go | 3 | payment_worker.go → payment.go | 3 |
| finance.go → credit_cost.go | 2 | payment.go → payment_providers.go | 2 |
| payment_order_create.go → payment.go / settings | 2 / 2 | payment_reconciliation.go → providers / worker / export | 各 2 |
| payment_worker.go → payment_reconciliation.go | 2 | credit_cost.go → credit_policy.go | 1 |
| payment.go → settings / export | 1 / 1 | payment_export.go → settings | 1 |
| payment_providers.go → payment_plugins.go | 1 | （其余 3 条各 1） | — |

**两处 codegraph 取证盲区（必须 grep 补证）**

1. `task_billing.go → taskruntime.BillingCoordinator` 的 **9 处转发边在 codegraph 中缺失**：receiver 是 struct 字段 `c.runtime`，类型推断失败。grep `c\.runtime\.` 得 9 处（`task_billing.go:26,30,34,38,42,46,50,54,58`）。不能据调用图断言「task_billing 不消费 taskruntime」。
2. `taskruntime → app/task_billing` 的 10 条边是**同名误报**：`taskruntime/terminal.go:20-25` 定义 `BillingLifecycle` 接口，`terminal.go:120,133` 调的是 `c.billing.MarkBillingUncertain` 等**接口方法**；具体实现由 `app/task_terminal.go:53` 把 `s.taskBilling()` 作为 adapter 注入。域包**没有** import app，依赖方向仍是 `app → taskruntime`。这正是「不要仅凭同名函数判重」的第二个反例。

## 3. 三套协调器辨析

### 3.1 逐行对比

| 维度 | `finance_estimates.go:115-133` | `task_billing.go` | `taskruntime/billing.go` |
| --- | --- | --- | --- |
| 形态 | `Service` 上的 5 个方法 | `taskBillingCoordinator` 类型（9 方法 + 1 构造 + alias + err 再导出） | `BillingCoordinator` 类型（9 方法 + 1 构造 + 1 端口 + 1 哨兵 + 1 工具函数） |
| 方法体 | `return s.taskBilling().X(...)` 单行 | `return c.runtime.X(...)` 单行 | 含 `if orderID == ""`、`errors.As`、`errors.Is`、类型探测、字符串 marker 循环 |
| 分支数 | 0 | 0 | 6 类策略分支 |
| I/O | 无 | 无 | 经 `BillingRepository` 窄端口 7 方法 |
| 数据流 | Service 方法 → taskBilling() → coordinator | coordinator → runtime coordinator → repo | 策略 + repo 调用，返回 `error` / `*model.BillingOrder` / `bool` |
| 职责 | 兼容既有 Service 调用点 | 兼容既有 `taskBilling()` 调用点，保留 `errTaskBillingReview` 别名 | **唯一策略真相** |

### 3.2 唯一策略清单（均在 taskruntime/billing.go）

| 策略 | 行 | 语义 |
| --- | --- | --- |
| 空订单 no-op | 39-41, 47-49, 55-57, 64-66, 77-79, 85-87, 93-95, 104-106, 124-125 | 全 9 方法一致：`orderID == ""` 直接返回零值 |
| 错误脱敏 + 截断 | 88, 96 | `kernel.TruncateRunes(RedactUpstreamAddress(errorText), 1000)` |
| 按秒结算能力探测 | 67-72 | repo 可选实现 `SettleBillingOrderWithAudioDuration`，否则回落常规结算 |
| 重试资格 fail-closed | 103-118 | 订单读取失败 / 订单不存在 / `BillingStatusUncertain` → 拒绝并返 `ErrBillingReview` |
| 待核对判定 | 123-139 | 上游终态（`generation.TerminalError`）不判不确定；连接中断 marker / 订单不可读 / 已有成功计费调用 → uncertain，不直接退款 |

### 3.3 裁决

**合法分层门面链，不是三份重复实现。** 依据不是「函数同名」，而是**实现体语义**：14 个门面方法没有任何 `if`/`switch`/错误构造，唯一策略在 taskruntime。此前判断成立。

**但补充裁决**：`finance_estimates.go:115-133` 与 `task_billing.go` 是**两层零逻辑转发**，属于可压平的冗余。压平后链变为 `Service → billing.Service`（一层门面 + 内核），不改变任何调用点签名。

## 4. 门面 / SDK 设计

### 4.1 `internal/billing` 导出 API 草案

```go
package billing

// Port 是 billing 对持久化的唯一窄依赖；由 app 组合根用 repository 适配。
// 禁止把 *repository.Repository 直接注入 billing。
type Port interface {
    BillingOrder(orderID string) (*model.BillingOrder, error)
    MarkBillingRunning(orderID string) error
    SettleBillingOrder(orderID, providerRequestID string) error
    SettleBillingOrderWithAudioDuration(orderID, providerRequestID string, durationMs int64) error
    RestoreRefundedBillingOrder(orderID, providerRequestID string) error
    RefundBillingOrder(orderID, reason string) error
    MarkBillingUncertain(orderID, reason string) error
    TaskHasSuccessfulBillableCall(taskID string) (bool, error)
}

// Service 是对外唯一入口：组合 credit/order/payment/settlement 子域。
type Service struct{ /* unexported */ }
func New(port Port) *Service

// 结算与状态（承接 taskruntime.BillingCoordinator 全部 9 方法）
func (s *Service) MarkBillingRunning(orderID string) error
func (s *Service) SettleBilling(orderID, providerRequestID string) error
func (s *Service) SettleWithAudioDuration(orderID, providerRequestID string, durationMs int64) error
func (s *Service) RestoreRefunded(orderID, providerRequestID string) error
func (s *Service) Refund(orderID, reason string) error
func (s *Service) MarkUncertain(orderID, reason string) error
func (s *Service) BillingOrder(orderID string) (*model.BillingOrder, error)
func (s *Service) CheckRetryEligibility(orderID string) error
func (s *Service) FailureRequiresReview(orderID, taskID string, err error) bool

// 估价 / 换算（纯函数，无 I/O）
type Estimate struct { InputTokens, OutputTokens int64; Err error }
func EstimateTaskTokens(input map[string]any, capability string) Estimate
func EstimateProxyTokens(body []byte) Estimate
func QuoteAmount(item *model.ChannelModel, est Estimate, multiplierBPS int64) (int64, error)
func CreditAmount(unitPrice, quantity, multiplierBPS int64) (int64, error)
func RequestedQuantity(capability string, config map[string]any) int64

// 订单（承接 finance.go 的下单与成本快照）
type ReserveParams struct { UserID, TaskID, IdempotencyKey, ChannelID, ModelKey, Capability, Scene string; Quantity int64; Estimate Estimate }
func (s *Service) ReserveOrder(ctx context.Context, p ReserveParams) (*model.BillingOrder, error)
func SnapshotCost(order *model.BillingOrder, tier *model.ChannelModelPriceTier, quantity int64, est Estimate)
```

### 4.2 错误语义（必须原样保留，不可静默回落）

| 错误 | 语义 | 来源 |
| --- | --- | --- |
| `ErrReviewRequired` | 订单不可安全推断，重试必须先人工核对 | `taskruntime.ErrBillingReview`，由 `ErrReviewRequired = ErrBillingReview` 兼容别名过渡 |
| `ErrInvalidParams` | 单价/数量/倍率非正，或 estimate 有误 | `credit_cost.go:155`、`finance_estimates.go:67` |
| `ErrAmountOverflow` | 整数乘法溢出 | `credit_policy.go:158`、`finance_estimates.go:74` |

三条硬约束：① 空订单 ID 恒为 no-op（保留 9 方法一致语义）；② 订单读取失败**不得**当作「无待核对订单」放行（fail-closed，`billing.go:101-102`）；③ 失败原因统一脱敏 + 截断 1000 runes，未知终态进 uncertain 而非直接退款。

### 4.3 回环规避

- `billing` 只 import `model` / `kernel` / `generation`（仅 `TerminalError` 分类）/ 标准库；**禁止 import `app` / `taskruntime` / `service` / `handler`**（`AGENTS.md:62,64,72`）。
- `taskruntime` 需要计费时**不 import billing**：继续用 `terminal.go:20-25` 的 `BillingLifecycle` 端口，由 app 组合根把 `*billing.Service` 作为 adapter 注入（`task_terminal.go:53` 现状）。这样 `billing` 与 `taskruntime` 零直接依赖，且 taskruntime 的 351 行终态策略不用改。
- 支付通道子域复用现有 `internal/payment`（3 文件 RPC 薄壳，registry/rpc/types），**不重建**。
- 新包须先登记 `architecture/package_roles.go` 的 `"billing": "domain"`，否则 `package_classification` 守卫报错。

### 4.4 「复合根」如何体现

| 复合根要素 | 落地形态 |
| --- | --- |
| **组合（composite）** | `billing` 内部组合 `credit`（额度/账变）、`order`（下单/快照）、`payment`（通道适配，复用 `internal/payment`）、`settlement`（结算/退款/核对）；四者之间只通过包内类型与 `Port` 协作，外部不可见 |
| **单一入口（facade）** | 只导出 `billing.New` + `*billing.Service`；`handler` / `creation` / `ecommerce` / `provider` / `canvas` / `platform` 全部经 app 消费这一个入口 |
| **由 app 装配（wiring）** | `newService`（`service.go:215-223`）一次性构造 `billing.New(repoAdapter)`，并存为 `Service` 字段；`taskBilling()` 退化为返回该字段，消除延迟创建分支 |
| **不持有组合根** | billing 不 import app；不做权限/HTTP/路由；写库经 `Port`，与「域包不得回头 import app/service」纪律一致 |

## 5. 落地顺序（可编译、可分次提交）

统一前置环境变量（每步命令都带）：

```bash
export GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp
cd "F:/Trae projects/open-ai-canvas/backend"
```

| 序 | 动作 | 编译/测试命令 | 验收 |
| --- | --- | --- | --- |
| 0 | 冻结基线：确认当前全绿 | `go build -p 1 ./... && go test -p 1 ./internal/app/... ./internal/taskruntime/... ./internal/architecture/...` | 全绿；记录基线 |
| 1 | 建 `internal/billing` 骨架：只搬**纯函数**（`Estimate*` / `QuoteAmount` / `CreditAmount` / `RequestedQuantity` / `FailureRequiresReview`），登记 `package_roles.go`；**不动调用点** | 同上 | 新包独立可编译；架构守卫通过；零生产调用点变更 |
| 2 | 迁 `taskruntime.BillingCoordinator` 策略入 `billing.Service`（含 `Port` 9 方法、`ErrReviewRequired`）；`taskruntime` 只留 `BillingLifecycle` 接口；`task_billing.go` 改为包装 `*billing.Service`；`taskruntime/billing_test.go` 随迁 | `go test -p 1 ./internal/billing/... ./internal/taskruntime/... ./internal/app/...` | 9 方法语义逐条对齐；fail-closed / 脱敏 / audio-duration 测试全绿 |
| 3 | 压平多余一层：`finance_estimates.go:115-133` 的 5 个 Service 方法改为直持 `*billing.Service`；`taskBilling()` 去掉延迟创建分支（`service.go:226-232`） | `go test -p 1 ./internal/app/...` | 21 处生产 `s.taskBilling()` 调用点零语义变更 |
| 4 | 按子域迁 `finance.go` / `payment_*.go` 的编排；app 侧留薄门面（符合 `architecture/responsibilities.go` 的迁移门面登记规则：仅类型别名 + 单 return 透传） | `go build -p 1 ./... && go test -p 1 ./...` | 280 次跨簇调用显著下降；`baseline.json` 对应条**同步下调或删除** |
| 5 | 开守卫：登记 billing 门面消费规则（参照 `capability-facade-guard-and-module-discovery.md` 分期纪律：先接线再开规则） | `go test -p 1 ./internal/architecture/...` | 负例测试证明绕过门面即失败；baseline 只减不增 |

每步一意图一提交，默认不 push。

## 6. 风险与上游同型检查

### 6.1 风险清单

| 风险 | 证据 | 缓解 |
| --- | --- | --- |
| **baseline.json 必然变化** | 计费相关豁免 **18 条**：`finance.go:file_lines max 877`、`payment.go:file_lines max 633`、`payment_products.go:topupProductFromRequest complexity 36`、`payment_providers.go:UpdatePaymentProviderConfig complexity 30`、`payment_reconciliation.go:comparePaymentReconciliation complexity 23`、`repository/finance_billing.go:file_lines 695 / settleBillingOrder.func1 complexity 49 / lines 208 / settleBillingOrder lines 235`、`payment-plugins/bill.go:23`、`epay.go:21` 等 | `AGENTS.md:64` 规定「改善后不下调会失败」；迁移与下调**同一提交**完成 |
| **测试迁移量** | 14 个计费测试文件（1989 行）+ `taskruntime/billing_test.go`(182 行)；共 2171 行 | 步骤 2 先迁内核测试；门面测试保留原断言，只换注入对象 |
| **调用点数量** | 生产 `s.taskBilling()` **21 处**（`provider_errors.go:101`、`provider_task_cancellation.go:99,172`、`provider_task_recovery.go:188,282,317`、`task_lifecycle.go:45,246,250`、`task_media_recovery.go:350`、`task_terminal.go:53`、`task_worker.go:242,243,540,556`、`video_processing.go:253`、`finance_estimates.go:116,120,124,128,132`）；测试 3 处。下单入口 `ReserveProxyBilling` / `newBillingOrderWithPriceTier` / `taskBillingOrder` / `newLogicalModelBillingOrder` 约 **20 处** | 逐条改，不批量替换；终态语义用现有测试锁定 |
| **重复扣费** | `CheckRetryEligibility:101-102` 明确「订单读取失败不能当作无待核对订单放行」 | 该分支单列负例测试，迁移后必须仍失败而非放行 |
| **codegraph 盲区** | 9 处转发边缺失 + 10 条同名误报（§2.2） | 以 grep / 源码为准，不单靠调用图验收 |

### 6.2 上游同型检查（按项目判据：HOW 取更体系化的一方，全取不自造）

| 检查 | 结果 |
| --- | --- |
| 4AI fork 是否有 `internal/billing` | **无**（`F:/Trae projects/open-ai-canvas4AI/backend/internal` 下无该目录） |
| 关键文件比对 | `diff --strip-trailing-cr`：`finance.go`、`finance_estimates.go`、`payment.go`、`task_billing.go`、`taskruntime/billing.go` **全部 SAME**（先前 DIFF 仅 CRLF/LF 差异） |
| 上游「独有」计费文件 | `repository/billing_authorization.go`、`model/credit_cost.go`、`app/drama_billing.go`、`app/creation_platform_billing.go`、`app/logical_model_billing.go`、`protocol/payment_rpc.go` —— 本地**全部已存在** |
| git history | `a11583e5a refactor(backend): 取入 taskruntime 计费终态基建 - 连 app 薄委托迁移（来源 2507eea2）`；`b2cf70177 refactor(quality): 架构治理 - 迁移任务计费与终态到 taskruntime`；分支含 `fork4ai/main` |
| 裁决 | **上游没有更体系化的计费实现**。当前 `taskruntime.BillingCoordinator` 已是上游同源内核；无需全取，也无需另造。本方案是在既有内核上收口，不与上游冲突 |

## 7. 边界声明

- 本文未修改任何生产代码、未 git add/commit/push；未触碰 `local-first-agent-product-plan.md` / `task-module-independence-assessment.md` 等并发文件。临时脚本仅在 `F:/tmp/cg-billing.mjs`。
- codegraph 数字表示相对密度，不直接等同业务耦合；所有裁决均经源码逐行复核。
- 「抽包」只搬规则与契约，写库仍经既有 `Port` → repository；不复制第二执行路径。
- 是否最终立项仍按产品减法判据人工裁决；本文只给边界、证据与可编译路径。
