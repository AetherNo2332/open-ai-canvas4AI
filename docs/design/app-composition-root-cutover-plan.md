# app 组合根拆空规划方案（2026-12-05）

> 状态：**规划方案，未实施**。本文只新增文档；未改生产代码、未改配置/测试，未在主工作区 `git add/commit/push`。本文是 4AI 上游 PR #185 的**主体文档**，同 PR 另含追加的两份：`special-case-layer-cutover-implementation.md`（拆包哲学 + 特例层施工）与 `architecture-overview-facade-narrow-testing-roadmap.md`（架构全貌 + 窄测试路线）。
> 证据基线：主工作区 `replay-4ai-base` / HEAD `6a461bdfd`；4AI `origin/main = 54d3f9f6`；codegraph `4,788 files / 81,897 nodes / 291,783 edges`，`[OK] Index is up to date`。
> 输入边界：只读引用 `docs/design/` 下的在途文档，**不修改它们**，尤其不碰并发的 `local-first-agent-product-plan.md`。用户裁决见 `composition-root-and-capability-placement.md` §0/§1；本文是该裁决的施工细化，不重开裁决。
> 修订一（同 PR 追加 commit，不撤回重发）：分层从「业务域包 / 模块门面域包」二元改为**三层**——业务编排 / 特例中间层（消费者侧）/ 基础能力（单调）；generation、billing 归位基础能力；编排留业务模块、不新设 usecase 层；补 capability 门面化对 canvas 前端的跨端契约影响。
> 修订二（同 PR 追加 commit）：按后续 11 份侦察/洞察报告把**特例中间层从「正式一层」更正为「拆解归位、不设顶层包」**（判别式 D/S/M；见 `special-case-layer-cutover-implementation.md`）；统一 service 双口径；去重表补施工文档；补 P5 门面形态原则（跨包必过门面 / 越窄越好 / 业务语义互不透明）、B2/B4a 细化引用与上游同型结论。本文与同 PR 施工文档冲突时，**以施工文档为准**。
> 修订三（本次，同 PR 第 5 个 commit）：两份文档统一 service 数字口径——施工文档旧稿「21 文件」订正为实测 **22 文件 / 827 行 / 0 func / 679 别名 / 686 处 `app.` 引用**，本文随之移除「以本口径为准」的旧对照注记。仅数字订正，裁决、边界与分批路线不变。

## 0. 结论先行

| 结论 | 落地口径 |
| --- | --- |
| app 必须拆空，不是保留为底座 | 真组合根已是 `backend/cmd/server/main.go:78` 的 `service.New(repo, dataDir)`，全文件无 `internal/app` import；app 是 628 生产文件 / 154,533 行、508 测试文件 / 103,234 行的业务实现大杂烩，不是可复用底座。 |
| handler 零改动 | `internal/service` 是 22 文件 / 827 行、0 个 `func` 声明、**679 条 `= app.X` 别名 / 686 处 `app.` 引用**（两个口径都对：前者数别名定义、后者数引用总量）；203 个 handler 中 187 个 import service、仅 2 个测试文件 import app。迁移只把别名目标从 `app.X` 换成 `<业务域包>.X` / `<基础能力域包>.X`。 |
| 依赖方向不反转 | 业务模块消费模块门面，模块门面消费底座；域包间调用本就合法。反转成「域包 import app」会改 `architecture/check.go:140-152` 的 `layerViolation`，拆掉打洞守卫第一道防线，与用户诉求相反。 |
| 三层分类（修订二更正） | ①业务编排（drama / ecommerce / shortplay / cloudagent）持状态机与 runtime 循环；②特例——**不再是正式一层**：`taskruntime` / `canvas/tasks` 经判别式 D/S/M 判定 D=1，**拆解归位**（终态机→`task/runtime`、订单级计费→billing、`canvas/tasks` 整包→`task/canvasbinding` 私有子包、纯规则下沉），不设顶层包；③基础能力（generation / billing / task.Facade / canvas.RW / provider / media）只出单调能力、不记「谁在用」。generation、billing 属③。**判别式与逐处表见同 PR 施工文档，本文只给批次落点**。 |
| 门面形态原则（P5，修订二补） | 跨包**必过门面**（与 `capabilityRules` 冻结打洞同一件事两面）、门面**越窄越好**（`CanvasMutator` 单方法 `ExecuteMutator`）、**业务语义互不透明**（签名不出现对方领域概念；billing 不看 taskID、改收 `FailureFacts` 即此例）。判别口诀：把消费者换成另一个业务模块，签名仍成立才算隔离干净。边界：只约束跨业务语义模块之间；同域私有子包持久化直连（施工文档 §4 C 类 34 处）不算打洞。 |
| capability 门面化是跨端契约变更 | 后端 `ModelCapabilityConfig` 契约散在 `app/admin.go:151`、`channel_models.go:35`、`agent_canvas_runtime.go:73`、`capability_view.go:33`，前端 `web/src/components/canvas/` 下至少 14 个组件消费 capability 字段。B1 合并双真相须同步前端契约 round-trip，否则画布面板拿到不同形状的配置。 |
| 分批推进，不追求一次性全拆 | 沿用 B1–B5：B1 generation 能力 + ark；B2 task；B3 canvas；B4 billing / media / drama / ecommerce / workflow；B5 cloud_agent orchestration（最大头，最后拆）。每批都按「门面进生产 → service 改指向 → capabilityRules 冻结 → 登记 mapping → 窄测」收口。 |
| 守卫与窄测试是同一件事的两面 | 拆空提供可分的包；`capabilityRules` 冻结绕过门面的新增调用，baseline 只减不增；`verification-policy.mjs` 用新域包的 `directory → group + pattern` 让「改哪个模块跑哪个域包」成立。 |

