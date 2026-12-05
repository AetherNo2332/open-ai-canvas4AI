# 拆包哲学与特例层归位施工：基础能力模块 × 通用门面

> 阅读顺序：先读 **§哲学总纲**（普适原则），再读 §0–§9 的实例推导。后者是前者的应用场景，不是主题；换一套业务（drama / ecommerce / 未来的电商产品型）时照总纲推导，不照抄具体包名。

> 状态：**规划方案，未实施**。本文只新增文档，不改生产代码、不改配置/测试、不在主工作区 `git add/commit/push`。
> 定位：是 `app-composition-root-cutover-plan.md`（PR #185，已追加三层裁决 commit）的**施工细分**，只覆盖 B1–B4a 里「特例中间层处置」这一条主线；cutover 文档的其余批次（ark/drama/ecommerce/cloud_agent/capability 跨端契约）不在本文范围。
> 订正（同 PR 第 5 个 commit）：本文旧稿「service 21 文件」为笔误，已订正为实测 **22 文件 / 827 行 / 0 func / 679 别名 / 686 处 `app.` 引用**，与 cutover 主体文档口径统一；仅数字订正，裁决与施工细节不变。
> 证据基线：`replay-4ai-base` / HEAD `6a461bdfd`；4AI `origin/main = 54d3f9f6`；codegraph `4,788 files / 81,897 nodes / 291,783 edges`。四份只读洞察报告在 `request-logs/2026-12-05/`（gitignore），本文收敛其结论并统一数字口径。
> 输入报告：`container-minimal-shape.md`（容器形态）、`billing-ownership-paradox.md`（计费悖论）、`canvastasks-split-check.md`（canvas 逐处切分）、`previs-emotion-deadcode-check.md`（死代码核实），以及更早的 `taskruntime-elimination-check.md` / `canvas-tasks-elimination-check.md` / `intermediate-layer-genesis-and-upstream.md`。

## 哲学总纲：拆包与架构安排的思路（本文真正的主题）

> `taskruntime` / `canvas/tasks` / 计费 / previs 的逐处拆解只是**例证**。本节是可迁移到任何模块（drama / ecommerce / media / 未来电商产品型）的拆包方法论；§1–§9 是它在当前特例层上的一次完整演示。

### P0 · 拆包的目标是「可复用的通用能力」，不是「把代码挪个地方」

一次拆包是否成立，只看一个终局判据：**拆出来的门面能否被后续别的模块消费，且实现逻辑具有通用性**。若拆完只是把 A 模块的代码原样搬进 B 包、门面仍带着「谁在用」的语义，那是搬家的假收口。因此拆包时先问三件事：

1. 这里的**通用能力**是什么（与消费者无关的那部分）？
2. 这里的**消费特例**是什么（只有当前调用方才需要的组合与状态）？
3. 通用能力能不能做成单调门面，让下一个模块直接复用，而不是复制一份？

### P1 · 两层包：基础功能模块包 + 业务领域包

整个后端收敛到两类顶层包，**不设第三类中间层**：

| 包类 | 职责 | 判据 | 当前成员 |
| --- | --- | --- | --- |
| **基础功能模块包** | 提供单调、可复用的能力；单一入口、单一真相源、契约测试 | **不记「谁在用、用来干嘛」**；能力对任何消费者形状一致 | generation / billing / canvas.RW / provider / assets(media) / kernel / repository |
| **业务领域包** | 持有状态机、runtime 循环、业务规则；组合基础能力完成 use case | 知道「谁在用、为什么用」是它的本分 | drama / ecommerce / shortplay / cloudagent / task |

判别口诀：**能力一旦开始记住消费者，就已越界**——它不属于基础功能包，必须回拆到业务领域包（或其私有子包）。这条口诀贯穿本文全部具体裁决：计费判定带 taskID → 回 task/runtime；emotion 图像合成不记消费者 → 下沉 assets；`Apply*` 只做 `Document→Document`、零 I/O → 留基础层。

### P2 · 特例包的处理：按逻辑与分类把职能拆散归位，不是整体平移、也不是另立一层

业务在组合多个基础能力时，会产生只服务特定消费者的**特例包**。它不是天然该存在的东西——它只是消费侧为避免自身膨胀而外置的「跨能力状态机 + 窄 Port」，偶然有「包」的外形，没有「多域共享」的实质。处理特例包的正确姿势是**分类拆解**：

```
特例包
 ├─ 单调能力 / 纯规则（不记消费者） → 下沉基础功能模块包，成为可复用门面
 ├─ 跨能力状态机 + 消费特例      → 归位业务领域包的私有适配器/子包（不设顶层包）
 ├─ 单行转发薄壳                  → 删除，调用方直连目标门面
 └─ 死代码（确认零生产调用）      → 冻结/删除，但保留仍活的存量链
```

**反模式一：把特例整体平移成新包**（如把 `canvas/tasks` 原样搬成 `task/canvasbinding`）。这只是换个位置，门面仍然不通用、实现仍然带消费语义。平移是迁移手段，不是架构结论；平移后必须继续按上面四类拆干净。

