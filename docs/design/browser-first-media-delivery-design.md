# 浏览器优先的媒体下发与可选云同步（本地优先 + opt-in 备份）

> 状态：**裁决全部已定（含 §5 四项开关语义），设计草案**。2026-12-05。  
> 范围：**仅浏览器前端 + 服务器后端**；Wails / 桌面壳本次不纳入（用户明确）。  
> 前置：`docs/design/desktop-media-residency.md`（降压分析，已从 shortplay 分支回迁）、`canvas-structured-source-cutover-plan.md`（R1–R4 字段行真相源，裁决已定但代码未落地）。  
> 证据：2026-12-05 四路只读子 agent 当前工作树取证；未改生产代码、未提交、未 push。

---

## 0. 结论先行

用户 2026-12-05 裁决：

| 裁决             | 内容                                                                                 |
| -------------- | ---------------------------------------------------------------------------------- |
| **媒体优先下发前端**   | 上游 model 生成的媒体字节优先到浏览器：b64 直接透传，签名 URL 明文下发/307 直签后前端 fetch，写入浏览器本地缓存；服务端零字节        |
| **服务端只留字段信息**  | 默认态服务端保存媒体的指针/元信息（`resourceId`/`storageKey`/尺寸/hash），不保存字节；画布字段化真相源（R1–R4）继续按原计划落地 |
| **云同步 opt-in** | 服务端/OSS 是否保存字节副本取决于用户是否开启"同步到云端"；**只有开启同步的媒体才计入用户服务端存储配额**                         |
| **隐身目标降级**     | "常规查看（前端持久化层）看不到上游域名"成立；"DevTools 网络面板完全看不到"不成立，不作验收标准                             |
| **上游域名只暴露一次**  | 前端最终只看到"取完后"的链接（本地 storage / 服务器 / 用户 OSS / 项目 CDN）；上游 model 明文 URL 只在摄取那次网络请求出现，不写画布/任务结果/持久化层 |
| **媒体服务模块标准化** | 作为 app 组合根之一纳入统一模块边界，梳理清与【项目 OSS / 用户 OSS / 项目 CDN / 上游 model URL】四类出口关系；复用 `assets` + `storage` 现成域，不新增大 service |
| **触点扫描 + 门面消费 + 架构首位** | 脚本盘点当前所有媒体触点；后续统一消费媒体模块门面、禁止各处自行写实现；在架构守卫里登记为首位保护对象（绕过门面即 CI 失败），沿用 `capability-facade` 既有机制（§2.6） |
| **Wails 不纳入**  | 防误删的"落盘到用户文件夹"方案本次只作为浏览器能力评估，桌面壳另案                                                 |

**三道卡点决定方案能否跑通**：CORS（上游放行跨源 fetch）、鉴权 header（同域渠道需带渠道凭据）、TTL（上游链接过期 + 本地缓存被清 = 永久丢失）。

---

## 1. 现状证据（当前工作树，逐项带位置）

### 1.1 服务端仍是字节托管方，不是"只留字段"

- 上传：`resource_store.go:331-342` 默认落 `CANVAS_BACKEND_DATA_DIR/resources/users/<user>/<kind>/YYYY/MM/DD/<id><ext>`；OSS 开启后写远端对象，Resource 只存 provider/bucket/objectKey（`resource_generated.go:25-28`）。
- 生成：`task_media_storage.go:157-267` 服务端下载上游字节 → 写 Resource/对象存储 → 结果改写成 `/api/resources/...`；`resource_generated.go:61-130`。
- 分发：`assets/access.go:14,27-31` DeliveryMode 只有 `cdn/origin/platform-local/platform-proxy` **四档，无 client**；前端合同同（`web/src/services/api/resources.ts:114-129`）。
- 直传：无 presigned PUT/POST（`resource_upload_session.go:133-320`），上传/生成字节全过服务端。

### 1.2 上游域名现在已经泄漏到前端（加密方案要堵的洞）

- `provider_image.go:547-554`：`b64_jstson` →ts `data:image/png;base64,...`；`url` → 直接塞进 `dataUrl` 字段（**含上游域名**）。
- `resource_generated.go:73-77,132-139`：只识别 `data:` 前缀，不下载 → 上游 URL 原样保留。
- `task_output.go:37-39,128-153`：`http(s)` URL 提成 `previewUrl` 回前端。
- canonical tool message 无 URL 脱敏表（`cloud_agent_tool_receipt.go:121-134,353-389`）。