**一句话**：cmd 保持组合根，service 保持 handler 入口不变但别名改指向，app 内业务编排按在途文档既定边界迁到业务域包；全程不改 `layerViolation`，不新增第二执行路径，不碰产品减法。

---

## 1. 目标分层与依赖方向

```
cmd/server（真组合根：service.New 一次性装配各域包）
   ↓  构造 / 注入
service（纯别名门面：handler 入口不变，目标由 app.X 改为域包.X）
   ↓  handler 经 alias 消费；业务包不得 import service
业务编排域包（消费侧）：drama / ecommerce / shortplay / cloudagent
   ↓  编排留在业务模块，不新设 usecase 层
业务域私有子包（拆解归位，非独立层）：task/runtime（终态机）/ task/canvasbinding（原 canvas/tasks 整包）/ cloudagent 内部 runtime
   ↓  原 taskruntime 的订单级计费并入 billing；纯规则下沉 kernel/generation
基础能力域包（单调）：generation / billing / task.Facade / canvas.RW / provider / media(assets)
   ↓  跨包必过窄门面；Port 定义在消费侧、由组合根注入
底座域包：repository / model / database / protocol / kernel / outbound / platform / storage
```

| 层 | 职责 | 现状锚点 | 拆空后的变化 |
| --- | --- | --- | --- |
| cmd | 组合根 | `backend/cmd/server/main.go:78` | 不变；`service.New` 内部改为组装域包实例并注入端口，app 退出装配链。 |
| service | handler 稳定导入面 | `backend/internal/service/*.go`，22 文件 / 0 func / 679 别名 | 文件与导出名不变；别名目标从 `app.X` 换成域包符号。22 个 service 文件当前 import app，逐批清零。 |
| 业务编排域包 | 业务编排、规则、状态机、runtime 循环 | app 内 drama/ecommerce/shortplay/cloud_agent 簇 | 迁入 `internal/<domain>`；编排**留在本业务模块**，不新设 usecase 层；只经门面读 task/canvas/generation/billing/media。 |
| 业务域私有子包（原特例层，修订二更正） | 拆解归位后的状态机载体，**不是顶层独立层**；靠 Port 注入 | `task/runtime`（终态机）、`task/canvasbinding`（37 处直连原样平移 11 生产+19 测试）、`dramaruntime`、cloudagent 内部 runtime | 判别式 D/S/M：两层 D=1 不配叫层。`BillingFailureRequiresReview(taskID)` 留 task/runtime 走 Port，不进 billing；纯规则下沉 kernel/generation；逐处表见施工文档 §3/§4。 |
| 基础能力域包（单调） | 单一入口 + 单一真相 + 契约测试；**无业务编排、不记消费者** | `internal/generation`、`internal/billing`（8 个订单级方法）、`internal/task`(Facade)、`internal/canvas`(Read/Mutate)、`provider`、`assets` | 门面进生产，禁止 app/业务包绕过；generation、billing 归此层，只出单调能力；**跨包必过窄门面、签名不带对方领域概念**（billing 永不见 taskID）；新顶层包先登记 `package_roles.go`。 |
| 底座 | 持久化与通用能力 | repository / model / database / kernel / outbound / platform / storage | 不动；仍由组合根适配成域包窄 Port，禁止业务包复制实现。 |

**为何不反转 layerViolation**：`package_roles.go:4` 明确域包之间调用合法；`check.go:140-152` 禁止 domain 回 import app/service/handler，正是打洞守卫的第一层。若把 app 留作「基础能力层」，每个域包都要 import app，必须放开这条规则；放开后「业务包不许洞穿组合根」无执行面。拆空 app 则零守卫改动，业务包消费模块门面即可满足用户意图。

**边界澄清**：service 是 handler 的兼容别名层，不是业务包可消费的组合根；业务包只消费模块门面。迁移期若 app 暂留零逻辑门面文件，必须逐路径登记 `architecture/responsibilities.go:12` 的 `facadeFiles`（当前仅 1 条 `cloud_agent_memory_document_api.go`），且只能含类型别名 / 常量 / 直接再导出变量 / 单 return 透传；禁止把 app 变成永久桥接层。

**三层判别标准（修订二更正；判别式与逐项表见同 PR 施工文档 §哲学总纲 P0–P5 / §1–§4）**：
- **编排留在业务模块**：cloud_agent 的 run 循环、drama 租约循环、ecommerce 决策链都留在各自业务域包内，不新建统一的 usecase / application 层去「接住编排」——那只会换壳重建一个组合根。
- **基础能力只做单调能力**：generation 只出「生成调用 + 能力规则」、billing 只出「计费单调动作」。它们不持有「哪个业务在何时调用我」的状态；一旦出现这种状态，说明那是特例，应回拆到消费侧。
- **特例拆解归位、不设顶层中间层**：判别式 `保留为层 ⟺ D≥2 ∧ S ∧ !M`；`taskruntime` 与 `canvas/tasks` 有效业务均 D=1，不配叫层——终态机归 `task/runtime`、订单级计费归 billing、`canvas/tasks` 整包归 `task/canvasbinding` 私有子包、纯规则下沉 kernel/generation、薄壳删、死代码冻。新增特例先过这条判别式，不默认新建中间层。

---

