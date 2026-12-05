# 半收口旁路审计：抽包/门面只做一半的当前树扫描（2026-12-05）

> 只读侦察 + 去重分类。**未改生产代码、未 git add/commit/push**。当前分支 `replay-4ai-base` / HEAD `6a461bdfd`。
> 方法：4 路只读子 agent 并行（codegraph DB 聚合、AST 结构归一化、git 历史、前端/Agent 面）＋主 agent 稀疏 grep/Read 复核。
> codegraph 状态：4,788 文件 / 81,897 节点 / 291,783 边，`[OK] Index is up to date`。
> 未触碰并发文件（`docs/design/local-first-agent-product-plan.md` 的既有 M、其余近期 PR 设计文档）；临时脚本仅在 `F:/tmp`、`F:/tmp/recon/`，未入库。

## 0. 结论先行

1. **办法可行且有产出。** 用「codegraph 一次性聚合 → 稀疏源码复核 → git 历史取证 → 与最近 PR 的计划文档比对」四步，4 路子 agent 共给出约 40 条信号；去重后分为 A「未被计划覆盖的新发现」10 条、B「同源扩展，并入已有计划」5 条、C「已覆盖/基准」8 条。没有新增任何脚本或门禁。
2. **最强的新发现是安全语义差异**：`app` 下 5 个生产文件自建 `&http.Client{}`，文件内零 `ValidateOutboundURL/ValidateOutboundHost`，而 `app/outbound_alias.go:20-79` 已提供全套出站校验别名。这不是风格问题，是绕过 SSRF/私网出口校验。
3. **「fresh cutover 无兼容层」被两处双路径破坏**：Skill 运行时 `legacy-go` 仍是默认回落（`cloud_agent_pi_bridge.go:340`、`cloud_agent_runtime.go:353`），而新建运行已强制 native；根任务解析 `cloudAgentRunRefFor` 注释自述「旧路径优先…删除根任务只需删掉这里的旧路径分支」，已扩散到 9 个调用点。
4. **前端不是「无旁路」，而是「声明与消费脱节」**：`web/src/services/api/request.ts` 的 `http` 门面确实零绕过；但面板配置 `modelSource` 3/3 声明零消费、`extensions` 6 项仅 `episode-target` 被消费，旧画布聊天 UI + 6 对同名 util + 两套事件投影仍在，与新公共面板并存。
5. **generation 幻影不止能力类型**：同一骨架提交 `7ce967df0` 还留下 `Input`/`Config` 整条输入合同、`WorkflowField`、`MediaHydrationPolicy` 三个零外部消费的双真相；这是已 PR 的 generation 计划的同源扩展，**并入该计划即可，不新立项**。
6. **纪律提醒**：3 号 agent 的 git 历史项均 4AI 同型或已覆盖，`baseline.json` 435 条无 stale；其余发现**尚未逐条做 4AI 同型核验**。按项目纪律，动工前先比对 4AI 克隆同路径；上游同型的死代码/设计取向不修，唯一例外是安全、数据损坏、阻塞本地功能（正文须写「上游同版存在，本地先修」）。

## 1. 方法（可复算，不进门禁）

| 步骤 | 做法 | 命令/位置 |
| --- | --- | --- |
| ① 索引新鲜度 | 先确认 codegraph 不是旧索引 | `F:/npm/codegraph status` |
| ② 零消费导出符号 | 只读打开 `node:sqlite` 的 `.codegraph/codegraph.db`，对 `nodes` + `edges(kind='calls')` 一次 group by，统计每个导出符号的「包外生产调用数」；再用 source 扫描纠正 alias/单 return 转发/接口注入 | 复用 `docs/design/module-extraction-opportunities-codegraph-survey.md` §1 口径 |
| ③ 重复实现 | Go AST 打印函数体 → 压空白 → SHA-256 前 12 位 → 跨包分组；排除 <4 语句 / <300 字符 / 单 return 透传；阈值外再跑结构归一化（忽略函数名与错误文案） | `F:/tmp/recon/dupfunc.go`、`shapefunc.go` |
| ④ 迁移残骸 | `git show --name-status -M <refactor commit>` 看 R0xx 平移；`git log -S` 查双真相出生点；grep TODO/legacy/compat；查 `baseline.json` stale | 基准案例 `7ce967df0` |
| ⑤ 计划去重 | 逐条与最近 PR 的设计文档比对，分 A/B/C 三类（见 §2） | `docs/design/*.md`、4AI 分支 `5f35052cb`/`6771f51a6`/`fdd24ca30` |
| ⑥ 上游同型 | 4AI 本地克隆只读比对 | `git -C "F:/Trae projects/open-ai-canvas4AI" show/cat-file/hash-object/diff` |