**反模式二：为消除 repository 直连而把状态机塞进门面**。直连是状态机持久化的本体，收口到别的门面只会切碎状态机。判定标准是服务对象：门面服务**通用能力**，状态机服务**特定消费者**。

### P3 · 判据的可执行化：D / S / M 三问

P2 的分类要靠客观判据落地，避免「我觉得该拆」的主观争论：

```
保留为独立层  ⟺  D ≥ 2  且  S  且  !M
否则按 P2 四类拆解归位
```

- **D** = 生产 import 它的不同顶层域数（唯一硬指标，codegraph `in` 的消费者域分布实测）——**一个特例层若只有一个消费域，就没有「层」的正当性**。
- **S** = 是否持有跨能力状态机。
- **M** = 能否被单一单调能力吸收而不记「谁在用」。

三条同时成立才配叫「层」；否则 `S ∧ !M` 随业务域归位，`!S ∨ M` 拆散进基础能力或直接删薄壳。本文 §1 对 `taskruntime`（D=1）与 `canvas/tasks`（有效业务 D=1）的拆解，正是这条判据的两次套用。

### P4 · 依赖方向：组合根拆空，业务包消费门面，不反转守卫

- **组合根只做装配，不做能力**。真正的组合根是 `cmd/server`（`service.New` 一次性装配），不是 `app`；`app` 是业务实现与装配混住的大杂烩，要**拆空至消失**，不保留为底座被域包 import。
- **消费链单向**：`handler → service（纯别名）→ 业务领域包 → 基础功能模块包 → 底座`。业务包优先消费模块门面，不直接消费组合根、不直连底座。
- **不反转依赖守卫**（`architecture/check.go:140-152` 禁止域包 import app）：业务包和门面包同为域包，域包间调用本就合法；要「域包 import app」就是反转方向、拆掉打洞守卫的防线。**目标结构不需要反转守卫就能实现**——这是最容易踩的认知坑。
- **打洞冻结**：拆包过程中用 `capabilityRules` 冻结新增绕过门面的直调，baseline 只减不增；没有守卫，拆出的门面会被新代码绕过。

### P5 · 门面即窄边界：跨包必过门面、越窄越好、业务语义互不透明

「门面」不是可有可无的包装，而是**包与包之间唯一的合法接缝**。三条约束层层递进：

1. **跨包必过门面**（结构性封装）。一个包要消费另一包的能力，只经其门面，不绕过门面直连内部结构或数据表。这与 P4 的 `capabilityRules` 打洞冻结是同一件事的两面：门面定义合法接缝，守卫冻结绕过接缝的直调。**边界要说清**：这条约束的是**跨业务语义的模块之间**；同一个业务域私有子包与其自有状态机的持久化之间（如 `task/canvasbinding` 内的 repository 直连）属于模块内部实现，不构成跨包打洞——这正是 §4 里 C 类 34 处直连可原样平移、不必收口门面的原因。
2. **门面越窄越好**（接口最小化）。门面只暴露对方完成其职责所必需的最小方法集；宽门面等于把内部实现摊开，迟早迫使消费者理解它不该理解的东西。`CanvasMutator` 最小只需 **1 个方法** `ExecuteMutator`（§2）就是范例——不搬整个 `commands.Service`，只给一条通用写入缝。
3. **业务语义互不透明**（信息隐藏）。门面签名与返回里不出现消费者所属领域的概念——对方**不需要知道、也不应该知道**自己被谁、为何调用。**billing 不知道 taskID** 是这条的教科书例证：taskID 是 task 域的业务语义，计费只需订单级事实，于是判定改收 `FailureFacts`（§3）；同理 `Apply*` 保持 `Document→Document` 不感知任务绑定、`ExecuteMutator` 去掉 `task_submit/task_result` 白名单。能力一旦在签名里带上对方领域概念，就等于把对方业务语义泄露进基础层，P1 的「不记谁在用」随之失守。

前两条是**形态约束**，第三条靠三条手法兑现（本文每个实例都遵循）：

- **去场景化**：方法名与入参不带当前消费者语义。`CheckRetryEligibility` → 订单级 `ValidateOrderForRetry`；计费判定收通用事实而非 taskID。
- **窄 Port 定义在消费侧**：基础能力不知道消费者，消费者定义自己需要的窄 Port（如 `BillingLifecycle` @ `terminal.go:20-25`），由组合根注入实现；这同时保证 commands 零 task import（`activeCanvasConsumer` 本地形状）。
- **纯规则与状态分离**：纯函数（估价、脱敏、图像合成、媒体版本规则、能力契约）下沉无 I/O 的基础包；状态机留在业务域。纯规则天然可复用，状态机天生属于特定消费者。

**判别口诀**：看一个门面合不合格，问一句——「把消费者换成另一个业务模块，这个门面的签名还成立吗？」成立说明业务语义已隔离、门面可复用；不成立（签名里还留着 taskID / 故事板 / 某个 role 语义）就是泄露，按上面三条回炉。这条口诀直接来源于用户裁决：不同包之间一定有门面，门面窄就好，不同业务语义的内容对不同模块不透明。