## 2. 现状证据（可复算，codegraph + 源码/grep 双源）

### 2.1 规模与打洞点

| 信号 | 实测 | 口径 / 复核 |
| --- | ---: | --- |
| app 生产文件 / 行数 | 628 / 154,533 | `git ls-files 'backend/internal/app/*.go'` 排除 `_test.go`，`xargs -0 cat \| wc -l`。 |
| app 测试文件 / 行数 | 508 / 103,234 | 同上，仅 `*_test.go`。 |
| service 规模 | 22 文件 / 827 行 / 0 func | `git ls-files 'backend/internal/service/*.go'` = 22；`git grep '^func'` 零命中；`responsibilities.go:21-24` 把 service 全包当 facade 守卫。同 PR 施工文档口径已同步为 22。 |
| service 再导出别名 | **679 条别名 / 686 处 `app.` 引用**（54 条 `type X = app.Y` + 625 条 `X = app.Y`；引用总量含非别名处） | 别名口径 `git grep -E '(^type .* = app\.|^\s*[A-Za-z0-9_]+\s*=\s*app\.)'`；引用口径 `git grep -ho 'app\.' ... \| wc -l`。两口径都对，统计对象不同。 |
| handler 入口 | 203 文件；187 import service；2 import app（测试） | `git grep -l`。 |
| app 直连底座 | 192 个生产文件 import repository/database | `git grep -l -E 'yingce/backend/internal/(repository\|database)'`，排除测试。 |
| task 查询旁路 | `s.repo.TaskForUser(` **51 处 / 31 文件** | grep 与守卫文档 §4 一致。 |
| canvas 读旁路 | `s.repo.CanvasProjectForUser(` **30 处 / 22 文件** | 同上。 |
| generation 门面 | `generation.NewEngine` 生产调用 **0** | 仅测试 `engine_test.go:10`；先接线再开规则。 |
| facadeFiles 登记 | 仅 1 个文件 | `backend/internal/architecture/responsibilities.go:12-14`。 |
| 画布命令校验重复 | 3 组 app ↔ `canvas/commands/upstream_pure.go` 逐字函数体 | 守卫文档 §4；归 B3，消费 commands 门面。 |

### 2.2 codegraph 聚合（方法见 `architecture-overview-facade-narrow-testing-roadmap.md` §1）

口径：`F:/npm/codegraph status` 确认新鲜；`node:sqlite` 只读打开 `.codegraph/codegraph.db`，复用 `F:/tmp/cg-aggregate.mjs`：`nodes(language='go', file_path like 'backend/internal/%')`，`isProd = !_test.go && kind not in ('file','import')`；`edges(kind='calls')` 两端均为生产符号；unit = `app/<文件名前缀主题>`（按脚本正则首次匹配）或其他顶层包名；自调用不计，`out` = 本 unit 到所有其他 unit 的边数，`in` = 其他 unit 到本 unit 的边数。数字表示相对密度，非精确业务耦合；所有结论已用 grep / 源码稀疏复核。

**app 内部主题簇（符号数 / 对外调用 / 被外调用，按 out 排序）**：

| 主题簇 | 符号数 | out | in | 迁移归属 |
| --- | ---: | ---: | ---: | --- |
| cloud_agent | 2,834 | 3,225 | 223 | B5，最大头，最后拆 |
| other（枢纽） | 1,491 | 890 | 4,366 | 按被调目标拆散到 B1–B4；前缀无法归类，不建「other 域包」 |
| drama | 484 | 626 | 64 | B4，`internal/drama` + `dramaruntime` |
| ecommerce | 400 | 508 | 39 | B4，`internal/ecommerce` 编排 + 现有 ecommerce* 门面 |
| provider | 513 | 492 | 272 | B4/B5，经 `provider` / `providercatalog` 门面 |
| task | 258 | 473 | 429 | B2，`internal/task` |
| project | 203 | 472 | 71 | B3/B4，随 canvas / workbench 归属 |
| model | 217 | 352 | 250 | 打散到能力 / 选模 / 业务域 |
| agent | 258 | 319 | 151 | B5，随 cloud_agent 编排 |
| shortplay | 171 | 298 | 18 | B4，产品减法保留，只迁实现 |
| channel | 105 | 287 | 51 | B4/B5，随 provider 门面 |
| billing | 16 | 25 | 4 | B4，`internal/billing`（策略实际在 taskruntime，见计费分析） |
| ark | 见 B1 | 见 B1 | 见 B1 | 文件名前缀 `ark` 未进本表前 12；整簇 7 文件 / 2,929 行，边界最干净 |

**app → 域包调用排名**：repository 2,147 / canvas 319 / production 104 / protocol 72 / canvascommand 67 / platform 48 / workbench 11 / 其余 ≤10（poselibrary 10、agentmemory 8、observability 8 等）。结论：底座与 canvas 是绝对热点，`task.query` / `canvas.read` 两个 baseline 有真实压力。

**app 测试文件按主题分布（508 个，按文件名前缀首次匹配）**：

| 主题 | 文件数 | 主题 | 文件数 |
| --- | ---: | --- | ---: |
| cloud_agent | 220 | drama | 18 |
| other | 76 | channel / shortplay | 12 / 12 |
| ecommerce | 34 | project | 11 |
| provider | 25 | creation | 9 |
| agent | 23 | admin / resource | 8 / 8 |
| task | 22 | 其余 | ≤7 |

`cloud_agent` 单簇占 43% 测试文件，是当前 `!owner → global` 触发全量的主因；B5 完成前窄测试收益有限。