**不使用 codegraph 当守卫**：守卫应复用 `backend/internal/architecture`（AST + baseline 单调收紧 + CI `backend-rest`），见 `capability-facade-guard-and-module-discovery.md`；codegraph 只用于一次性发现，避免把索引新鲜度变成 PR 门禁依赖。

## 2. 与最近 PR 计划的去重口径

| 最近 PR 的文档批次 | 已覆盖主题 | 本次分类动作 |
| --- | --- | --- |
| `fdd24ca30` canvas 10 份（统一 CRUD / 三面门面 / 字段行真相源 / patch 退役 / 写优化） | canvas read/write、写放大、三面门面 | `s.repo.CanvasProjectForUser` 30/22、画布写路径 → **C 已覆盖** |
| `6771f51a6` task 独立模块 + EffectGenerate 接线 | task 门面、EffectGenerate、`generate_media_batch` 退役 | `TaskForUser` 51/31、3 组 app↔commands 重复 → **C** |
| `5f35052cb` tool 回执规范化 | schema 版本、回执极简化、统一记账出口 | v30/v32 漂移 → **C（P0，提案已列）** |
| PR #179 `browser-first-media-delivery-design.md` | 媒体摄取/签名分发/缓存 store | 3 组 localforage、上游域名收敛点 → **C** |
| PR #180 `generation-capability-consolidation-analysis.md` + `billing-module-facade-analysis.md` | 能力类型/NewEngine、计费门面链 | 能力双真相、finance→task_billing→taskruntime → **C**；`Input/Config`/`WorkflowField`/`MediaHydrationPolicy`/`CapabilitySpec` 规则/registry 空壳 → **B 同源扩展** |
| `local-first-agent-product-plan.md`、`independent-process-opportunities-assessment.md` | 前端产品化、ecommerce 直连 LLM 拆进程 | ecommerce `/chat/completions`、事件投影前移 → **C/部分覆盖**；其余前端半收口 → **A** |

分类规则：**A** = 既不在上述计划的验收项里，也不是其前置；**B** = 同一根因/同一提交，计划只点了其中一部分，需在原计划里扩范围而非新立项；**C** = 已是计划的验收项或已登记的基准信号。

## 3. A 类：未被计划覆盖的新发现