### P6 · 架构收口与窄测试是同一件事的两面

测试粒度的瓶颈从来不是测试框架，而是**组合根没有边界**。模块抽成域包后自然获得 `directory → group` 映射，`affected` 才能按 `-run` 收窄；app 内 628 文件没有 owner，改一处就落进 `!owner → global` 走全量。因此：

- 拆包与 `policy.packages` 映射放**同一 commit**；
- `full` 继续做发布门禁，只让日常 `affected` 收窄——**拆空降低的是日常测试成本，不是质量门禁总量**。

### P7 · HOW 取上游，产品减法本地守

- 4AI 上游有更体系化的实现就全取；本地差异合入只允许「编译适配」与「产品减法保护」。
- 上游同型的死代码/设计取向不修；例外仅安全、数据损坏、阻塞在途交付。
- 本文所有拆解在 `origin/main = 54d3f9f6` 上均无先例，属**相对上游的主动收敛**，合流差异成本已逐项记录（§8）。可借鉴的 HOW 是上游退役 subagent 的 `6725a8102`：**先统一入口 → 逐项并入既有能力 → 最后删包**。

### 从哲学到实例：阅读地图

| 原则 | 本文例证 | 拆出的可复用产物 |
| --- | --- | --- |
| P1 两层包 | §2 `billing` 只出订单级单调动作 | `billing.Service`（任何模块可复用计费） |
| P2 分类拆解 | §4 `canvas/tasks` 37 处直连分 A/B/C | `ExecuteMutator` 通用写入缝（去 task 硬编码） |
| P3 D/S/M | §1 两层 D=1 判拆解 | — |
| P4 依赖方向 | §2 `task/runtime` 走消费侧 Port | `BillingLifecycle` 端口形态 |
| P5 窄门面+语义不透明 | §2 `ExecuteMutator` 单方法缝、§3 billing 不看 taskID、§5 emotion 下沉 | `assets.CompositeEmotion`、`FailureFacts`、`ExecuteMutator` |
| P6 窄测试 | §7 四个新容器登记 group pattern | `policy.packages` 映射 |
| P7 上游纪律 | §8 逐文件 hash 同型核验 | 合流差异清单 |

---

## 0. 结论先行

| 决策项 | 裁决 |
| --- | --- |
| 特例层存废判别式 | 保留为层 ⟺ **D ≥ 2 且 S 且 !M**；否则拆解归位。D=生产 import 它的不同顶层域数（唯一硬指标），S=持有跨能力状态机，M=能被单一单调能力吸收而不记「谁在用」。`taskruntime` D=1、`canvas/tasks` 有效业务 D=1 → **两层都拆解归位，不保留顶层中间层**。 |
| 拆解不是删除 | 三层裁决不变：①业务编排持状态机；②特例**归位到消费侧私有适配器/子包**（不设新顶层层）；③基础能力只出单调能力。所有「拆解」= 逻辑搬进 ①③，不是丢弃逻辑。 |
| 核心悖论解法 | 计费判定 `BillingFailureRequiresReview(taskID,…)` **不进 billing**，留消费侧 `task/runtime`，用 `BillingLifecycle`/`BillingReviewPolicy` 窄 Port 注入；billing 只暴露 8 个订单级单调动作。**让 billing 永远看不到 taskID**。 |
| 门面形态原则 | 跨包**必过门面**（守卫冻结绕过接缝的直调）、门面**越窄越好**（`CanvasMutator` 单方法 `ExecuteMutator`）、**业务语义互不透明**（签名不出现对方领域概念，billing 不看 taskID 即此例）。判别口诀：把消费者换成另一个业务模块，签名仍成立才算隔离干净。边界：只约束跨业务语义模块之间；同域私有子包的持久化直连（§4 C 类 34 处）不算打洞。 |
| canvas 直连处置 | 严格 **37 处** repository 直连：A（已被 Apply* 覆盖）**0** / B（事务与写锁原语，可收口门面）**3** / C（状态机持久化本体，随包迁移）**34**。**不能用「消除直连」驱动迁移**——C 类收口到别的门面只会切碎状态机；整包平移 11 生产+19 测试到 `task/canvasbinding`，37 处先原样照搬。 |
| 死代码边界 | `SubmitPrevis` 提交链确为死代码（文件在、零生产调用），但 **previs 存量写回链仍活**——不能连 `migrations_previs_render.go`/`TaskTypePrevisRender`/`ApplyPrevisResult`/`materializer.go:96-130` 一起删。`emotion.go` 是**活跃代码但错置**，须迁 assets（assets 目前无合成 API，属新增基础能力，不是复用）。 |
| 构建顺序 | `kernel 脱敏/generation 错误事实` → `billing` 骨架 →（`billing.Service` ‖ `canvas.RW` 最小 `ExecuteMutator` 缝）→ `task/runtime` → `task Facade` → `task/canvasbinding`（等 CanvasMutator）。四个目标目录当前**全部不存在**，属相对 4AI 上游的主动新增。 |
| 窄测试 | 三个新容器各登记一条 `policy.packages`；`backendShared` 的 `app/task_` 在 B2 后移出、`app/service.go` 在 B5 后移出。全量 `full` 仍是发布门禁，不取消。 |