### 1.3 鉴权形态（决定加密载荷必须带什么）

- `task_media_storage.go:192-195`：`sameProviderOrigin` 时 `applyProviderAuth(req, config)` 注入渠道 API Key + `ApplyOutboundHeaders(req, config.Headers)` 注入自定义头。
- 含义：同域渠道媒体靠 **header 鉴权**，不是 URL 里的 token。加密载荷只含 URL 不够，必须 `{url, headers, expiresAt}` 整体——但渠道 Key 进浏览器内存是重大安全降级，见 §3.2。

### 1.4 浏览器缓存能力（现成的注入点）

- `web/src/services/resource-blob-cache.ts:16-17`：`yingce/resource_blobs` + `resource_blob_meta` 两个 IndexedDB store。
- `:92-96` `primeResourceBlobCache(storageKey, blob)`：已有"外部注入 blob → 写 session + objectURL + 入 persist 队列"的能力，**正是本方案的接线点**。
- `:117-135` `getOrDownloadResourceBlob` / `downloadResourceBlob`：当前下载源是服务端 `getResourceBlob`，TTL 重建依赖服务端字节（`user-data-sync-media.ts:154-164`）。
- 缺口：**无 `navigator.storage.persist()`、无 Cache Storage/OPFS**；有 LRU + `MAX_CACHE_BYTES`/`cacheBudget` 限额（`:27-30,150-191,295-305`）。

### 1.5 本地"落盘到用户文件夹"能力（本次只评估，不实施桌面壳）

- 无 File System Access API（`showSaveFilePicker/showDirectoryPicker/createWritable` 全 web/src 零命中）。
- `:25-51` `browser-download.ts`：`<a download>` 已实现，只能进浏览器默认下载目录，跨域下载会失效（`:47-49`）。
- `workspace` 是页面/后端概念（`workspace-page.tsx:11-15`、`agent-workspace.ts:3-10`），不是本地文件夹。

### 1.6 存储与签名现状

- 双模式：本地磁盘默认 + 可配阿里云 OSS / 腾讯云 COS / 七牛 / S3 兼容（可接 MinIO）/ 火山 TOS；有 `aws-sdk-go` S3 SDK，**无 minio-go**（`go.mod:6,14,16-17`、`storage/s3.go:55-84`）。配置在 DB（`resource_oss.go:21-40`）。
- 签名：私有文件登录+归属（`resource_file.go:8-24`）；公开 capability URL HMAC-SHA256 默认 4h（`resource_access.go:29-47`）；云对象各有预签名。
- 洞：URL 是 bearer token 不绑 session/IP；**public CDN 模式 `ExpiresAt=nil` 且无 Referer 防盗链**（`storage/delivery.go:18-35`、`objects.go:640-653`）。
- 配额：`UserStoredFileBytes` 按 `resources.user_id` 统计 `status=ready`、按 `(provider,endpoint,bucket,object_key)` 去重取 MAX(size)（`repository_storage_resources.go:126-141`）；无 `storage_owner` 字段。

### 1.7 字段化真相源：裁决已定、代码未落地

- 无 `canvas_fields`/`canvas_entities` model 或 migration；`CurrentSchemaVersion=114`（`migrations_zzzzzzz_replay_mutation.go:10,14-16`）；`payload_json` 列仍在（`models_project.go:400-405`）。
- `commands/service.go:81` 整份反序列化、`:645` 整份 canonical 回写（`canvas_commands.go:205-206`）；`Receipt` 有 `Changes` 无 `Inverse`（`contracts.go:33-47`）。
- 三处整份写仍在：`cloud_agent_media.go:465`、`cloud_agent_undo.go:80-88`、`canvas_bridge.go:308`；写后全量 GET `user-data-sync.ts:1782`。
- 媒体引用仍是 `nodes[].metadata` 内字段（`assets/references.go:173-188`、`canvas_media_projection.go:3-15`），未独立成字段行。
- **结论**：画布字段化是独立的施工线，媒体本地优先不能等它落地；但两者方向一致（都是"服务端留信息不留字节"）。

---

## 2. 目标架构：两态模型

### 2.1 默认态（本地优先）