---

## 3. 分批拆空路线（B1–B5）

### 3.1 总览（依赖顺序，先门面后编排）

| 批 | 迁出对象 | 前置门面（在途文档） | service 别名改指向 | 需登记 package_roles / facadeFiles | 验收标准 |
| --- | --- | --- | --- | --- | --- |
| B1 | generation 能力规则（双真相合并）+ ark 整簇 | `generation-capability-consolidation-analysis.md`（`capability_*.go` + `ValidateTaskCapability`）；`module-extraction-opportunities-codegraph-survey.md` §3C | `aliases_funcs.go` 能力函数 / `aliases_types.go` 类型：`app.X → generation.X`；Ark* 8 条：`app.X → ark.X` | `ark: domain`；app 若留零逻辑别名再登记 facadeFiles | 生产零 `ModelCapabilityConfig` 副本；`NewEngine` 已接线；9 条能力 baseline 同提交删除或一对一迁移；ark 安全/回调测试全绿 |
| B2 | task 业务编排 + `canvas/tasks` 整包归位 | `task-module-independence-assessment.md`（Facade Submit/Query/List/Receipt）；`canvas-unified-crud-facade-plan.md`（task 查询不进 canvas 门面）；**同 PR 施工文档 §3/§4**（终态机→`task/runtime`、`canvas/tasks` 11 生产+19 测试整包→`task/canvasbinding`、37 处直连原样平移） | `Task*` 12 条及 funcs：`app.X → task.X` | `task: domain`；`task/canvasbinding`、`task/runtime` 为 task 子包，不新增顶层 | `TaskForUser` 51/31 冻结后单调下降；`backendShared` 移除 `app/task_`；task 测试窄跑；B 类 3 处事务/锁原语收口 `canvas.RW` |
| B3 | canvas 读 / 写业务、三面 adapter | `canvas-unified-crud-facade-plan.md`（A1/B1/C1/D1，`Read/Mutate/Subscribe`）；`canvas-json-source-three-surface-facade-plan.md` + `canvas-sync-three-surface-facade-view.md`（S1 字段行真相源、`Receipt.Changes`） | `Canvas*` 30 条：`app.X → canvas.X` / adapter 门面 | 无新顶层包（canvas 子包）；剩余 app/canvas_* 零逻辑门面登记 facadeFiles | `CanvasProjectForUser` 30/22 冻结后下降；写出口零容忍；3 组重复校验消失；`agentFields ⊆ programFields` |
| B4 | billing / media / drama / ecommerce / workflow | `billing-module-facade-analysis.md`；**同 PR 施工文档 §3**（billing 只收 8 个订单级单调方法；`BillingFailureRequiresReview(taskID)` 留 `task/runtime` 走 `BillingLifecycle` Port，解法2）；`browser-first-media-delivery-design.md` §2.5–2.6；`module-extraction...` §3B/E；`independent-process-opportunities-assessment.md`（仅包边界，不拆进程） | `Billing*` 7、`Resource*` 13、`Drama*` 25、`Ecommerce*` 15、`Provider*` 11 等逐批改指向 | `billing`、`drama`、`dramaruntime`、`ecommerce`: domain；media 落 `assets` 子包，不新增顶层；workflow 并入 `tools` | 各域包可独立窄跑；计费 fail-closed / 脱敏测试全绿；补视频/音频分派结算单测（施工文档 §3 测试缺口）；`assets.Decide` 进组合根后开 media 规则；插件 ID/权限串零漂移 |
| B5 | cloud_agent orchestration（2,834 符号 / 220 测试文件） | 前述门面全部进生产；`capability-facade-guard-and-module-discovery.md` P0–P3 已生效 | `Agent*` 26 条及 tool catalog / memory 等别名改指向 | `cloudagent`（或 `agentorchestration`）: domain；app 剩余 facadeFiles 逐文件登记 | app 生产实现清零（或仅剩 facadeFiles 零逻辑别名）；`app/service.go` 从 `backendShared` 移除；产品减法零变化 |

### 3.2 业务编排如何抽成业务域包（统一手法）

| 步骤 | 做法 | 反例 / 硬约束 |
| --- | --- | --- |
| 1 · 切规则与契约 | 纯函数、状态机、DTO、错误消息先迁入 `internal/<domain>`；保持 wire 兼容与 JSON round-trip。 | 不复制 app 私有 helper；`generation` 不 import app/service（`generation/doc.go:4`）。 |
| 2 · 切 runtime 循环 | drama 租约循环 → `dramaruntime`；task 调度 → `task/runtime`；cloud_agent run 循环 → `cloudagent` 内部 runtime；通过 `Store/Lease/Publisher` 窄端口访问底座。 | runtime 是业务编排的子域，不是第二套 CRUD；不得回迁 subagent 层级。 |
| 3 · 端口注入 | 底座（repository / identity / config / outbound）与基础能力（provider / generation / billing / media）由 `service.New`（cmd 组合根）适配注入；特例组合由消费侧中间层的窄 Port 承载。 | 禁止把 `*repository.Repository` 直接注入域包；计费 Port 定义在消费侧 `taskruntime/terminal.go:19-20`（`BillingLifecycle`），实现由组合根注入，不把编排塞进 `billing`。 |
| 4 · 消费门面 | 业务包与特例中间层只用 `task.Facade`、`canvas.Read/Mutate/Subscribe`、`generation.*`、`billing.Service`、`assets.Decide/ResolveAccess`；不直接消费 cmd，不 import service/app。 | 画布写入必须经统一 CRUD 内核，不自建 `UpsertCanvasProject` 旁路；task 查询不塞进 canvas 门面；不新设 usecase 层转发编排。 |
| 5 · 测试随包搬迁 | 测试文件随实现迁移并按新 group 改测试名前缀，旧 app 测试不再覆盖已迁走逻辑。 | 先补契约测试再窄跑；不允许「别名掩盖字段丢失」。 |