### 数字口径统一（四份报告有分歧，本文以此为唯一口径）

| 项 | 本文口径 | 分歧来源 |
| --- | --- | --- |
| canvas/tasks 文件数 | **30**（11 生产 + 19 测试） | `canvastasks-split-check.md` 用 `git ls-files` + `git ls-tree origin/main` 双源实测；`container-minimal-shape.md` 的 32 为旧稿口径。 |
| repository 直连数 | **37**（严格词边界，含漏计的 `materializer.go:280`/`previs.go:79`） | `canvastasks-split-check.md` 逐处表可复算；早期报告 36 漏 2 处，`container` 报告 39 含 `tx.Err`/`IsMissing` 等非持久化助手。 |
| 计费方法计数 | 10 函数口径 A=7/B=2/C=1；9 个 `BillingCoordinator` 方法口径 **8.5/9 可进 billing** | 两口径都对，取决于是否把纯函数 `BillingFailureUncertain` 与 `CheckRetryEligibility` 分开计。 |
| service 别名 | 22 文件 / 827 行 / 0 func / 679 别名 / 686 处 `app.` | git 实测：`git ls-files 'backend/internal/service/*.go'` = 22、`git grep '^func'` 零命中、别名 679（`= app.X` 定义）、引用 686（`app.` 总量）。两口径都对，统计对象不同；旧稿 21 为笔误。 |

## 1. 判别式（将来判断任何新特例层）· 演示 P3

```
保留为层  ⟺  D ≥ 2  且  S  且  !M
否则消除：S 且 !M → 随业务域归位（私有适配器/子包，不设顶层包）
          !S 或 M  →  拆散并入单调基础能力 / 直接删薄委托
```
- **D** = 生产 import 它的不同顶层域数（唯一硬指标；codegraph `in` 的消费者域分布实测）。
- **S** = 是否持有跨能力状态机。
- **M** = 能否被单一单调能力吸收而不记「谁在用」。

套用：

| 层 | D | S | M | 判定 | 实测证据 |
| --- | --- | --- | --- | --- | --- |
| `taskruntime` | 1（仅 app） | 是 | 否（8/9 单调，1 个不可） | 拆解归位 | `calls in=0`（codegraph）；9 个单行转发 `app/task_billing.go:26-60`；引入提交 `b2cf70177` 一次性架构治理 |
| `canvas/tasks` | 2（app + TS codegen），有效业务 1 | 是 | 否（6 台状态机不可吸收） | 取消跨层身份，归 `task/canvasbinding` | `Consumer` 18 处里 15 集中在 `cloud_agent_storyboard_generation.go`；第二域是 `commands/generate/main.go:91` 契约生成器 |

## 2. 目标容器最小可行形态 · 演示 P1 / P4 / P5

四个目录当前全不存在：`internal/task`、`internal/billing`、`task/runtime`、`task/canvasbinding`；两个门面符号 `canvas.RW`/`CanvasMutator`/`ExecuteMutator` 在 `*.go` 全仓 0 命中（仅 docs 草案）。

### 2.1 `internal/billing`（基础能力，单调）

最小可编译形态 = 1 个 Port + 1 个 Service + 8 个订单级方法 + 3 个纯估价符号：

| 归属 | 符号 | 证据 |
| --- | --- | --- |
| `billing.Port`（8 方法） | `BillingRepository` 去掉 `TaskHasSuccessfulBillableCall` 后的 7 订单方法 + 端口定型 | `taskruntime/billing.go:14-22`；设计稿 `billing-module-facade-analysis.md:112-121` |
| `billing.Service`（8 方法） | `MarkBillingRunning` / `SettleBilling` / `BillingOrder` / `SettleBillingWithAudioDuration` / `RestoreRefundedBilling` / `RefundBilling` / `MarkBillingUncertain` / `CheckRetryEligibility`（改名订单级语义，`ErrBillingReview` 保留别名） | `taskruntime/billing.go:38-118`；设计稿 `:130-134,156` |
| `billing` 纯函数 | `EstimateTaskTokens` / `EstimateProxyTokens` / `QuoteAmount` / `CreditAmount` / `RequestedQuantity` | 设计稿 `:139-144`（无 I/O，可 B1 先落） |
| **不进 billing** | `BillingFailureRequiresReview(taskID,…)` → `task/runtime`；`BillingFailureUncertain` → `generation`；`RedactUpstreamAddress` → `kernel` | `billing.go:123-139,142-153`；`redaction.go:18-47` |

> 冲突标注：在途设计稿 `billing-module-facade-analysis.md:136,191` 把 `FailureRequiresReview` 列入 `*billing.Service` 全 9 方法——那是设计建议，不是裁决。按判别式越界，本文剔除（详见 §3）。

### 2.2 `task/runtime`（业务编排域，原 taskruntime）