```
上游 model 返回
  ├─ b64_json → 字节在响应体内 → 服务端透传前端 → 前端解码写 IDB（无 CORS 问题）
  ├─ url + ACAO 放行 → 明文 URL 随结果下发（或后端 307 Location）→ 前端 fetch 上游字节 → primeResourceBlobCache() 写 IDB → 渲染读 blob
  └─ url 但无 ACAO / 同域渠道需 header 鉴权 → 服务端下载入库（现有 task_media_storage）→ assets 签我方 CDN/源站 307 → 浏览器直连
服务端：默认态只存字段/指针（resourceId, storageKey, size, hash, mime）；直取场景连 URL 都不落库
不占用户服务端配额
```

**关键澄清（用户 2026-12-05 追问收敛）**：
- "反向代理"是字节过后端转发，恰是要避免的；要的是**直签 + 307**（`resource_delivery.go:51-58` 已实现：只回 Location、不回字节），后端只做鉴权决策。
- 但现有 307 只覆盖【分发】阶段（我方资源→浏览器），**不覆盖【生成入库】阶段**（上游→我方仍 `task_media_storage.go:157-267` 服务端下载）。分支逻辑把直签前移到生成阶段，才让服务端生成时也零字节。
- 换语言绕不过 CORS：WASM Go 的 `net/http` 底层仍是 `syscall/js → fetch`，TS 编译成 JS 也走浏览器网络栈；浏览器标签页内没有第二条网络出口。CORS 只由上游 ACAO 决定，`curl -I` 可实测。

### 2.2 opt-in 云同步态

```
用户在某个 scope 上开启"同步到云端"（scope 粒度见 §2.2.1）
  → 前端把该 scope 下已缓存的媒体字节补传到服务端/OSS（走上传配额预留）
  → 服务端存字节副本，计入 UserStoredFileBytes
  → 画布分享/跨设备/TTL 后重建恢复可用
关闭同步：停止补传，已同步字节保留占配额，UI 明示，删除走显式操作（§5 裁决 4）
```

#### 2.2.1 同步开关的 scope 模型（用户裁决，对标 agent scope）

粒度**不另造一套**，直接复用 agent 已有的 `AgentBusinessScope = {type, id}` 模型（`web/src/sdk/agent/contract.ts:3-6`）：

| scope | 形态 | 媒体同步语义 | 对标 agent |
| --- | --- | --- | --- |
| 项目级 | `{type:"project", id:<projectId>}` | 项目下所有 canvas 默认继承"同步到云端" | 对标业务 scope（如 drama） |
| canvas 级 | `{type:"canvas", id:<canvasId>}` | 覆盖项目默认，单个画布可开/关 | `AgentCanvasScope`（`contract.ts:5`），`client.ts` 已有 `canvasId` 与 `scope.id` 一致性校验 |
| 单文件级 | `{type:"resource", id:<resourceId>}` | 单次"手动存到云端"，只对这一份媒体生效，不改 scope 默认 | 对标"用户单次指定" |

- **优先级**：单文件 > canvas > 项目；未显式指定则继承上层。三层都落成一个 `MediaSyncScope`，判定函数 `resolveSyncPolicy(scope, resourceId) → sync|local`，纯函数可单测。
- **一致性校验**：沿用 `client.ts` 的 scope 冲突判据——请求带 `canvasId` 时 scope 必须是 `{type:"canvas", id:canvasId}` 或其项目祖先，防止跨画布误开同步。
- **不做的**：用户级全局开关（太粗）、把 scope 塞进 `StorageLocation.Scope`（那只能是 `platform/user`，见 §2.7.4 缺口 2）。

### 2.3 关键收益

- 服务端带宽/磁盘：默认态不再下载/保存生成字节，降压分析 §3 的"产物服务端下载入库"一条消失。
- 用户隐私：上游域名不入任何持久化层，前端代码/本地库里查不到。
- 配额语义：只有真正占用服务端空间的媒体才扣配额，符合用户直觉。

---

## 2.5 统一媒体模块边界（复合根之一）

用户裁决：多媒体相关服务作为 app 组合根之一，模块化标准化，梳理清与四类出口的关系。**不新增包罗万象的大 service**——项目已有三个现成归属点，缺的是把它们串成单一决策入口。

### 现成归属点（取证）