### 3.3 分批细则

**B1 · generation 能力 + ark（先打通守卫前提）**
- 迁出：`app/model_capability*.go` 2,190 行纯规则 → `internal/generation/capability_*.go`，以 app 超集为真相；`generation.NewEngine` 与能力门面进生产组合根；`app/ark*.go` 7 文件 / 2,929 行 → `internal/ark`，自带 worker 留域内，`Store` 端口替代直连 repository。
- service：`Decode/Normalize/Validate/Default*` 与 `ModelCapabilityConfig` 系列别名改指 `generation.*`；Ark* 8 条改指 `ark.*`。app 如保留短名文件，逐路径登记 facadeFiles；不保留 wrapper 实现。
- 守卫：先开 `canvas.write` 零容忍（P0）；`generation.call` 在 `NewEngine` 接线后开规则，冻结 app 内直连 `/chat/completions`；`baseline.json:111-119` 9 条能力债务同提交删除或一对一迁移，只减不增。
- 验收：`go test ./internal/generation ./internal/app ./internal/architecture`（能力相关 run），契约测试覆盖所有字段 round-trip；ark 回调一次性 state / 费用冻结语义测试全绿。

**B2 · task 独立模块**
- 迁出：`app/task_*` 通用准入、调度、终态、重试、日志；`taskruntime` 终态状态机 → `task/runtime`、`canvas/tasks` **整包平移**（11 生产 + 19 测试）→ `task/canvasbinding` 私有子包，37 处 repository 直连先原样照搬再按施工文档 §4 处理（B 类 3 处事务/锁原语收口 `canvas.RW`、C 类 34 处随状态机保留）；继续不 import app。app 只留 host/port 实现与组合。**判别式与逐处表见同 PR 施工文档，本文不重列**。
- 门面：`task.Facade`（Submit/Query/List/Receipt），`Query/List` 统一替代 `service.go:308-369`、`cloud_agent_task_facts.go:64-141`、`cloud_agent_read_tool.go:272-290`；`TaskScope` 分离 ProjectID 与 CanvasID，保留 `idx_canvas_task_operation` 幂等语义。
- service：`Task*` 别名改指 `task.*`；handler URL 与响应结构不变。
- 守卫：登记 `task.query` / `task.write`，`s.repo.TaskForUser(` 51/31 冻结后随迁移下调；新增旁路即失败。`Facade.Query` 填进 `capabilityRules.FacadeSymbols` 后才允许下调 baseline。
- 验收：`go test ./internal/task/... ./internal/commands/... ./internal/handler/... ./internal/app/...`（相关 run）；`backendShared` 移除 `backend/internal/app/task_`，改 task 文件不再 `global()`。

**B3 · canvas 统一 CRUD 门面**
- 迁出：`project-canvas` 簇（466 符号 / 339 次 repository 调用）、app 内三面写链；browser / agent / program 各自薄 adapter 把请求翻译成 `Command`，统一 `commands.Service.Execute`（幂等 + 三重 CAS + `Receipt.Changes`）。真相源按 S1 字段行表，写路径 / B1 读账本 / 变更集直读字段行，GET / 历史 / 分享 / 备份读 assemble 投影；patch 生成与合并层退役。
- 门面：`internal/canvas` 的 `Read/Mutate/Subscribe`；agent 读账本 fail-closed 是 agent adapter 前置门（经 `FreshnessPort`），不进内核、不与其他面共享；`capability.Field` 是唯一字段语义声明。
- service：`Canvas*` 30 条改指 `canvas.*` / adapter 门面；app 内仅留可登记的零逻辑别名。
- 守卫：`canvas.read` 30/22 冻结后单调下降；`canvas.write` 零容忍；3 组 app ↔ commands 重复校验改为消费门面；`agentFields ⊆ programFields` 契约测试。
- 验收：三面写均经内核且投递 `Receipt.Changes`；无 `needsRefresh → 全量 GET` 兜底；`go test ./internal/canvas/... ./internal/app ./internal/handler`（相关 run）。

**B4 · 其余域包收口（子批独立验证）**

