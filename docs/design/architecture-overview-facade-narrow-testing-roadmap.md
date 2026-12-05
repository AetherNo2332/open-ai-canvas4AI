# 架构全貌 + 门面收口 → 窄模块专项测试路线图（2026-12-05）

> 只读侦察 + 总纲，未改生产代码、未 git add/commit/push。当前分支 `replay-4ai-base` / HEAD `6a461bdfd`。
> 本文是**索引与收口**：把今天已产出的十几份细分文档串成一张图、一条路线。细分边界与证据以各自文档为准，本文不重复论证。
> 14:35 追加两个架构裁决（组合根定位、capability 规则归属）见 `composition-root-and-capability-placement.md`；本文 §1/§3 的「门面收口」按其裁决细化为「app 拆空 + capability 注册表」。
> codegraph 索引新鲜：4,788 文件 / 81,897 节点 / 291,783 边，`[OK] up to date`。

## 0. 结论先行

1. **项目不是「没做架构」，而是「域包已铺、组合根没收口」。** 47 个 `internal/` 顶层包里 43 个已在 `architecture/package_roles.go` 登记为 domain；但 codegraph 实测调用量高度倾斜：`app` 单包 628 生产文件 / 508 测试文件，`repository` 被 app 直连 **2147 次**、`canvas` 319 次、`production` 104 次。真正被消费的域包只有 handful，其余多数域包无人调用或是薄壳。
2. **`app/other`（1491 符号 / 被调 4366 次）和 `cloud_agent`（2834 符号）是两块收不拢的硬骨头。** 前者是文件前缀无法归类的枢纽，后者是最大单体簇。门面收口的主要工作量在这两块，不在已抽好的小域包。
3. **窄测试机制已经存在，缺的是「模块成包 + 登记映射」这两步。** `scripts/verification-plan.mjs` 已有 `fast/affected/full` 三模式、`policy.packages` 已登记 17 个域包的 `directory → group + 测试名 pattern`，命中即用 `go test -run <pattern>` 精确跑；但 `app` 内部 628 文件无任何 owner 映射，改一处落到 `!owner → global` 触发全量。门面收口与窄测试是**同一件事的两面**：模块成包后自然获得 directory → group 映射，才能被窄跑。
4. **因此大方向不是「再抽更多包」，而是「按既定边界把 5 个门面接进生产 + 用能力消费守卫冻结增量 + 逐包缩 `backendShared`」。** 全量测试不是要取消，而是随门面收口自然退化为底座回归；日常开发从「每次全量」进化为「改哪个门面跑哪个域包 + 契约测试」。

## 1. 架构全貌（codegraph 实测，2026-12-05）

分层与依赖方向见本文配图（`show_widget` 两张：架构全貌图、门面收口→窄测试因果链）。文字版事实：

| 层 | 构成 | 实测规模 | 状态 |
| --- | --- | --- | --- |
| 入口 | `web/`（React 19）、`handler/`（67 测试文件）、`agent/`（Pi Worker） | 3 类消费者 | 稳定 |
| 组合根 | `internal/app` | **628 生产 / 508 测试文件** | 事实上的巨型域包，最大瓶颈 |
| 门面层 | `service` 别名（全包单 return 透传守卫）+ 在建门面 | 17 个已登记 group pattern | 收口进行中，多数未接生产 |
| 域包层 | 47 个顶层包（43 个 domain） | 被 app 消费集中在 5 个包 | 铺设完成，消费不均 |
| 底座 | `repository` / `model` / `database` / migration v114 | repository 2147 次调用 | 稳定 |

**app 主题簇调用密度**（codegraph `calls` 边，生产代码，文件前缀归簇）：

| 簇 | 符号数 | 对外调用 | 被外调用 | 域包化状态 |
| --- | ---: | ---: | ---: | --- |
| cloud_agent | 2834 | 3225 | 223 | agentcontext/agentmemory/identity 部分已抽 |
| other（枢纽） | 1491 | 890 | 4366 | 无，前缀无法归类的杂物簇 |
| provider | 513 | 492 | 272 | provider/providercatalog 薄壳 |
| drama | 484 | 626 | 64 | production/shortplay 部分 |
| ecommerce | 400 | 508 | 39 | ecommerceagent/catalog/knowledge/skills |
| task | 258 | 473 | 429 | taskruntime 薄；已立项独立模块 |
| project / model / agent / shortplay / channel … | 105–217 | 95–472 | — | 各类薄壳或无 |