| 归属点 | 已负责 | 本设计要补的 |
| --- | --- | --- |
| `assets` 域（`access.go`、`references.go`） | 资源身份、访问合同、变体解析、`ResolveAccess` 分发策略、DeliveryMode 四档 | 摄取决策不在这里——它在产物还没成为 Resource 之前 |
| `storage` 包（`objects.go`、`s3.go`、`delivery.go`） | local/OSS/CDN 的 Put/OpenRange/Delete、源站/CDN 签名 | 已够用，不动 |
| `app` 层散落代码（`provider_*`、`task_media_*`、`resource_generated.go`、`media_transport.go`） | 生成产物下载入库、URL→dataUrl 改写、参考素材 transport | **摄取决策目前散在这里**，要收口成模块 |
| `StorageLocation(scope, ownerId, provider)`（`models_platform.go:134-145`） | 已能表达 user/system 两类 OSS + local | 够用，直接复用表达四类出口 |

### 四类出口关系（唯一决策入口要回答的问题）

| 出口 | 判定/配置 | 谁签 URL | 字节过后端 |
| --- | --- | --- | --- |
| 浏览器 storage（IDB） | 默认态直取成功 | 无（前端 fetch 上游） | ❌ 不过 |
| 用户 OSS | `activeResourceOSSSetting` 用户优先（`resource_oss.go:21-40`）；`scope=user` | `storage.SignCDNURL` / `SignedOriginObjectURL` | ❌ 不过（307） |
| 项目 OSS | 用户未配时 system 兜底；`scope=system` | 同上 | ❌ 不过（307） |
| 项目 CDN / 本地磁盘 | `CDNEnabled` / `provider=local`（`access.go:156-181`） | CDN 签名 / platform-local | CDN 不过；local 过 |

### 模块职责（建议形态）

```
新增 backend/internal/assets/ingest.go（归属 assets 域，不新建顶层包）
  type MediaCandidate struct { Bytes []byte; UpstreamURL string; Mime string; ... }
  type IngestDecision struct { Mode: direct | store; ... }
  Decide(candidate, policy, now) → 直取 or 入库（纯函数，可单测）
    - b64 / ACAO 放行的签名 URL / 无 header 鉴权 → direct
    - 同域渠道需 Key / 无 ACAO / 私有源站 → store
  DirectPlan：产出明文 URL + TTL（不写持久化）
  StorePlan：委托现有 task_media_storage + storage 适配器

组合根 wiring：
  provider_* / task_media_* 不再各自判断，统一调 assets.Decide
  app 只注入能力（OSS 配置读取、HTTP fetch、密钥），域包不 import app
```

### 依赖方向守卫

纳入 `capability-facade-guard-and-module-discovery.md` 的能力消费表：`provider_*`/`task_media_*` 必须经摄取模块，禁止散落 `if sameProviderOrigin` / `if url` 分支；`assets`/`storage` 不得反向 import `app/service`（沿用 `resource-delivery-architecture.md:70` 既有边界）。

---

## 2.6 媒体触点扫描、门面消费与架构首位

用户 2026-12-05 追加裁决：① 用脚本扫描当前所有涉及媒体的代码，形成触点清单；② 后续统一消费媒体模块门面，禁止各处自行写媒体实现；③ 给媒体模块加"架构首位"。三条均沿用 `capability-facade-guard-and-module-discovery.md` 的现成机制，**不另起一套 codegraph 查询或新守卫体系**。

### 2.6.1 扫描盘点（脚本，只盘点不门禁）

- 复用 `internal/architecture` 包（Go AST 事实源），新增只读报告命令 `backend/cmd/media-boundary-audit`，输出 `能力 / 符号 / 文件 / 行号 / 是否已入 baseline` 的 CSV/JSON——对齐 `capability-facade-guard-and-module-discovery.md:107-109` 的 `capability-boundary-audit`。只用于"造规则前盘点"和"迁移进度跟踪"，**不进 CI 门禁**；脚本与守卫共用一套 AST 事实源，口径不漂移。
- 当前工作树粗扫（2026-12-05，用于发现，非门禁判定）：

