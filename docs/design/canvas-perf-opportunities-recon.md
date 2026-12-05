# 画布性能优化机会侦察（CRUD 核心 + 三门面落地后）

> 2026-12-05。状态：**只读侦察报告**，未改生产代码、未提交、未 push。
> 基线 HEAD `f840ae65b`（`replay-4ai-base`，已同步上游 54d3f9f62 的 S1 26 提交）；schema v116 / 账本 v10 / tool schema v30。
> 方法：4 路只读子 agent（轮询 / 差量提交 / media+渲染 / 事件总线模块化）+ 主 agent 交叉复核；codegraph 已 `sync`（373 文件变更），用 `query/explore/callers/impact` 辅助取证。
> 用户核心判断：开销主要在「去轮询化」与「前端优先编辑 + 定时定期批量增量差量提交」，且认为会随 CRUD/三门面落地自然消解。

## 0. 结论先行

**方向对，但"落地即自然消解"被高估。** 三个关键事实：

1. **最后一环没接上**：后端已投递 `Receipt.Changes`（`backend/internal/canvas/realtime.go:53-60,171-193`），前端 WS 客户端也解析并保存了 `state.change.changes`（`web/src/services/canvas-realtime-client.ts:128,166`），但**业务消费点 `applyAgentCanvasChange` 签名只收 `{revision}`、内部仍全量拉 + rebase**（`web/src/services/user-data-sync.ts:449-452,470`），完全没读 `changes`。所以现在删轮询会丢变更——必须先补「前端消费 changes / 按需读投影」这一环，这是去轮询化的真正前置条件。
2. **轮询的大头与画布 CRUD 无关**：前端约 38 处周期点 + 后端 13 组 ticker，会被 CRUD/三面/事件总线落地消解的仅画布 sync-status 主轮询（30s/2s）≈ 3–5%；其余是生成任务进度、Agent 队列/预览、编辑租约、WS 心跳、第三方任务、公告/支付等独立业务。
3. **差量提交已经落地大半，剩下的不是"副作用"**：本地优先编辑 + 500 ops 批量 + mutationID 幂等 + S1 字段行 upsert + resources 差量都已就位；剩余真优化点（内存全文档 assemble/diff、versions 全表读、receipt 整份 body、进程锁）是独立项，不会随三门面落地消失。

media 客户端直连（browser-first）目前零实施、只到"访问描述 + 307 直签"，是独立于 CRUD 的完整工作流；渲染层剩余可优化点也都在 CRUD 之外。

## 1. 轮询现状（子 agent A）

| 轮询点 | 文件:行号 | 对象/频率 | 分类 | 随落地消解 | 证据与理由 |
| --- | --- | --- | --- | --- | --- |
| 画布 sync-status + revision 落后全量刷新 | `web/src/pages/canvas/use-canvas-project-lifecycle.ts:352-380`；`services/canvas-sync-polling.ts:29,41,52`；`api/user-data.ts:92` | 画布状态/revision；连通且无 agent=30s，否则 2s，后台≥15s | A | 是（有条件） | 轮询体调 `getCanvasSyncStatus`，revision 落后 → `refreshCanvasAfterAgent` 全量 GET（`user-data-sync.ts:440,455,470`）；事件通道已存在 |
| Agent SSE 合并刷新定时器 | `services/agent-canvas-sync.ts:43-49,71-75` | 画布投影；40ms 合批 + 1s 最小间隔 | A | 部分 | `realtimeConnected()` 已抑制重复 GET；但 `changes` 未消费，仍需兜底 |
| 编辑租约心跳 | `use-canvas-project-lifecycle.ts:348-351`；`canvas-edit-leases.ts:302-320` | 租约续期/节点写互斥；2s | B | 否 | 写协调心跳，非内容读取；S1 字段行不替代（注释明示独立） |
| WS 看门狗/重连 | `canvas-realtime-client.ts:98-101,199-225` | 连接健康；15s 巡检、45s 无消息关闭、500ms→30s 退避 | B | 否 | 传输层保活，与 CRUD 无关 |
| 任务列表/活动任务/完成探测 | `use-canvas-workspace-tasks.ts:24-29`；`use-canvas-active-tasks.ts:15`；`generation-success-notifier.tsx:21,124-132` | 生成任务状态；3/10s、10s、2s→30s | B | 否 | 已有 SSE 仍保留为"发现漏任务"兜底 |
| Agent 会话/队列/导演预览 | `use-agent-conversation.ts:74`；`use-agent-message-queue.ts:98`；`conversation-controller.ts:87,104-105,577-599` | 目录/队列/预览；4s/4s/5s/2.5s×24 轮 | B | 否 | 与画布 CRUD 无耦合 |
| 短剧/工作室/项目/素材进度、公告/后台/支付 | 见子 agent 报告原始清单 | 2.5s–3min | B | 否 | 独立业务进度轮询 |
| 上游异步任务轮询 | `sdk/creation-platform/client.ts:82,160`；`generation/polling/poll.go:89-110` | 第三方任务；1.5s 起 | B | 否 | 上游协议无推送通道 |
| 后端 ticker | `agent_message_dispatch.go:26`；`agent_scheduler.go:305,336`；`billing_auto_refund.go:91` 等 13 组 | worker 领取/续租/清理/SSE 拉取；250ms–6h | B | 否 | 服务端调度与保活 |
| 纯 UI 计时/debounce/占位 | `auth-login-form.tsx:69` 等 | 倒计时/动画 | C | 不涉及 | 不发远端请求 |