| # | 信号 | 证据（file:line + 实测） | 影响 / 建议 | 置信度 |
| --- | --- | --- | --- | --- |
| A1 | 原生 HTTP 客户端绕过 `outbound` 出站门面 | `app/eagle.go:344`、`ecommerce_agent_provider.go:221`、`ecommerce_knowledge_import.go:86`、`ecommerce_skill_install.go:383`、`transcription_whisper.go:53`；5 文件 5 处 `&http.Client{}`，同文件零 `ValidateOutbound*`；`app/outbound_alias.go:20-79` 已给出别名（`grep -Rn '&http.Client{' app/`） | SSRF/私网出口校验可被绕过；先做 4AI 同型核验，若同型按「安全例外」本地先修，并把调用点改走 `outbound` 别名 | 高 |
| A2 | Skill 运行时 legacy-go / pi-native 双路径，旧模式仍为默认 | `cloud_agent_native_skills.go:50-53`；`SkillRuntimeMode` 23 处/12 文件；分支点 `cloud_agent.go:417`、`cloud_agent_tools.go:96`、`cloud_agent_pi_bridge.go:340`、`cloud_agent_run_create.go:371`；`firstNonEmpty(..., cloudAgentSkillRuntimeLegacy)` 在 `cloud_agent_runtime.go:353` | 新建已强制 native，旧路径只靠「默认回落」存活，违反 fresh cutover；裁决后删 legacy 分支而非加开关 | 高 |
| A3 | 根任务「旧路径优先」双读 | `app/cloud_agent.go:284-296` 注释自述待删；`cloudAgentRunRefFor` 9 调用点/6 文件（`:341`、`cloud_agent_interjection.go:131`、`cloud_agent_permission.go:126`、`cloud_agent_run_create.go:82,155,493,542,563`） | 代码自带删除说明，属于典型「兼容分支没收口」；先确认 `LegacyTask` 9 处的读语义再删 | 高 |
| A4 | `storyboardAssetRole` 同一规则两份且已漂移 | `canvas/commands/native_connections.go:314-332` 认 `wardrobe/weapon`；`canvas/references/migrate.go:876-890` 只认 `environment/prop`；各 1 调用点 | 迁移链与命令链对同一素材给出不同角色，是数据语义分叉不是风格重复；单一真相源收口 | 高 |
| A5 | `officialPluginPackageDir` 双份实现 | `app/protocol_plugins.go:313-341` ↔ `generation/registry.go:185-212`；结构归一化 hash `40026404bd12`（8 语句/303 字符）；两侧各读一次 `CANVAS_OFFICIAL_PLUGIN_DIR` | 域包侧与 app 侧同构实现；`generation` 分析文只提 app helper 改 `ScreenSpecResolver`，未覆盖 generation 副本 | 高 |
| A6 | `videoImageRole` 首帧/尾帧规则两份 | `app/provider_video.go:503-520` ↔ `protocol/request_values.go:150-165`；5 分支同 fallback；两 provider 路径并存 | 规则等价但载体不同，AST 字面 hash 抓不到；属手写/声明式协议双真相 | 中高 |
| A7 | `operationSummary` 逐字重复 | `app/protocol_registry.go:97-108` ↔ `protocol/manifest.go:522-533`；3 语句，低于既定 300 字符阈值 | 域包规则在 app 重写；阈值外人工补出，优先级低 | 中 |
| A8 | 前端面板配置「声明多、消费少」 | `configs/canvas.ts:10`、`drama.ts:10`、`platform.ts:10` 的 `modelSource` 3/3 零消费；`extensions` 6 项仅 `episode-target` 被 `agent-panel.tsx:836,839` 消费；`panel-capabilities.ts:26-27` 按后端 slots 覆盖 | 配置字段成为第二真相，后续改配置不生效；裁决「补实现」或「删字段」，不留空声明 | 高 |
| A9 | 旧画布聊天整链与新公共面板并存 | `canvas-cloud-agent-chat-ui.tsx` 与 `agent-chat-ui.tsx` 8 组近似文件（主 UI 163 行差）；6 对同名 `lib/agent/*` ↔ `lib/canvas/*` util（如 `agent-tool-retry.ts` 45/45 行）；事件投影 `conversation-events.ts` 399 行/46 处 `event.type` ↔ `cloud-agent-events.ts` 412 行/50 处；死 hook `components/canvas/use-agent-panel-layout.ts:13` 零调用且与 agent 版共用同一 localStorage key | 旧链仅被测试/lib 引用，页面已零直接 import；倾向整链删除而非双修，否则同 key 与同规则易单边漂移 | 高 |
| A10 | test-only 薄壳 | `ecommerceskills/catalog.go:128 SelectManaged` 8 次测试/生产 0（app `ecommerce_managed_skills.go:151` 直调 `SelectCatalog`）；`agentcontext/durable_checkpoint.go:35 ValidateJournalWindow` 5 次测试/生产 0（app `cloud_agent_checkpoint.go:99,104` 直调下一层） | 清理或接线；后者可能是有意组合入口，先问属主 | 中（前者高） |

## 4. B 类：同源扩展，并入已有计划（不新立项）

| # | 信号 | 证据 | 与现有计划的关系 |
| --- | --- | --- | --- |
| B1 | `generation.Input`/`Config` 整条输入合同无人消费 | `internal/generation/types.go:12,57,83,87`；全后端 `generation.Input|generation.Config` 0 处；活实现在 `app/provider.go:72,103,107` | `generation-capability-consolidation-analysis.md` 只覆盖能力类型；把输入合同纳入同一「单一真相」提交 |
| B2 | `generation.WorkflowField` 类型副本 | `types.go:108-140` 仅本包 5 处、外部 0；app `workflow_provider_field.go:17` 含 `UnmarshalJSON`，生产约 50 处 | 同一提交 `7ce967df0` 出生；合并时保留 app 超集（含自定义反序列化） |
| B3 | `generation.MediaHydrationPolicy` 死类型 | `types.go:142-145` 生产/测试均 0；app `provider.go:272` 六字段策略约 13 处；`generation/deps.go:11` 仍传 `preferURL bool` | 2 字段子集从未接线；并入 B1 的契约测试范围 |
| B4 | `CapabilitySpec` 规则仍在 app | `app/model_router_capability.go` 623 行：`Decode/Normalize/Validate/MatchCapability` 在 `:202,214,219,303`，经 `service/aliases_funcs.go:20,35,44,62` 外泄；18 处/10 文件 | 分析文 §3.2 只计划搬类型，规则函数未列；需在同批迁移，避免「类型已并、规则仍在 app」 |
| B5 | `generation/registry.go` 兼容旧名空壳 | `registry.go:215-244` 注释「兼容包内未导出旧名」；10 wrapper 中 9 个生产零调用，唯一 `loadOfficialFallbackRegistry` 被同样零接线的 `engine.go:23` 调用 | 与「门面从未落地」同根；接门面时直接删空壳，不保留兼容层 |