**域包被 app 消费排名**：repository 2147 / canvas 319 / production 104 / protocol 72 / canvascommand 67 / platform 48 / workbench 11 / 其余 ≤10。

**反例校准**：`auth`/`skill`/`prompt` 内聚度 96–98% 但只 1–2 文件——它们**已经抽成域包**，app 只剩 bridge 薄壳。高内聚必须同时看符号数与文件数，不能单独当抽包信号（口径见 `module-extraction-opportunities-codegraph-survey.md` §2）。

## 2. 大方向重构机会（按「先接线 → 再抽包 → 后收前端」排序）

| 优先级 | 方向 | 状态 | 细分文档 | 对窄测试的贡献 |
| --- | --- | --- | --- | --- |
| P0 | tool 回执规范化（schema v30/v32 漂移、极简回执） | 提案已 PR 上游 4AI | `5f35052cb` + 当日 tool-receipt 侦察 | 契约测试先立 |
| P0 | 能力消费守卫（import/声明/调用点三层，baseline 只减不增） | 方案已成型 | `capability-facade-guard-and-module-discovery.md` | 冻结旁路，防迁移期新增打洞 |
| P0 | 半收口旁路清理（A1 出站 SSRF、A2/A3 旧路径、A4/A5 双真相） | 报告已 PR #181 | `partial-consolidation-bypass-audit.md` | 消除双路径，边界才可信 |
| P1 | task 独立模块 + EffectGenerate 接线 | 已立项 | `task-module-independence-assessment.md`、`6771f51a6` | **直接**：task 成包→可登记 group 窄跑 |
| P1 | canvas 统一 CRUD 门面（read/write、三面门面、写放大） | 已立项 | `canvas-unified-crud-facade-plan.md`、`canvas-*-facade-*.md`、`fdd24ca30` | **直接**：canvas 成包→窄跑 |
| P1 | generation 能力类型并入 + 门面接线（现为双真相、NewEngine 零生产调用） | 报告已 PR #180 | `generation-capability-consolidation-analysis.md` | 门面接线后才有窄跑对象 |
| P1 | billing 内聚门面（单一 `*billing.Service`，Port 窄接口） | 报告已 PR #180 | `billing-module-facade-analysis.md` | 成包后可窄跑 |
| P2 | drama + dramaruntime（30 文件/12079 行，自带租约循环） | 机会候选，排在 task 之后 | `module-extraction-opportunities-codegraph-survey.md` §3B | 成包后可窄跑 |
| P2 | ark 数字人素材（7 文件/2929 行，边界最干净，适合练手） | 机会候选 | 同上 §3C | 练手验证窄跑链路 |
| P2 | 媒体模块（摄取决策/签名分发/缓存，opt-in 云同步） | 裁决已定稿，PR #179 | `browser-first-media-delivery-design.md` | 成包后可窄跑 |
| P3 | workflow/plugin 并入 `internal/tools`、appearance/settings | 低优先候选 | `module-extraction-opportunities-codegraph-survey.md` §3E/F | 边际收益 |

**上游关系**：本分支已是 4AI 分支；4AI 上游已做的架构整理（体系化实现）一律取上游，本地只守产品减法（两态权限、无 subagent 层级、模型面无 snapshotHash 令牌、storyboard row table 退役、shortplay、品牌布局）。上述方向的「HOW」优先取 4AI 同型，不要为「本地独有」而重写——动工前按 `AGENTS.md §1` 判据做 4AI 同型核验。

## 3. 关键发现：窄测试的开关已经存在，只是没接上

这是本次最有落地价值的发现，逐行证据：