**交叉验证（主 agent 亲核）**：
- 后端已超越"只推 revision+actor"：`RealtimeEvent` 带 `changes/surface/operationId/documentEpoch/eventSeq`（`canvas/realtime.go:48-61`），`PublishCanvasChange` 投递（`:171-193`）。
- 前端解析但不用：`canvas-realtime-client.ts:128,166` 存 `state.change.changes`；`use-canvas-project-lifecycle.ts:371-375` 只取 `state.change.revision` 调 `applyAgentCanvasChange`；后者（`user-data-sync.ts:449-452`）内部 `refreshRemoteCanvas` → `getRemoteCanvasProject`（`:470`）全量拉。**全网无 `state.change.changes` 的消费点**。
- 该轮询同时承载 `agentActive` 与 `canvasEditLeases.status()`（`:355-359`），不能整段删，需拆通道。
- Redis 扇出失败仅告警、无 outbox（`canvas/realtime.go:245-247`），轮询仍是丢事件兜底。删轮询需先补 `eventSeq` 间隙检测/重放。

## 2. 增量差量提交现状（子 agent B）

| 写回环节 | 文件:行号 | 当前形态 | 分类 | 自然消解 | 证据 |
| --- | --- | --- | --- | --- | --- |
| 编辑提交 | `use-canvas-node-editor.ts:258-263`；`user-data-sync.ts:778-792,872-888` | 本地先改、订阅后 debounce 批量 | A | 保留目标形态 | 窗口 `min(1200,max(0,5000-elapsed))` |
| 请求差量 | `user-data-sync.ts:1188-1263`；`canvas-mutation-batches.ts:3-4,22-40`；`operations_apply.go:35` | 字段/节点级 ops，单批≤500 | A | 已落地 | `patch_node/set_field`；前后端均 500 上限 |
| HTTP→内核 | `handler/user_data.go:587-609`→`operations_apply.go:73-75`→`document_commit.go:62-116` | browser adapter→`CommitDocument` | A | 已收敛 | 三面写经 commit 内核，入口非 `Execute` |
| 持久化 | `commands/field_persist.go:217-236`；`canvas_field_source.go:173-185`；`migrations_zzzzzzzz_canvas_field_source.go:17-19,70-84` | 字段行 upsert；v116 删 payload | A | 已消解整份落库 | S1 为唯一真相源 |
| resources | `repository/canvas_commands.go:153-232` | current/history 差量删插 | A | 已独立落地 | 非全删全插，但 current 仍读全表 |
| 写后 GET | `user-data-sync.ts:1704-1711,1744-1756`；`api/user-data.ts:187-199` | 正常路径合成快照；revision 不符/冲突仍 GET | B | 否 | C5 未完全删；可改为返回 changeset/ETag |
| `Receipt.Changes` | `commands/contracts.go:33-46`；`document_commit.go:466-471`；`handler/user_data.go:608`；`user-data-sync.ts:1744-1751` | 后端生成，前端未用 | B | 否 | ACK 只返回 `project/mutationId` |
| 仍读整文档/diff | `document_commit.go:159-163`；`document_commit_plan.go:10-12` | assemble 全 doc 后 `Diff` | B | 否 | 字段行落库差量 ≠ 计算差量 |
| versions/receipt | `repository/canvas_commands.go:48-56,68-74`；`commands/service.go:477,631-638` | versions 全表读；命令 receipt 存整份 body | B | 否 | 浏览器 mutation receipt 已摘要化，内核未 |
| 高频写入 | `commands/service.go:29,481`；`document_commit.go:64-65,94` | 进程锁+DB 锁 | C | 否 | 16ms 高频写会串行化 |
| 幂等键 | `commands/service.go:209-210`；`operations_apply.go:97,111-130` | 命令键含 epoch；浏览器键 user+canvas+mutationID | C | 否 | 勿把 epoch/runID 加进浏览器幂等键 |