| 子批 | 迁出与门面 | service / 登记 | 验收 |
| --- | --- | --- | --- |
| B4a billing | 15 生产文件 / 3,983 行；单一 `*billing.Service`，内部组合 credit/order/payment/settlement，**只收 8 个订单级单调方法**（10 函数口径 A=7/B=2/C=1）；`BillingFailureRequiresReview(taskID,…)` **不进 billing**，留 `task/runtime` 走消费侧 `BillingLifecycle`/`BillingReviewPolicy` 窄 Port（施工文档 §3 解法2），由组合根注入；压平 `finance_estimates.go:115-133` 的 5 个单行转发 | `Billing*` 7 条改指 `billing.*`；登记 `billing: domain`；计费 18 条 baseline 同提交下调 | 空订单 no-op、订单读取失败 fail-closed、脱敏截断、audio-duration 结算测试全绿；**补视频/音频按任务类型分派结算单测**（施工文档 §3 指出的唯一缺口）；无重复扣费 |
| B4b media | `assets/ingest.go` 的 `Decide/DirectPlan/StorePlan` 进组合根；四类出口（浏览器 IDB / 用户 OSS / 项目 OSS / 项目 CDN + 本地磁盘）由窄 `StoreCapability/DeliveryCapability` 注入；不新增顶层 `media` 包 | `Resource*` 13 条按实际属主改指 `assets.*` / 适配门面；`assets`/`storage` 已在 `package_roles.go`；facadeFiles 按需 | `media.ingest`/`media.deliver` 规则在 `assets.Decide` 接线后开；上游域名只暴露一次；默认态服务端零字节 / 零配额 |
| B4c drama | 规则与阶段状态机 → `internal/drama`；租约循环与派发 → `internal/dramaruntime`，注入 repository 窄端口；task 提交走 B2 门面 | `Drama*` 25 条改指 `drama.*`；登记 `drama`/`dramaruntime` | 租约、幂等、迟到结果回归全绿；共享 task 提交路径不双份 |
| B4d ecommerce | app 侧 400 符号 / 508 外呼编排 → `internal/ecommerce`；现有 `ecommerceagent/catalog/knowledge/skills` 保持门面；直连 `/chat/completions` 改走 generation/provider 端口；画布草案走 canvas 门面，事实读取走 task Facade，不自建执行链 | `Ecommerce*` 15 条改指 `ecommerce.*`；登记 `ecommerce: domain`；保留「单 task 单 order」 | 相关 agent 测试全绿；不提前拆进程（E0–E4 属 `independent-process...` 范围） |
| B4e workflow / appearance | `workflow_plugins.go` 等并入 `internal/tools`；`appearance/settings` 低优先候选，随品牌布局减法保护 | `Provider*` 11 / `Appearance*` 14 按属主改指；不新增顶层包优先 | 插件 ID 与权限串零漂移；品牌布局语义不变 |

**B5 · cloud_agent orchestration（最大头）**
- 迁出：2,834 符号 / 3,225 外呼 / 220 测试文件的 run、tool dispatch、context frame、read tool、generation 回写等编排，按 B1–B4 门面重接；`other` 枢纽按被调目标拆散，不建 `internal/other`。
- 门面：task / canvas / generation / billing / media / provider / ecommerce 门面均已进生产；`cloud_agent` 业务包只消费门面，不消费 cmd / service。
- service：`Agent*` 26 条与 tool catalog / memory 别名改指新业务域包；203 个 handler 仍零改动。app 最终只剩 facadeFiles 登记的零逻辑别名或清零，`service.New` 承担全部装配。
- 守卫：所有 P0–P3 规则生效；baseline 归零或只减不增；`appFiles` 不批量填，仅审计过的精确文件→integration group。
- 验收：云 Agent 契约测试与产品减法行为测试全绿；`app/service.go` 从 `backendShared` 移除；`go-test-shard.mjs` 可按主题分片（N4）。

---

## 4. 与在途 PR 文档的去重表

| 文档 | 本文引用其结论 | 本文需扩展的范围 | 本文不重复论证 |
| --- | --- | --- | --- |
| `composition-root-and-capability-placement.md` | 裁决一（拆空 app）、裁决二（capability 注册表）、B1–B5、不反转 layerViolation | 把 B1–B5 细化到 service 别名、package_roles、facadeFiles、窄测试映射 | 不再论证「拆空 vs 保留底座」与规则表归属 |
| `capability-facade-guard-and-module-discovery.md` | P0–P4、capabilityRules、baseline 只减不增、先接线再开规则 | 每批登记哪些能力、哪些 baseline 下调、与门面进生产的先后 | 不重设守卫结构、AST 检测形态或 CI 分区 |
| `generation-capability-consolidation-analysis.md` | 双真相合并落 `internal/generation`、app 超集、9 条 baseline、typed DTO（PR #180） | B1 的 service 别名改指向与窄测映射；上游同型查证见请求日志 `generation-upstream-parity-check.md`；**B1 补前端 canvas 组件 capability 字段的 round-trip 契约同步** | 不重裁能力契约，不判断 4AI 上游是否同型，不改在途 PR #180 正文 |
| `billing-module-facade-analysis.md` | `*billing.Service` + `Port`、三套协调器是门面链、fail-closed 语义 | B4a 的 app 编排迁出与 service 别名 | 不重判门面链是否重复，不重列估价/退款公式 |
| `task-module-independence-assessment.md` | `internal/task` Facade、task 查询不进 canvas 门面、`TaskScope` | B2 的 app 生命周期迁出、`backendShared` 移除 `app/task_` | 不重述 task↔canvas/generation 边界细节 |
| `canvas-unified-crud-facade-plan.md` | A1/B1/C1/D1、`Read/Mutate/Subscribe`、三面 adapter、低频大批次 | B3 的 app 写链迁出与画布写出口守卫验收 | 不重设 CRUD 内核或幂等/CAS 机制 |
| `canvas-json-source-three-surface-facade-plan.md` | S1 字段行真相源、JSON 降导出投影、`agent ⊆ program` | B3 施工顺序：真相源 → 内核 → 三面 adapter | 不重裁真相源，不讨论旧 payload_json 方案 |
| `canvas-sync-three-surface-facade-view.md` | `Receipt.Changes` 投递、`surface` 由 adapter 确定、读账本为 agent 前置门 | B3 的 app 事件生成层退役与守卫验收 | 不重列 patch envelope / 三座桥映射 |
| `browser-first-media-delivery-design.md` | `assets.Decide`、四类出口、`media.ingest/deliver`、架构首位、触点扫描 | B4b 的 service 别名与窄测映射 | 不重裁本地优先 / opt-in 云同步 / 四项开关语义 |
| `module-extraction-opportunities-codegraph-survey.md` | drama / ark / workflow / appearance 候选与调用量 | B1 ark、B4c/B4e 的落地批次与守卫登记 | 不重新排序候选，不重复抽包机会论证 |
| `independent-process-opportunities-assessment.md` | ecommerce 是最强进程候选、E0–E4 前置条件 | B4d 只做包边界与端口注入，为进程化留 seam | 不提前拆进程，不重复进程范式判据 |
| `partial-consolidation-bypass-audit.md` | A/B/C 分类、`generation` 幻影同源扩展、baseline 口径 | 本文按 B 类把 `Input/Config/WorkflowField` 等并入 B1 验收项 | 不重报 A/B/C 明细，不新开旁路任务 |
| `architecture-overview-facade-narrow-testing-roadmap.md` | 全貌图、N0–N4、`policy.packages` 机制、`backendShared` 现状 | §6 把 N0–N4 映射到每批具体目录与 pattern | 不重画全貌图，不重述窄测试框架原理 |
| `special-case-layer-cutover-implementation.md`（同 PR 追加） | 拆包哲学 P0–P7、判别式 D/S/M、特例层拆解归位的**权威口径**、计费解法2、canvas/tasks 37 处逐处表、死代码三分、构建 DAG | §0/§1/§3 引用其结论定批次落点；service 双口径与本文一致（22 文件 / 827 行 / 0 func / 679 别名 / 686 处 `app.` 引用） | 不重述哲学总纲、逐处表与构建 DAG；**冲突时以该施工文档为准** |