| 触点类别 | 关键符号 | 当前分布（生产代码） | 归属判断 |
| --- | --- | --- | --- |
| 摄取/下载 | `downloadRemoteResource` / `persistGeneratedMediaResult` / `sameProviderOrigin` / `applyProviderAuth` | `provider_http_client.go`(6)、`resource_generated.go`(5)、`task_media_storage.go`(3)、`provider_task_recovery.go`(3)、`provider_protocol_auth.go`(1)、`resource_store.go`(1)、`task_worker.go`(1) | **散落，要收口**到 `assets.Decide` |
| URL→dataUrl 改写 | `dataUrl` / `previewUrl` / `b64_json` / `imageDataURLs` | `provider_image.go`(13)、`provider_video.go`(5)、`resource_generated.go`(4) 及 `canvas_emotion_output`/`cloud_agent_asset_binding`/`provider_audio`/`task_output` 等 20+ 文件 | **最散的一类**，P0 先堵明文泄漏 |
| 签名/分发 | `ResolveAccess` / `SignedOriginObjectURL` / `SignCDNURL` / `DeliveryCDN` | `assets/access.go`(10)、`storage/objects.go`(5)、`app/resource_access.go`(2)、`handler/resource_delivery.go`(1)、`storage/delivery.go`(1) | **合法属主层**，不算散落；不得再新增旁路 |
| 前端媒体缓存 | `primeResourceBlobCache` / `getResourceBlob` / `downloadResourceBlob` | `resource-blob-cache.ts`(5)、`image-storage.ts`(3)、`file-storage.ts`(3)、`user-data-sync-media.ts`(2)、`canvas-media-download.ts`(2)、`long-reference-media.ts`(2) 等 | 收敛到 `primeResourceBlobCache` 单一注入点 |

- 扫描信号沿用 `capability-facade-guard-and-module-discovery.md` §5：S1 跨层触点密度、S3 跨包相同函数体、S4 领域词无属主。媒体专属信号 = "生成/上传产物出现 `http(s)` URL 或 `dataUrl` 改写" + "app 层出现 `sameProviderOrigin`/`applyProviderAuth` 分支"。

### 2.6.2 统一消费门面（capability registry）

在 `internal/architecture` 新增 media 能力消费表，禁止直调散落实现，必须经媒体模块门面（对齐 `capability-facade-guard-and-module-discovery.md:42-105`）：

| 能力 | 禁止的散落实现 | 目标门面 | 存量处置 |
| --- | --- | --- | --- |
| `media.ingest` | `provider_*`/`task_media_*` 内自行 `downloadRemoteResource` / `applyProviderAuth` / `sameProviderOrigin` 分支 | `assets.Decide` + `DirectPlan`/`StorePlan`（§2.5） | baseline 冻结，只减不增 |
| `media.deliver` | app 内自行拼 CDN/源站签名 URL、自行改写到 `dataUrl` | `assets.ResolveAccess` + `handler/resource_delivery.go:51-58` 的 307 | 现有 `assets`/`storage`/`handler` 是合法属主，不冻结 |
| `media.cache`（前端） | 各页面自行 fetch 上游 / 自行操作媒体 blob store | `web/src/services/resource-blob-cache.ts` 的 `primeResourceBlobCache` | eslint `no-restricted-imports` / `no-restricted-syntax` 按子项目（`capability-facade...:111`） |

- 检测形态：`ast.Inspect` 匹配 `ast.SelectorExpr` 的接收者约定 + 符号名，ID 用"文件 + 能力 + 符号"而非行号（`:79-95`），避免每次改代码重排 baseline。
- 分三类处置（`:101-105`）：越层 import / 新包未分类 / model 写 → 不可 baseline；media 能力消费 → 可冻结只减不增；画布写出口 → 零容忍。

### 2.6.3 架构首位（登记 + 守卫 + CI）

"架构首位"= 在架构守卫体系里给媒体模块正式身份与最高优先级保护，让"自行写实现"变成 CI 会失败的架构违规：

1. **包角色登记**：`assets`/`storage` 已在 `package_roles.go:9,19` 登记为 `domain`；摄取逻辑落在 `assets` 子包，**不新增顶层包**。若未来独立成 `internal/media` 顶层包，必须先在 `package_roles.go` 登记角色，否则 `package_classification` 规则直接失败（`:23-37`）。
2. **能力消费规则**：`capabilityRules` 登记上表 media 能力，绕过门面的调用点即 finding；存量 baseline 冻结逐步下调（如 20→10→0），改善后不允许回涨（`check.go:180-213`）。
3. **CI 生效**：随 `.github/workflows/quality.yml` 的 `backend-rest` 分区，`TestWorkspaceArchitecture` 自动执行新增规则；新增散落实现即失败（`capability-facade...:38`）。前端 eslint 规则按子项目单独跑。
4. **先接线再开规则**：守卫不能替代接线——参照 `generation.NewEngine` 零生产调用的教训（`:11,121`），先让 `assets.Decide` 接进组合根，再开零容忍规则；否则守卫无法强制消费一个不存在的入口。