| 归属 | 符号 | 证据 |
| --- | --- | --- |
| `task/runtime` 主体 | `TerminalCoordinator` + 7 方法 + 终态状态机；诊断 3 函数（`SafeTaskDiagnosticMessage`/`RecordTaskDiagnostic`/`TaskSubmissionOutcome`）；`BillingFailureRequiresReview` | `terminal.go:67-87,104-345`；`diagnostic.go:15-52`；7 个 app 薄委托 `task_terminal.go:66-92` |
| 消费侧 Port | `TerminalRepository` / `BillingLifecycle` / `ReplayLifecycle` / `LifecycleLogger` / `OutputLifecycle` / `LeaseReleaser` / `AudioDurationBilling` 等 9 个 | `terminal.go:14-65`；注入点 `app/task_terminal.go:50-55` |
| 不进 | app 侧 20 个单行转发壳（`task_billing.go` 9 + `task_terminal.go` 7 + `task_diagnostic.go` 3 + `upstream_address_redaction.go` 1）直接删，让调用方直连 | `task_billing.go:26-60` 等；`canvas/tasks` 自身 0 个此类方法 |

### 2.3 `task/canvasbinding`（业务编排域内适配器，原 canvas/tasks）

最小导出集须保 wire 兼容（`commands/generate/main.go:91` 用同一组类型生成前端 TS）：7 个契约 DTO（`TaskRequest`/`Consumer`/`SubmitRequest`/`TaskHandle`/`PrevisSubmitRequest`/`PreparedTask`/`MaterializationStatus`，`contracts.go:12-54`）、`TaskSubmitter` 3 方法 Port、`Service`/`NewService`、`Submit`/`ReadSubmission`、`Materialize`/`DrainMaterializations`、`ReadMaterialization`/`RetryMaterialization`、`ResolveUncertainty`。**但其中 8 个符号已确认死代码（§5），最小集实际更小。**

### 2.4 `canvas.RW` / `CanvasMutator` 最小缝

真实门面是 `canvas/commands`（`Execute:511`、`ExecuteHost:16`、3 个 `Apply*`）+ `canvascommand` 窄接口包。`CanvasMutator` 最小只需 **1 个方法**：把 `commands.Service.ExecuteHost`（`host_mutation.go:16`）签名原样提为 `ExecuteMutator(...)`，domain 参数由回调方给，不再受 `host_mutation.go:26-29` 的 `task_submit/task_result` 白名单限制；回执/权限/Triple-CAS 逻辑保留在 commands 内核。`Apply*` 保持纯 `Document → Document` 变换、零 I/O，与 `ExecuteMutator`（带事务+回执+CAS 的写入缝）不重叠。

## 3. 计费归属悖论：逐方法 A/B/C 表与推荐解法 · 演示 P1 / P5

分类：A=入参行为全订单级，可原样进 billing；B=语义单调但需改名/改投放；C=带 taskID、查任务日志或依赖任务状态机，必须留消费侧。

| 方法 | 证据 | 类 | 目标 |
| --- | --- | --- | --- |
| `MarkBillingRunning` / `SettleBilling` / `BillingOrder` / `SettleBillingWithAudioDuration` / `RestoreRefundedBilling` / `RefundBilling` / `MarkBillingUncertain` | `billing.go:38-97` | A | `billing.Service` |
| `CheckRetryEligibility` | `billing.go:99-118` | B | 进 billing，改名 `ValidateOrderForRetry`，留 `ErrBillingReview` 别名 |
| `BillingFailureUncertain`（纯函数） | `billing.go:141-153` | B | 下沉 `generation`（`generation/terminal_error.go:9-15` 有先例） |
| `BillingFailureRequiresReview` | `billing.go:120-139` | **C** | 留 `task/runtime`，走 Port |

**推荐解法2（Port 隔离）**，弃解法1（纯函数单调化）：

```go
// task/runtime（消费侧定义，不进 billing）
type BillingReviewPolicy interface {
    BillingFailureRequiresReview(orderID string, taskID string, err error) bool
}
type TaskBillableCallReader interface {
    TaskHasSuccessfulBillableCall(taskID string) (bool, error)
}
// BillingLifecycle@terminal.go:20-25 已是消费侧聚合 Port，保持原样
```

组合根（`app/task_terminal.go:50-55`）把 `*billing.Service`（8 订单动作）+ `taskReviewAdapter`（1 判定，内部读 `BillingOrder` + `TaskBillableCallReader` + `generation.TerminalError`）合成 `BillingLifecycle` 注入。理由：① 消费侧 Port 与注入点都已存在，不必改 `terminal.go:185` 或 worker 3 处调用；② 设计稿 `:164-165` 明确 billing 禁止 import app/taskruntime，解法2 一致；③ 解法1 要改 5 处调用点，漏填 fail-closed 字段会改退款分支。

**迁移必须锁的不变量**（现有测试锚点）：空订单 no-op（`billing_test.go:58-83`）、订单失败 fail-closed（`:94-111`）、`TerminalError` 不被 timeout 字样误判（`:164-171`）、调用日志失败视为待核对（`:167,177-179`）、退款幂等与 CAS（`provider_terminal_billing_test.go:142`）、终态机 CAS 与租约（`terminal_test.go:203-237`）。**唯一缺口**：视频/音频按任务类型分派结算（`terminal.go:281-286`）无单测，迁移时新增。