## 5. C 类：已覆盖 / 基准（不重复立项）

- 能力双真相 `generation/types.go:148` 与 `NewEngine`：PR #180 generation 分析的验收项；A/B 类扩展不要重复写进新计划。
- 计费三套协调器（`finance_estimates.go:115` → `task_billing.go:26` → `taskruntime/billing.go:38`）：合法单 return 门面链，Billing 分析的验收项。
- `s.repo.TaskForUser(` 51/31、`s.repo.CanvasProjectForUser(` 30/22：task/canvas 门面计划的存量冻结项。
- 3 组 app ↔ `canvas/commands/upstream_pure.go` 逐字重复：守卫文档的基准信号，不重复报。
- 画布写出口：未发现新旁路（`CreateCreationCanvas` 是 `UpsertCanvasProject` 单行透传），保持「已干净、零容忍」判定。
- 媒体触点与 3 组 localforage store：PR #179 §2.6 已盘点。
- schema v30（`cloud_agent_tools.go:62`、`TOOL_SCHEMA.json:2`）vs 测试断言 v32（`cloud_agent_generation_prompt_contract_test.go:63,93`）：4AI `5f35052cb` 提案已列 P0，本次不重复开任务。
- `ecommerce_agent_provider.go:297` 直连 `/chat/completions`：独立进程评估 + 能力文档已覆盖。
- git 历史项（`d3c93497e` 契约迁移被 merge 回退、`cloud_agent_canvas_commandrun.go` 旧壳、agentprofiles TODO、`facadeFiles` 只登记 1 个文件）：3 号 agent 判定均 4AI 同型或已覆盖；其中 `capability-facade-guard-and-module-discovery.md:124` 把计费链写成「已由 `responsibilities.go` 守卫」属**文档误述**（`responsibilities.go:12-14` 只登记 1 个文件），应在该计划中改为「形态合法但尚未纳入 facadeFiles」，不是代码债务。

## 6. 下一步建议（按优先级，均不 push）

| 序 | 动作 | 验收 |
| --- | --- | --- |
| 1 | 对 A1 做 4AI 同型核验；若同型仍按安全例外本地先修，5 处改走 `outbound` 别名 | 5 文件零自建 `http.Client`；出站校验负例测试存在 |
| 2 | 裁决 A2/A3 的旧路径删除窗口（fresh cutover，不加开关） | 默认不再取 legacy；`cloudAgentRunRefFor` 旧分支与 `LegacyTask` 退出 |
| 3 | A4/A5 单真相收口 + A6/A7 低优先清理 | 两链同规则同源；结构归一化 hash 不再跨包命中 |
| 4 | A8/A9 前端空声明与旧链裁决（补实现或删字段/删整链） | 页面零旧链 import；配置字段全部有消费点 |
| 5 | 在 PR #180 generation 计划里扩 B1–B5 的验收项 | `Input/Config/WorkflowField/MediaHydrationPolicy` round-trip 契约测试；规则与空壳不再留 app |
| 6 | 守卫仍按 `capability-facade-guard-and-module-discovery.md` 的 P0→P2 推进（先 `canvas.write` 零容忍，再冻结 task/canvas 读），不另起 codegraph/Python 门禁 | `go test ./internal/architecture` 全绿；新增直调即失败 |

## 7. 边界声明

- 本报告只新增文档，未改生产代码、未加脚本入库、未提交、未 push；并发 session 的既有改动保持原样。
- 子 agent 的 codegraph 结果均已做源码复核；`codegraph` 已知漏转发边、误报接口注入，单一来源不下结论。
- 「同名 ≠ 重复」：单 return 透传门面排除；结构归一化补充命中均标注阈值外，需人工裁决。
- 除 3 号负责的 git 历史项外，**4AI 同型未逐条核验**；不得据此直接判定「本地独有」。
- 不重开已 PR 的重构计划；B 类只在原计划里扩范围，C 类只作为验收项引用。
- 产品减法不动：两态权限、无 subagent 层级、模型面无 snapshotHash 令牌、storyboard row table 退役、shortplay、品牌布局。