---

## 2.7 与存储 / OSS / CDN 的低耦合互相消费（两路只读调研，2026-12-05）

用户追加要求：媒体分发模块与现有存储、OSS/CDN 要"低耦合互相消费"。两路子 agent 当前工作树取证，结论如下。

### 2.7.1 依赖方向：单向链，无回环

```
业务模块（provider_*/task_*/画布/短片）
  → assets 媒体门面（Decide / ResolveDelivery，纯决策）
  → app 组合根注入的窄能力接口（StoreCapability / DeliveryCapability）
  → storage 包函数 + app 存储入口（storeResourceWithWriter）
  → local 盘 / 用户 OSS / 平台 OSS / CDN
```

**反向依赖为零**：`storage` 不 import `assets`，`assets` 不 import `app/service`（沿用 §2.5 守卫）。所谓"互相消费"不是双向 import，而是两层消费同一份 `Resource` + `StorageLocation` 事实：
- **向下**：媒体模块把字节的"存 / 取 / 签"委托给存储层；
- **向上**：opt-in 同步把字节回传，走既有上传入口，存储层不需要知道媒体模块存在；媒体模块只在决策层标记 `mirrorToServer`。

### 2.7.2 现成能力支撑度（合并两路取证）

| 能力 | 现有实现（证据） | 支撑度 | 媒体门面怎么用 |
| --- | --- | --- | --- |
| 选 OSS / 位置 | `activeResourceOSSSetting`（`resource_oss.go:21-40`）+ `StorageLocation{Scope,OwnerID,Provider,LocationDigest}`（`models_platform.go:131-145`） | 部分：`scope` 实际只有 `platform/user`，无项目级、无同步开关 | `Decide` 读它判出口；同步开关作为新维度附加，不改 scope 枚举 |
| 写字节 | `storeResourceWithWriter`（`resource_store.go:287,300,410`）+ `taskMediaObjectWriter`（`task_media_storage.go:340,379`） | **已实现**：共同入口，两个 writer | `StoreCapability.Put` 由 app 适配到该入口，不动 storage |
| OpenRange | `GetOriginObjectRange`（`storage/objects.go:121-133`） | 已实现 | `DeliveryCapability.OpenRange`，供 `platform-local/proxy` 兜底 |
| 签 URL | `SignCDNURL`/`SignedOrigin*`（`storage/delivery.go:25-35`、`objects.go:203-259`）+ `ResolveAccess`（`assets/access.go:94-195`） | 已实现：**只签我方对象，不签上游** | `ResolveDelivery` 直接复用；上游直取是新增分支，不碰这套 |
| Delete | 厂商 Delete（`storage/objects.go:721-775`、`s3.go:185-199`）+ app wrapper（`storage_location.go:285-296`） | 部分：storage 无统一 Delete / local | 能力接口先只暴露 app wrapper，避免改 storage |
| 配额 / 生命周期 | `UserStoredFileBytes`（`repository_storage_resources.go:126-141`）+ `ResourceDeletionJob` Outbox（`resource_delete.go:180-207`） | 部分：不区分落字节 / 仅指针 | 必须加字段 + SQL 过滤 + 删除 job 判定（§2.7.3） |
| presigned PUT / Head / List | 无 | **完全没有** | P4 再做；当前 opt-in 回传仍走服务端上传口 |

### 2.7.3 低耦合的三个具体手法

1. **窄能力接口 + 组合根注入（不 import）**：在 `assets` 定义 `StoreCapability{Put/OpenRange/Sign}`（签名复用现有 storage 类型），app 组合根写适配器把 `storeResourceWithWriter` / `SignCDNURL` 等现有函数合成实现注入。`assets` 只认接口、不认 OSS SDK；`storage` 只做字节、不认媒体决策——换 OSS 厂商不影响媒体模块。
2. **决策纯函数化**：`assets.Decide(candidate, policy, now)` 返回 `DirectPlan | StorePlan`，无 I/O、不 import app，可单测、可被 §2.6.3 架构守卫约束；执行副作用全在 app 组合根。
3. **回传复用既有上传口**：opt-in 云同步不是新链路——前端把字节 POST 到既有上传端点，落 `storeResourceWithWriter`，复用配额预留 / 删除 / 签名全套。媒体模块只在 `Resource` 上记 `ingest_mode=direct+mirror`，不新增存储写路径。