**去重纪律**：能力契约问题由在途 PR #180 覆盖，本文只冻结消费面；媒体裁决由 PR #179 覆盖，本文只接组合根与守卫；**特例层的判别式、逐处归位、构建 DAG 由同 PR 的 `special-case-layer-cutover-implementation.md` 覆盖，本文只做批次落点**；任何「同名函数」先按单 return 门面链排除，再决定是否算重复实现。

---

## 5. 守卫配套：拆空过程中如何冻结新增打洞

| 期 | 动作（引用 P0–P4） | 本文绑定的批次 | 验收 |
| --- | --- | --- | --- |
| P0 | `capabilityRules` + `capabilityFindings`，先开 `canvas.write` 零容忍 | B1 前 | 负例测试证明绕过写出口即失败；`go test ./internal/architecture` 全绿 |
| P1 | `capability-boundary-audit` 报表，输出 task 51/31、canvas 30/22 | B1 | 报表数字与本文 §2.1 一致；脚本不进 CI |
| P2 | 冻结 `task.query` / `canvas.read`，baseline 只减不增 | B2 / B3 前 | 新增一处直调即失败；下降触发 stale-baseline 强制下调 |
| P3 | 门面符号填进规则表，随迁移下调 baseline；新包先登记 `package_roles.go` | B2–B4 | 数字单调下降；`internal/task` 等角色已登记 |
| P4 | S2/S3/S5 接入季度「模块机会盘点」 | B4 后 | 只产候选表，人工裁决后才动生产代码 |

**每批守卫清单**：
1. 新顶层包先在 `architecture/package_roles.go` 登记 `domain`；未登记直接被 `package_classification` 拒绝。
2. 新门面进生产组合根后才开对应 `capabilityRules`；规则含 `Owner / FacadeSymbols / Forbidden / Receivers / BaselineID`，接收者约定写进规则表（如 `s.repo`），不引入 `go/packages`。
3. app 暂留门面文件按精确路径登记 `facadeFiles`；禁止在 app 内写新业务逻辑或第二份实现。
4. baseline 冻结点与迁移在同一提交：删除或下调旧条目，不许扩额；「改善后回涨」视为回归。
5. `generation.call` / `media.ingest` 属「先接线再开规则」；门面未进组合根前不开零容忍，避免守一个不存在的入口。

---

## 6. 窄测试落地：每批怎么改 `verification-policy.mjs`

| 批 | `policy.packages` 新增（`directory → group + pattern` 示例） | `backendShared` 变化 | 验收 |
| --- | --- | --- | --- |
| N0（基线） | 保持现有 17 条映射与 `fast/affected/full` 不变 | 不变 | CI 全绿；`full` 仍是发布门禁 |
| B1 | `backend/internal/generation` → group `capability`，`^(TestModelCapability\|TestCapabilityContract\|TestImageSize\|TestMediaTransport\|TestAutoDL)`；`backend/internal/ark` → group `ark`，`^(TestArkPortrait\|TestArkCallback\|TestArkOrder)` | 不变 | 改 generation/ark 只触发对应 group + `backend:package:*`，不触发 `backend:full` |
| B2 | `backend/internal/task`、`task/canvasbinding`、`task/runtime` → group `task`/`canvas-agent`；原 `canvas/tasks` 映射迁移到新路径 | **移除** `backend/internal/app/task_` | 改 task 不再 `global()`；task 测试随包更名后命中 pattern |
| B3 | `backend/internal/canvas/adapters/{browser,agent,program}` → group `canvas-agent`，`^(TestCanvasMutation\|TestCanvasReceipt\|TestAgentCanvasWrite\|TestCanvasReadLedger)` | `app/service.go` 暂留（仍是组合根装配） | 三面 adapter 可窄跑；画布写守卫与契约测试同批 |
| B4 | `billing` → `billing`；`assets/ingest` → `media`；`drama`/`dramaruntime` → `drama-export`；`ecommerce` 沿用已有映射；`tools` 沿用/扩 pattern | 不变，直到 B5 | 各域包 affected 窄跑；已有 ecommerce/drama-export 映射复用不重建 |
| B5 | `backend/internal/cloudagent`（或 `agentorchestration`）→ group `cloud-agent`，pattern 覆盖已搬迁的 `^TestCloudAgent...` 测试 | app 清零后**移除** `backend/internal/app/service.go`；`identity/worker/` 等安全边界按审计结论再议 | 「改哪个模块跑哪个域包」；`go-test-shard.mjs` 从机械取模改为按门面主题分片（N4） |