## 4. canvas/tasks 逐处处置：37 处 repository 直连 · 演示 P2 / P4 / P5

严格词边界统计：`grep -nE '(^|[^[:alnum:]_])(s\.repo|tx)\.[A-Z][A-Za-z0-9_]*\(' *.go | grep -v _test.go` = 37 行。

| 类 | 数量 | 处置 |
| --- | --- | --- |
| A（已被 `Apply*` 覆盖的仓储调用） | **0** | 纯文档变换已在 `materializer.go:119/195/222` 调 Apply*，但紧邻的 repo 调用是状态壳，二者「相邻」不是「重复」 |
| B（事务/写锁原语） | **3** | 收口为 `canvas.RW.Tx`/`LockCanvasWrite`，回调**必须透传同一 `*repository.Repository` 事务句柄**：`materializer.go:279,280,347` |
| C（状态机持久化本体） | **34** | 随 `task/canvasbinding` 整体迁移，保留 repository 直连或改走 canvasbinding 一侧定义的窄 Port；**不进 canvas.RW** |

C 类 34 处分布在：`active_target.go:13`、`materialization_status.go:20,27,28,45`、`materializer.go:24,31,38,79,84,243,283,286,303,306,314,349,356,389,390,406,427,431`、`media_versions.go:112`、`previs.go:35,63,67,79`、`service.go:44,237,252,281`、`uncertainty.go:22,26`（逐方法语义与迁移动作见 `canvastasks-split-check.md` §1）。

### 4.1 `task/canvasbinding` 持有的 6 台状态机

提交/绑定冻结（`service.go:54-291`）、占用准入（`active_target.go:12-30`）、物化 job 与回执重放（`materializer.go:21-303`）、版本冻结/改绑判定（`media_versions.go:29-116`）、产物登记（`materializer.go:345-439`）、不确定性核销（`uncertainty.go:12-32`）。第 7 台「预演提交」是死代码（§5），冻结不新造。

其中纯规则下沉基础能力：`mediaversions.Begin/ScopeForNode/Finish`（`media_versions.go:81` 已调）；`emotion.go` 纯图像合成迁 assets（§5）；`contracts.go:12-59` 迁契约层但保 TS codegen。

### 4.2 刻意边界：commands 零 task import

`commands/service.go:463-464` 的 `activeCanvasConsumer` 注释明确「matches tasks.ConsumerJSON without making the command layer depend on the task layer」——这是显式设计，迁移时不得把该类型换成 task 类型。调用链：

```
task/canvasbinding.Facade（持 6 台状态机）
  ├─ TaskStore / TaskBindingReader ← Port 定义在 canvasbinding（消费方）侧，repository 适配
  ├─ CanvasMutator               ← Port 定义在 canvasbinding 侧，commands 适配
  └─ CanvasRW.Tx/LockCanvasWrite ← B 类原语，回调透传同一事务句柄
commands.Service（零 task import）
  ├─ activeCanvasConsumer 本地形状保持
  └─ ActiveBindingReader ← 极窄 Port 定义在 commands 侧，替换 service.go:491 的 tx 直连
```

`ExecuteHost` 的 `task_submit/task_result` 硬编码（`host_mutation.go:26-29`）、task 门禁（`:73-78`）、版本检查（`:102-106`）随迁移改为通用 `ExecuteMutator` + 组合根注入规则；`commands/task_references.go:11-36` 改通用引用校验。

### 4.3 迁移风险：7 组语义逐字保留

1. **幂等六元组**：`host_mutation.go:38,56-61`、`service.go:247`、绑定唯一索引 `model/models_canvas_task_binding.go:9-14`——`service.go:71`/`materializer.go:76` 的 canonical input 字段与 `"task-result:"+taskID(+":resolution:N")` 规则一字不改。
2. **回执重放**：`host_mutation.go:42-44,138-145`、`materializer.go:293-303`——回执重放不执行回调，故 job 必须在回调外关单；不合并 `materializer.go:303` 与 `:286` 两处关单。
3. **锁顺序**：进程 mutex `service.go:23`/`materializer.go:22-23`/`uncertainty.go:19-20`，DB `LockCanvasWrite` 先账户后画布行 `repository/agent_compat.go:153-161`——不跨事务拆分。
4. **resolution fence**：`repository/canvas_task_binding.go:145-146` 的 `state='pending' + resolution_version` 双条件——旧 attempt 不得关新 attempt，唯一保障。
5. **产物先行落库**：`materializer.go:19-20` 崩溃只重放命令不重放 provider，`len(out)>0` 幂等短路 `:353`——不重复付费生成的根基。
6. **迟到结果与世代**：`host_mutation.go:73-78` task_result 故意跳过引用门禁——迁移只换包与 Port，不补门禁。
7. **TS 契约**：`commands/generate/main.go:91` 从 canvas/tasks 生成前端 TS——迁包时同步改生成源并保留旧导出路径，防前端合同漂移。