**注意**：旧 `SaveAgentCanvasWrite` 函数名已不存在（文档/注释过时）；S1 不消解 debounce/journal/rebase；resources 差量和浏览器侧 receipt 摘要已合入，属独立优化而非纯落地副作用。

## 3. media 直连与渲染性能（子 agent C）

| 优化点 | 文件:行号 | 状态 | 随 CRUD/三面 | 收益/风险 |
| --- | --- | --- | --- | --- |
| 云资源展示直连 | `assets/access.go:107-189`；`handler/resource_delivery.go:51-58`；`file-storage.ts:124-130` | 已做 | 无关 | 大/低（307 直签 OSS/CDN） |
| local/proxy 正文 | `assets/access.go:143-151,169-204`；`handler/resource_delivery.go:60-94` | 已做（例外） | 无关 | 小/低（附件/私源/转码副本） |
| 上游→服务端入库 | `app/task_media_storage.go:169,192-193,234`；`resource_store.go:287,399` | 未做直采 | 无关 | 大/高（生成字节全过服务端） |
| client 分发/驻留 | `assets/access.go:28-32`；`browser-first-media-delivery-design.md:16-23` | 未做 | 无关 | 大/高（DeliveryMode 仅四档） |
| provider-input 浏览器 | `app/resource_access.go:39`；`api/resources.ts:585-587` | 部分 | 无关 | 小/低（前后端口径不一致） |
| poster-first | `canvas-node-media-content.tsx:164,174-204`；`canvas-video-preview.ts:84-108` | 部分 | 相关 | 大/中（仍浏览器截帧上传、thumbnail 回落原件） |
| 生成视频整 Blob 预热 | `project-asset-sync.ts:459-466`；`resource-blob-cache.ts:27,131-136` | 未做移除 | 无关 | 大/低（预算仍 2GiB） |
| 三层 LOD/预算 | `canvas-node-lod.ts:1-11`；`use-canvas-progressive-node-mount.ts:6-7,25-50` | 部分 | 无关 | 中/低（shell/preview/full 已落地；280/420/720、4ms/12 固定无自适应） |
| live/minimap/连接 | `canvas-live-viewport.ts:63-105`；`canvas-mini-map.tsx:66-104,152-198`；`canvas-leafer-graphics-layer.tsx:240-277,327-347` | 已做，有残点 | 无关 | 中/低-中（小地图仍全量重绘、连接索引全量 rebuild） |
| 帧预算观测 | 未见画布 P95/长任务埋点 | 未做 | 无关 | 中/低（无法据实测回填参数） |

## 4. 事件总线模块化（子 agent D，codegraph 辅助）

**一句话**：可抽出「传输 + 订阅语义」事件总线消费 SSE/WS/Redis，但**不能吞并 `Receipt.Changes` 或 Agent SSE**；最大障碍是画布事件已绑定 revision/scope/去重，且统一 CRUD 已定单条投递 route。