### 2.7.4 必须先补的三个缺口

1. **"是否落字节"字段**：`Resource` 加 `stored_bytes`/`ingest_mode` 类字段（`models_project.go:31-65`）→ 配额 SQL 加过滤（`repository_storage_resources.go:126-141`）→ reserve/commit（`upload_quota.go:118-147`、`task_storage_admission.go:23-89`）→ 删除 job 只为真落字节的建（`resource_delete.go:180-207`）。**不加这个字段，"默认态不占服务端配额"无法成立**——现有配额把所有 `status=ready` 的 Resource 都计入。
2. **CDN 无项目级配置**：`DeliverySettings` 只在平台 / 用户两级（`storage/delivery.go:12-16`、`settings.go:243-288`），`StorageLocation.Scope` 只有 `platform/user`。用户要的"项目级同步开关"须作为新维度加，不能塞进现有 scope 枚举。
3. **分发层已有能力不要重写**：`ResolveAccess` 九步判定链（`assets/access.go:96-182`）、307 直签（`handler/resource_delivery.go:51-58`）、各家签名（`storage/delivery.go:25-35`）都已实现。媒体门面 deliver 侧应"包一层"而非"另写一套"——这正是 §2.6.2 `media.deliver` 只冻结 app 旁路、不冻结 `assets`/`storage`/`handler` 属主层的原因。

### 2.7.5 "上游域名只暴露一次"的五个收敛点

| 位置 | 现状 | 收敛到 |
| --- | --- | --- |
| `provider_image.go:538-555` | `url` 塞进 `dataUrl` | 产出 `MediaCandidate`，不再写明文 |
| `resource_generated.go:61-130` | 只认 `data:` 前缀 | 调 `assets.Decide` |
| `task_output.go:128-152,284-320` | `http(s)` 提成 `previewUrl` | 门面改写成我方 descriptor / 307 地址 |
| `task_media_storage.go:189-195` | `sameProviderOrigin` 分支 | 移入 `assets` 门面 |
| 前端 `resources.ts:503-553,603-616` + `resource-blob-cache.ts:92-99` | 消费明文 URL | 消费 descriptor + prime IDB |

**一句话定性**：存储 / OSS / CDN 是"能力层"，媒体模块是"决策层"；两者通过窄接口单向连接、共享 `Resource` + `StorageLocation` 事实，不形成双向 import；opt-in 回传复用既有上传入口而非新链路。

---

## 3. 三道卡点的处理

### 3.1 CORS

- **b64_json 类**：无 CORS 问题（字节在响应体内），优先走这条。
- **URL 类**：需实测上游。OpenAI 图片 URL 多为 Azure blob SAS，默认不带 `Access-Control-Allow-Origin`，跨源 fetch 大概率失败。
- 处理：摄取模块 `Decide` 时探测/记录 ACAO，不可直取则直接走 store 分支（服务端下载入库）；前端 fetch 偶发失败时——默认态提示手动下载，云同步态回落服务端代理。

### 3.2 鉴权 header

- 同域渠道（`sameProviderOrigin`）需渠道 Key，不能下发浏览器（安全降级）。
- 处理：**同域渠道强制走云同步态的服务端代理**，不纳入本地优先直取；只有 URL 自带签名（token 在 query）的上游才允许加密下发直取。
- 加密载荷：`{url, expiresAt, nonce}`（**不含 header**）；服务端密钥 AES-GCM，前端 Web Crypto 解密（`settings.go:362-414` 有服务端 AES-GCM 可参照；前端 `local-runtime-session.ts:270-273` 有 Web Crypto 基础）。

### 3.3 TTL 与重建

- 上游 URL 24h 过期；本地 IDB 被管家清理 → 默认态永久丢失。
- **裁决：服务端 24h 可回收缓冲，且仅作失败兜底、非默认经过**（§5 裁决 3）。正常路径字节直取不过服务端；只有前端 fetch 失败/离线时服务端缓冲顶上。缓冲不计配额、到期自动删——不算违反本地优先。

---