**禁止事项**：不把 binding/job/output 表塞进 `canvas.RW`；不为删 `s.repo.*` 让 commands import task；不在物化回调引入嵌套写事务；不改任何 canonical 字段。

## 5. 死代码核实：冻结 / 迁移 / 保留三分 · 演示 P1 / P2

codegraph 单源对 `CompositeEmotion`、`PreparePrevisRender` 均漏报真实调用（分别漏 `app/canvas_emotion_output.go:61`、`tasks/previs.go:30`）——**所有死代码结论必须 grep + codegraph 双源**。

| 类别 | 对象 | 证据 |
| --- | --- | --- |
| **已确认死代码（可删）** | `SubmitPrevis`（仅 `previs_test.go:26,30` 调用）、`PrevisSubmitRequest`（仅 codegen）、`commands.PreparePrevisRender`（只被死链调）、`ReadSubmission`、`ReadMaterialization`、`RetryMaterialization`、`ResolveUncertainty`、`CloseCanvasSubmissionUncertainty` | `previs.go:13`；`service.go:39`；`materialization_status.go:19,36`；`uncertainty.go:12`；`repository/canvas_task_binding.go:33`。共 8 符号。删除时同步清 `architecture/baseline.json:259,329`、`contracts.go:41-46`、`generate/main.go:91` codegen 注册、`previs_test.go`。 |
| **错置需迁移（逻辑必留）** | `emotion.go` 整文件（`CompositeEmotion:35-117` + `bilinear:118-135` + `EmotionRegion/Context:10-20`） | 纯 `image.Image` 变换、只 import 标准库；**真在跑**：`canvas_emotion_output.go:61` → `canvas_task_submitter.go:182` → `materializer.go:45-46`。assets 现无合成 API（导出面见 `assets/access.go` 等），迁 assets 是**新增**基础能力 |
| **死薄壳（可删，逻辑不删）** | app 侧 20 个单行转发 | `app/task_billing.go:26-60`（9）、`task_terminal.go:66-92`（7）、`task_diagnostic.go:24-30,102-104`（3）、`upstream_address_redaction.go:11-13`（1）。**不在 canvas/tasks 内** |
| **真在跑必须保留（6 条链）** | 情绪合成链；`media_versions.go` 写回；previs **存量**写回分支；`TaskTypePrevisRender` 退役迁移；`commands.PrevisScene/ApplyPrevisResult`；不确定性状态（非 `ResolveUncertainty`） | `materializer.go:45-46,96-130,366-367`；`migrations_previs_render.go:20-24`；`migrations.go:278` |

**previs 边界**：服务端预演提交确已下线三重证据——`app/canvas_task_submitter.go:28-31` 显式拒绝 `mode=="previs"`、handler 无路由、前端 `web/src` 走视口录制不发任务提交（`web/src/types/previs.ts:61`）。但**不能删整个 previs 能力**：`migrations_previs_render.go:20-24` 把存量 queued/running 改成 failed，`materializer.go:96-130` 仍需收口这些任务。删 `previs.go` ≠ 删 previs 全部能力。

**uncertainty 边界**：`ResolveUncertainty` 方法与 `CloseCanvasSubmissionUncertainty` 生产零调用可删，但 `TaskStatusSubmissionUncertain` **状态语义仍活**（`model/agent_task_status.go:6,16`；占用判定 `repository/canvas_task_binding.go:13,23`；`materializer.go:324,333,336` 当 terminal）——删解析器不删状态。

## 6. 构建 DAG 与批次映射 · 演示 P7（先统一入口→并入→删层）

```
层0   kernel.RedactUpstreamAddress / generation.BillingFailureUncertain+TerminalError（纯函数，可立即建）
  ↓
层1   internal/billing 骨架（Port + 8 订单方法 + 纯估价函数）        ← 独立，零 task/canvas 依赖
  ├─→ 层2a  task/runtime（TerminalCoordinator + 9 Port）             （源码不 import billing，Port 注入可并行）
  │       └─→ 层2b  internal/task Facade（Submit/Query/List/Receipt）
  └─→ 层1b  canvas.RW 最小 ExecuteMutator 缝（改 ExecuteHost 硬编码）
          └─→ 层3   task/canvasbinding（等 CanvasMutator 缝 + task 契约）
```

| 容器/缝 | 批次 | 前置 | cutover 锚点 |
| --- | --- | --- | --- |
| `kernel.RedactUpstreamAddress` / `generation.BillingFailureUncertain` | B1 | 无 | cutover B1 generation 能力规则 |
| `internal/billing` 骨架（Port + 纯函数） | B1 先建骨架、不动调用点 | 层0 | 设计稿 `billing-module-facade-analysis.md:190` |
| `task/runtime` + 20 薄壳删除 | B2 | billing 端口接线（Port 可并行开发） | cutover B2 `task/runtime` |
| `internal/task` Facade | B2 | Query 聚合读模型清理（否则第二真相源，`task-module-independence-assessment.md:93,141`） | cutover B2 |
| `CanvasMutator` 最小 `ExecuteMutator` 缝 | B2 | 无（改 commands 硬编码） | 在途 task 文档 `:102,128` |
| `internal/billing.Service` 完整切换 + 8 方法 | B4a | billing 骨架 | cutover B4a |
| 完整 `canvas.RW`（Read/Mutate/Subscribe 三面） | B3 | — | cutover B3 |
| `task/canvasbinding` 主体 | B2 起迁移、B3 随 canvas.RW 收口 | CanvasMutator 缝 + task 契约 | 在途 task 文档 `:24,128` |