分层（文字版）：

```
根能力层：SSE（task-text-stream / agent wake）/ WebSocket（canvas room）/ Redis pubsub
   ↓  transport / cursor / scope / 去重
事件总线模块（候选独立层）
   ↓  订阅语义
业务消费：canvas_changed / task progress / notification
   ↑ 旁路保留：Receipt.Changes 仍留 canvas/commands → notifier（不进通用总线）
```

| 总线/机制 | 文件:行号 | 层次 | 纳入 | 证据（含 codegraph） |
| --- | --- | --- | --- | --- |
| WS+Redis room | `canvas/realtime.go:48,100,234`；`handler/canvas_realtime.go:34,78` | 根能力/语义 | 部分 | `Changed→RealtimeEvent`；`publish→realtimeEnvelope` |
| post-commit notifier | `repository/canvas_change_notifications.go:29,48`；`app/service.go:190` | 语义 | 保留内核 | `newService→PublishCanvasChange` |
| canvas_changed | `canvas/realtime.go:171,184`；`canvas-realtime-client.ts:155,170` | 语义/消费 | 复用不改 | codegraph impact `CanvasRealtimeEvent`=11 符号 |
| Task SSE | `handler/routes.go:298,322`；`task-center.ts:531,552`；`task-text-stream.ts:15` | 根能力/语义 | 可入传输层 | `taskTextEventCursor` callers=4；`consumeTaskTextStream` impact=7 |
| Agent SSE/wake | `handler/agent.go:456,494`；`agent_wake_stream.go:24`；`api/agent.ts:273,314` | Agent 边界 | 排除 | `AgentWakeSubscription` impact=5 |
| FE CustomEvent/zustand | `task-center.ts:377,686`；`use-canvas-workspace-tasks.ts:45`；`generation-completion-tracker.ts:8,36` | 业务消费 | 可收敛 | `observeGenerationTaskStatus` callers=9 |

**落地约束**：后端新包须登记 `architecture/package_roles.go:5,65`，域包不得 import app/service（`AGENTS.md`）；前端纯能力放 `web/src/lib/`、副作用留 `web/src/services/`。分期建议 C0 盘点 → C1 传输适配 → C2 画布订阅迁移 → C3 Task SSE → C4 测试；不碰 Agent 事件体系与 B6 保护带（已退役）。复用 `PublishCanvasChange`，避免第二 route。硬编码事件名散落证据：codegraph impact 显示 11/33/10 个符号受事件名变更影响。

## 5. 建议的优先级（综合三路）

| 优先级 | 动作 | 依赖 | 收益 |
| --- | --- | --- | --- |
| P0 | 前端接 `Receipt.Changes` 消费 + `eventSeq` 间隙重放，把 `applyAgentCanvasChange` 从全量拉改成按需读投影 | 内核已投递，纯前端改造 | 解锁去轮询；S=500KB 出口字节显著下降 |
| P0 | 拆分画布 sync 轮询：内容同步交给事件通道，保留 `agentActive`/租约状态为独立轻量通道 | P0 前置 | 2s 高频轮询 → 心跳级 |
| P1 | 移除生成视频整 Blob 预热（2GiB 预算） | 无 | 大，风险低 |
| P1 | 服务端首帧供应链（OSS video/snapshot）+ 浏览器截帧降级 | 无 | 大，中风险 |
| P1 | 差量提交残留：内存 assemble/diff → 字段行直算、versions 前置全表读、命令 receipt 摘要 | S1 已落地 | 中，独立项 |
| P2 | 事件总线模块化（传输+订阅层），复用 `PublishCanvasChange` | P0 完成后边界更清晰 | 中，降低硬编码散落 |
| P2 | 渲染自适应帧预算 + P95 埋点、连接索引增量、小地图分层重绘 | 无 | 中，需实测回填参数 |

## 6. 边界声明

四个子 agent 与主 agent **全程只读**：未修改任何生产代码、配置、测试或设计文档；未 git add / commit / push。对并发 session 的 `docs/design/local-first-agent-product-plan.md`（M）及其余 untracked 设计文档仅读取。codegraph 临时证据未入库。