## 4. 落地顺序（建议分阶段）

| 阶段                 | 动作                                                               | 验证                                                    |
| ------------------ | ---------------------------------------------------------------- | ----------------------------------------------------- |
| P0 堵洞              | 改 `provider_image.go:547-554` 的 `url` 分支：不再明文塞 `dataUrl`；生成时加密下发 | 前端 API 响应无明文上游 URL；`task_output.go` 无 `previewUrl` 泄漏 |
| P1 本地优先主链          | 加密载荷协议 + 前端解密 fetch + `primeResourceBlobCache` 接线；b64 类直通        | 和服务端解耦后媒体仍能在浏览器落缓存并渲染；DevTools 外查看不到域名                |
| P2 云同步 opt-in      | `MediaSyncScope` 三层开关（§2.2.1）+ 开启补传 + 配额接入（`upload_quota.go:118-186`）+ `stored_bytes` 字段（§2.7.4） | 关闭时服务端零字节/零配额；开启后字节入 OSS 且扣配额；scope 优先级正确         |
| P3 签名收紧            | 修 `public CDN ExpiresAt=nil` + 加 Referer 校验/绑 session            | 公开 URL 不再永久有效                                         |
| P4（可选）presigned 直传 | 云同步态下前端直传 OSS，字节不二次过服务端                                          | 上传链路服务端零字节中转                                          |

**前置与守卫阶段（配合 §2.6，不改动上表编号）**：
- **S0 触点盘点**（先于 P0）：新增 `backend/cmd/media-boundary-audit` 只读报表，跑出 §2.6.1 四类触点表；冻结 `media.ingest` 存量为 baseline。脚本不进门禁。
- **S1 门面接线 + 守卫**（门面进组合根后，先于开零容忍规则）：`assets.Decide` 接进组合根 → 在 `capabilityRules` 登记 media 能力 → CI 冻结存量。验收：负例测试证明绕过门面即失败、baseline 只减不增（沿用 `capability-facade...:149-157` 的分期纪律）。

**不做的**：Wails 桌面壳（另案）；前端完全隐藏上游域名（DevTools 层不可达）；服务端默认保存所有媒体字节（违背裁决）。

---

## 5. 四项开关语义（用户 2026-12-05 已裁决）

| # | 问题 | 裁决 | 衍生设计 |
| --- | --- | --- | --- |
| 1 | 开关粒度 | **项目级 + canvas 级两层 scope + 单文件独立指定**（对标 agent scope），不做用户级全局 | §2.2.1 的 `MediaSyncScope` 三层模型与优先级 |
| 2 | 开启时补传 | **补传**——开启即把该 scope 下本地已有媒体批量上传，避免"以为同步了其实没有" | 补传带确认 + 配额预估；配额不足只补放得下的、其余标记失败 |
| 3 | TTL 缓冲兜底 | **做成失败兜底，非默认经过**——正常路径字节直取不过服务端；仅前端 fetch 失败/离线时服务端 24h 缓冲顶上 | §3.3；缓冲不计配额、到期自动删 |
| 4 | 关闭同步后字节 | **保留 + UI 明示占空间，删除走显式操作** | 关同步 = 停止新增，不隐式销毁；"清理此项目云端副本"按钮显式释放 |

**贯穿原则**：开关状态不能说谎（补传保证名实相符）；关闭不是销毁（保留 + 显式删除）；默认态零字节（TTL 只兜底不默认经过）。

---

## 6. 边界声明

- 本设计是裁决 + 取证 + 分阶段建议，**未改生产代码、未提交、未 push**。
- 字段行真相源（R1–R4）代码未落地，本设计的媒体路径不依赖它，但长期应收敛到同一"服务端留信息不留字节"原则。
- 所有"当前状态"结论来自 2026-12-05 工作树实测；上游 CORS 行为需实际联调验证，文档不臆断。
- §2.6 的扫描报表/守卫规则均为**设计要求，尚未实现**：`media-boundary-audit` 命令与 `capabilityRules` 的 media 条目都要等 `assets.Decide` 门面接进组合根后再开；先守卫后接线会挡住不存在的入口（§2.6.3 第 4 条）。
- §2.6 不新增守卫体系、不引入 codegraph / `go/packages` 门禁；能力消费表与 baseline 全部复用 `internal/architecture` + `capability-facade-guard-and-module-discovery.md` 既有机制。