> **与 cutover 文档的表观张力已消解**：cutover §3 把 billing 整包标 B4、task/runtime 标 B2——本文的「billing 骨架 B1」是**先建空壳 + 纯函数**（不动调用点），「billing.Service 完整切换」仍是 B4a；task/runtime 在 B2 通过消费侧 Port 接线，源码不 import billing，因此可与 billing 骨架并行。两处口径是同一节奏的不同粒度，不是冲突。

## 7. service 别名改指向与窄测试映射 · 演示 P6

**service 别名**（22 文件 / 827 行 / 0 func / 679 别名 / 686 处 `app.`）：纯 DTO（`TaskSummary`/`BillingOrderPage`/`Canvas*` 等）可 1:1 改指新包，按 B2/B3/B4a 分批；`Service = app.Service`、`New = app.New` 必须等 B5 app 生产清零；`ModelRequestIntentFromTaskInput`（`aliases_funcs.go:39`）名字带 task 但语义是模型路由，归 generation（B1）。

**窄测试映射**（`scripts/verification-policy.mjs`）：

| 新容器 directory | group | pattern（据实测测试名） |
| --- | --- | --- |
| `backend/internal/billing` | `billing` | `^(TestTaskBillingCoordinator\|TestBilling\|TestEstimate\|TestCredit\|TestQuote\|TestReserve)` |
| `backend/internal/task/runtime` | `task-runtime` | `^(TestTaskTerminalCoordinator\|TestTaskTerminal\|TestRedactUpstreamAddress)` |
| `backend/internal/task/canvasbinding` | `canvas-agent`（沿用） | 现有 `canvas/tasks` pattern 扩为含 `TestMaterialization\|TestReference\|TestMediaVersion\|TestStoryboardResplit` |
| `backend/internal/task`（Facade） | `task` | `^(TestTask\|TestSubmit\|TestRetry\|TestAdmission)` |

`backendShared`：B2 后删 `backend/internal/app/task_` 前缀、B5 后移出 `backend/internal/app/service.go`；保留 `go.mod`/`go.sum`/`database`/`model`/`identity/worker`（安全边界例外）。**全量 `full` 继续做发布门禁，只让日常 `affected` 收窄**——拆空降低日常测试成本，不降低质量门禁总量。

## 8. 与 4AI 上游的关系 · 演示 P7

四份报告一致：`origin/main = 54d3f9f6` 上 `taskruntime`（7 文件）与 `canvas/tasks`（30 文件）逐字同型（忽略 CRLF），上游**无** `internal/task`/`internal/billing`/`task/runtime`/`task/canvasbinding` 目录，`canvas.RW`/`CanvasMutator`/`ExecuteMutator` 在 Go 代码 0 命中（仅同名 docs 草案）。上游已下线服务端预演入口但留死代码与存量写回，未迁 emotion。

**判定：全部拆解是相对上游的主动收敛，不是跟随上游。** 合流差异成本集中在：包路径与 `package_roles.go` 登记、2 处组合根接线（`app/task_billing.go:11-23`、`app/task_terminal.go:50-55`）、commands 通用缝改动。唯一可借鉴的 HOW 是上游退役 subagent 的 `6725a8102`：**先统一入口 → 逐项并入既有能力 → 最后删包**，以及双方 docs 已定稿的「ExecuteHost 通用化、task 规则移出」方向——**不取不存在的实现**。合流时要么向上游提交同型改动，要么保留类型别名过渡层（`task-module-independence-assessment.md:76`）。

## 9. 施工检查清单（每批收口）

- [ ] 判别式复算：新「层」D/S/M 三值记录在案，D=1 不得设顶层包。
- [ ] 目标容器最小形态先建、编译通过，再迁调用点。
- [ ] Port 定义在消费侧，实现由组合根注入；基础能力零 task/canvas 语义。
- [ ] 37 处直连逐处对照 §4 表：B 类收口门面、C 类随包平移且原样照搬，不改语义。
- [ ] 7 组不变量回归全绿，canonical 字段一字未改；补 `terminal.go:281-286` 视频/音频分派测试。
- [ ] 死代码删除同步清 baseline/codegen/测试；emotion 迁移后 `canvas_emotion_output.go:61` 消费者不回归。
- [ ] `policy.packages` 登记新 directory→group pattern；`backendShared` 按批缩减。
- [ ] 产品减法零变化：两态权限、无 subagent 层级、模型面无 snapshotHash 令牌、storyboard row table 退役、shortplay、品牌布局。
- [ ] 4AI 同型核验记录（归一化 hash），合流差异可审查可回放。