| 机制 | 位置 | 现状 | 缺口 |
| --- | --- | --- | --- |
| 三种运行模式 | `scripts/verification-plan.mjs:29,218,222` | `fast/affected/full` 齐备 | 无 |
| 域包窄映射表 | `scripts/verification-policy.mjs:5` `policy.packages` | 已登记 17 个 `directory → group + pattern` | 只覆盖域包子目录，app 内 628 文件零映射 |
| 精确跑测试 | `verification-plan.mjs:264-268` | 命中 owner 后 `go test ./internal/app -run <owner.pattern>` | pattern 按测试名前缀，抽包时测试须同步更名/搬迁才能命中 |
| app 文件预留映射口 | `verification-policy.mjs` `appFiles: {}`（注释「Add only audited exact file -> integration group mappings」） | 空字典 | 未填；app 内聚低、跨文件调用多，难审计，不宜大规模填 |
| 全量触发器 | `verification-plan.mjs:239-241` | `backendShared` 命中即 `global()` | `backendShared` 含 `app/service.go`、`app/task_`、`model/`、`database/`、`identity/worker/` |
| app 分片 | `scripts/go-test-shard.mjs` | 按测试名排序取模分 4 片 + rest | 机械分片，非主题分片；只跑单片仍是 1/4 app 测试 |
| 不命中即全量 | `verification-plan.mjs:250-252` | `!owner` → `global()` | app 普通文件改动全部落这里 |

**因果链**：app 内文件没有 directory owner（owner 都是 `internal/<域包>/`）→ `!owner` 命中 → `global()` → 全量回归。所以「总是跑全量」不是测试框架笨，是**组合根没有边界**的直接后果。门面收口把主题簇抽成域包后，它们自然获得 directory → group 映射，affected 模式自动能窄跑。

## 4. 窄测试落地方案（随门面收口分期推进，不另起框架）

| 期 | 动作 | 前置 | 验收 |
| --- | --- | --- | --- |
| N0 | 保持 `full` 作为发布门禁、`fast` 作开发反馈，不动现有三模式 | 无 | 现有 CI 全绿 |
| N1 | 每抽一个域包（task / canvas / generation / billing / ark），同步在 `policy.packages` 登记 `directory → group + 测试名 pattern`，测试随包搬迁并更名 | 对应门面接进生产组合根 | 改该包只触发 `backend:app:<group>` + `backend:package:*`，不触发 `backend:full` |
| N2 | 域包测试稳定后，从 `backendShared` 移除 `app/task_`（task 已成包）；`app/service.go` 视组合根变薄程度评估是否保留 | task 门面落地 | 改 task 相关文件不再 `global()` |
| N3 | 用 `capabilityRules`（P0 已设计）冻结「禁止绕过门面直调 repository/域包符号」存量，只减不增；每减一处，对应 app 文件才允许填进 `appFiles` 做窄跑 | 守卫 P0–P2 | baseline 数字单调下降；新增直调即失败 |
| N4 | `go-test-shard.mjs` 的 app 分片从「机械取模」评估改为「按收口后的门面主题分片」 | app 剩余文件已按主题归类 | 剩余 app 测试可按主题窄跑 |

**关键纪律**：
- 窄测试**不是**取消全量测试。`full` 继续作为发布/跨进程 smoke 门禁；日常 `affected` 才收窄。
- 契约测试先行：门面搬迁时先补 JSON round-trip / 行为契约测试（generation 分析已列第一步），否则窄跑会漏掉跨模块语义漂移。
- `backendShared` 缩减要保守：`app/service.go` 是组合根装配，改它确实影响全局，变薄前保留合理。

## 5. 与已有文档的关系（不重复、不冲突）

| 本文角色 | 说明 |
| --- | --- |
| 全貌图 | 本文两张 `show_widget` 是唯一「一张图看全局」的产物，细分文档无全貌图 |
| 索引 | §2 表把十几份细分文档按优先级串起来，每份只给一句定位 |
| 新发现 | §3「窄测试开关已存在但没接上」是本次首次逐行取证，此前文档未覆盖 |
| 不重复 | 域包边界、守卫规则、抽包落点、媒体裁决均以各自文档为准，本文不重述细节 |

## 6. 边界声明

- 本文只读侦察 + 新增文档，未改生产代码、未加脚本入库、未提交、未 push；并发 session 的既有改动（如 `local-first-agent-product-plan.md` 的 M）保持原样。
- codegraph 用于一次性「发现」，已知会漏转发边、误报接口注入；所有数字均经源码/grep 稀疏复核，单一来源不下结论。
- 「同名 ≠ 重复」：单 return 透传门面是合法形态，由 `responsibilities.go` 守卫，重复检测须排除。
- 是否独立成模块/进程仍按产品减法判据人工裁决；本文只给候选、排序与证据，不替产品决策。
- 产品减法不动：两态权限、无 subagent 层级、模型面无 snapshotHash 令牌、storyboard row table 退役、shortplay、品牌布局。