**纪律**：pattern 是示例，落库时以搬迁后实际测试名校准；测试名不改则命不中。`appFiles: {}` 只登记审计过的精确文件→integration group，不在 app 上批量铺映射。`full` 不取消，只是日常 `affected` 收窄；契约测试先行，避免窄跑漏跨模块语义漂移。

---

## 7. 风险与边界

| 风险 | 证据 / 影响 | 处置 |
| --- | --- | --- |
| app 体量大、别名目标切换面广 | 628 生产文件 / 154,533 行；679 条 service 别名；22 个 service 文件 import app | 每批只改本批别名，逐域编译 + 相关测试；handler 文件零改动作为硬验收 |
| baseline 必然变化 | 能力 9 条、计费 18 条、task 51/31、canvas 30/22 | 迁移与删除/下调同一提交；stale-baseline 不允许扩额 |
| codegraph 已知盲区 | 漏 `task_billing → taskruntime` 9 条转发边；误报 `taskruntime → app` 10 条接口注入 | 以 grep / 源码为准，单一来源不下结论；「同名 ≠ 重复」先排除单 return 门面 |
| 测试搬迁导致窄测失配 | app 测试 508 文件，cloud_agent 220；pattern 按测试名命中 | 测试随包搬且更名；未更名前不移除 `backendShared` 对应项 |
| 4AI 同型 | 上游可能已有更体系化实现 | 每批动工前按 `AGENTS.md §1` 比对 `F:/Trae projects/open-ai-canvas4AI` 同路径；HOW 取更体系化的一方，全取不自造；上游同型的死代码/设计取向不修，仅安全、数据损坏、阻塞在途交付可例外（写明「上游同版存在，本地先修」）。**generation 上游同型已查证**（`request-logs/2026-12-05/generation-upstream-parity-check.md`，gitignore）：双真相/`NewEngine` 空壳/`registry.go:215-244` 兼容壳在 `origin/main=54d3f9f6` 与本地逐文件归一化 hash 同版、同出 `7ce967df0`，判「上游同版存在、本地先修」理由是**在途 PR #180 收口被双真相阻塞 + 跨端契约风险**，非安全/数据损坏。特例层（`taskruntime`/`canvas/tasks`）上游亦 11 文件同型、无消除先例，拆解属相对上游主动收敛（见施工文档 §8）。 |
| capability 门面化的跨端契约传导 | 后端契约散在 `app/admin.go:151`、`channel_models.go:35`、`agent_canvas_runtime.go:73`、`capability_view.go:33`；前端 `web/src/components/canvas/` ≥14 组件消费 capability 字段 | B1 双真相合并须与前端字段 round-trip 同步；PR #180 只做后端合并时不视为完成，画布面板契约校验列为 B1 验收项 |
| 产品减法回迁 | 拆包容易夹带语义变化 | 两态权限、无 subagent 层级、模型面无 snapshotHash 令牌、storyboard row table 退役、shortplay、品牌布局均不动；每批跑相关行为测试 |

**每批相关测试（不要求全量）**：

| 批 | 必跑 |
| --- | --- |
| B1 | `go test ./internal/generation ./internal/ark ./internal/architecture` + `./internal/app -run 'TestModelCapability\|TestImageSize\|TestArk'`；前端 capability 字段 round-trip 契约校验（与 PR #180 同步，未同步不算完成） |
| B2 | `go test ./internal/task/... ./internal/canvas/commands/... ./internal/handler/...` + `./internal/app -run 'TestTask'` |
| B3 | `go test ./internal/canvas/... ./internal/handler/...` + `./internal/app -run 'TestCanvas\|TestCloudAgentCanvas'` |
| B4 | 按子批跑 `./internal/billing/...`、`./internal/assets/...`、`./internal/drama/... ./internal/dramaruntime/...`、`./internal/ecommerce/...`、`./internal/tools/...` + 对应 app 子集 |
| B5 | `go test ./internal/cloudagent/... ./internal/handler/... ./internal/architecture` + 云 Agent 契约/产品减法行为测试 |

**边界声明**：
- 本文是规划方案；未改生产代码、未改配置/测试，未在主工作区 add/commit/push，未触碰并发文档（尤其 `local-first-agent-product-plan.md`）。
- 提交形态：本文是 PR #185 的主体，同 PR 另有两份追加文档；历次修订均以**追加 commit、不撤回重发、不 force push** 完成，每次只动 PR 分支的 `docs/design/` 文档，其他仓库文件一律不动；操作经临时 worktree，完成后恢复 4AI 原分支与干净工作树。
- 所有动工批次均为建议；实际落地按当时分支重新取证，并遵守默认不 push 纪律。
- 不建第二执行路径：迁包只搬规则与契约，写库仍经门面 / 窄 Port；不复制第二套 CRUD、计费或媒体实现。
