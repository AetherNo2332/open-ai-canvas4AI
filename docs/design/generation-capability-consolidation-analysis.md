# `ModelCapabilityConfig` 并入 `internal/generation` 的可行性与历史取证

> 日期：2026-12-05（只读分析，未改生产代码、未 git add/commit/push）
> 范围：`backend/internal/app/model_capability*.go`、`backend/internal/generation/*`、`backend/internal/model/*`、相关 git 历史与 4AI 本地仓库 `F:/Trae projects/open-ai-canvas4AI`。
> 未触碰并发 session 的 `docs/design/local-first-agent-product-plan.md` 与 `docs/design/task-module-independence-assessment.md`。

## 0. 结论先行

1. **应当合并双真相；建议落在 `internal/generation` 包内（拆成 `capability_*.go` 文件组），不新建顶层 `internal/modelcapability`。** 理由：`generation.Config.CapabilityConfig` 已是生成域预留字段（`backend/internal/generation/types.go:83`）；`app` 已把协议注册表、终态错误等能力型基础设施委托给 `generation`（`backend/internal/app/generation_registry_bridge.go:10`、`backend/internal/app/provider_protocol_result.go:189`）；`generation` 已登记为 domain（`backend/internal/architecture/package_roles.go:12`），子文件组不增加包分类。先前侦察文档建议的 `internal/modelcapability` 仍是语义更纯的候选，但在“fresh cutover、无兼容层、少一层桥接”的约束下，复用已存在的 `generation` 更省一层，且 4AI 侧没有更体系化的能力域包可取。
2. **用户假设只成立一半。** “这是未接线遗留”成立：两份同名类型在 `7ce967df0` 同一次提交里出生，`generation.NewEngine` 至今只在测试里出现，生产组合根从未调用。“4AI 上游演进后 merge 吞掉接线”不成立：`6a461bdfd` 对相关路径与第一父提交 `f540ad272`、第二父提交 `0a84450ad` 的 diff 都为空，三方 blob 相同；4AI 本地仓库同 commit / 当前 HEAD 仍是同一份双真相。
3. **真相源必须是 app 版超集。** `generation/types.go` 的 `ModelCapabilityConfig` 是字段子集，且生产零外部使用；`internal/model` 没有第三份 struct，只有 `CapabilityConfigJSON string` 与 `CapabilityConfig map[string]any`（`backend/internal/model/models_channel.go:68-70`），属于存储/传输形态，不能当能力规则真相。
4. **接入方式**：调用点全量迁移到 `generation.*`；`app` 只保留零逻辑类型别名以维持 `internal/service` 稳定导入面（不是第二执行路径）。校验输入改成类型化 DTO，`ValidateTaskCapability` 不再接受 `map[string]any` 作为导出 API。
5. **落地注意**：当前 `backend/internal/architecture` 测试已因两条无关存量失败（见 §6.5）；能力文件在 `baseline.json:111-119` 有 9 条债务，迁移会触发 stale-baseline，必须在同一提交删除或按 `baseline-moves.json` 一对一迁移，不能新增/扩额。

## 1. 类型真相

### 1.1 module path（以磁盘为准）

`backend/go.mod:1` 为：

```go
module yingce/backend
```

`infinite-canvas/backend` 只出现在历史测试导入里（`git show 713012ac1:backend/internal/generation/engine_test.go`）；模块名对齐提交为 `220797421 refactor(backend): 模块路径 - 对齐上游 yingce/backend 模块名与后端二进制名`。本文所有 import 以 `yingce/backend/...` 为准。

### 1.2 三处“能力类型”对照

| 位置 | 类型名 / 形态 | 规模 | 引用情况（生产） | 引用情况（测试） |
| --- | --- | --- | --- | --- |
| `backend/internal/app/model_capability.go:14` 等 6 文件 | `ModelCapabilityConfig` + `TextCapabilityConfig` / `ImageCapabilityConfig` / `VideoCapabilityConfig` 及嵌套类型 | 6 文件 **2190 行**（`model_capability.go` 584、`_defaults.go` 234、`_validate.go` 1177、`_options.go` 50、`_screen_spec.go` 116、`_kemei.go` 29）；另有同前缀 `_argument.go` 67、`_custom_task.go` 40 行 | `ModelCapabilityConfig` 17 个 app 文件 + `service/aliases_types.go:216` 共 **36 次**；嵌套三类 16 个 app 文件 + `service/aliases_types.go` 共 **79 次**；校验函数命中 28 个 Go 生产文件 | `ModelCapabilityConfig` 17 文件 **31 次**；嵌套三类 16 文件 **49 次**；校验相关测试约 65 文件 |
| `backend/internal/generation/types.go:148` | 同名 `ModelCapabilityConfig` + 同名四类嵌套类型 | 1 文件 312 行；能力段约 102 行 | 仅在 `types.go` 内自引用（3 次类型名、8 次嵌套类型名）；`generation.ModelCapabilityConfig` / `generation.NewEngine` 生产引用 **0** | `generation.NewEngine` 仅 `backend/internal/generation/engine_test.go:10` |
| `backend/internal/model/models_channel.go:68-70` | `ChannelModel.CapabilityConfigJSON string`、`CapabilityConfig map[string]any` | 无 `type ... struct` | 持久化 JSON 与临时非类型化载荷；由 app 解码成 app 版 struct | 间接通过 app 测试覆盖 |

结论：**不是别名关系，是重复定义；app 版是超集，generation 版是未消费的子集；model 包是未类型化的存储形态。**

### 1.3 字段差异（app 超集 → generation 子集）

| 类型 | app 版字段（`backend/internal/app/model_capability.go`） | generation 版字段（`backend/internal/generation/types.go`） | 差异 |
| --- | --- | --- | --- |
| `ModelCapabilityConfig` | `MediaTransport`, `Version`, `Text`, `Image`, `Video`（`:14-20`） | `Version`, `Text`, `Image`, `Video`（`:148-153`） | generation 缺 `MediaTransport` |
| `TextCapabilityConfig` | `ToolCallingSupported`, `VisionSupported`, `VisionMaxBatchImages`, `VisionMaxBatchCost`, `StrictTools`, `Streaming`, `ContextWindowTokens`, `MaxOutputTokens`, `References`, `Thinking`（`:22-44`） | `References`（`:155-157`） | generation 缺 9 个字段；Agent 选模/识图/思考档位全丢 |
| `TextReferenceConfig` | `PromptMaxChars`, `MaxImages`, `MaxImageBytes`, `MaxVideos`, `MaxVideoBytes`（`:46-52`） | 同（`:159-165`） | 一致 |
| `ImageCapabilityConfig` | `Parameters`, `References`, `Size`, `Resolution`, `ResolutionUsesQuality`, `TransparentBackground`, `ResponseFormat`, `OutputFormat`, `MaxOutputs`（`:54-67`） | 除 `Parameters` / `Resolution` / `ResolutionUsesQuality` 外相同（`:167-175`） | generation 缺插件参数合同与分辨率档 |
| `ImageReferenceConfig` | 5 字段（`:69-74`） | 同（`:177-182`） | 一致 |
| `ImageSizeConfig` | `Parameter`, `Values`, `Default`, `AllowCustom`, `Presets`, `DefaultTier`（`:76-83`） | 无 `DefaultTier`（`:184-190`） | app 多 `DefaultTier` |
| `ImageSizePreset` | 5 字段（`:85-91`） | 同（`:192-198`） | 一致 |
| `ImageQualityConfig` | `Supported`, `Values`, `Default`（`:93-97`） | 同（`:200-204`） | 一致 |
| `ParameterSupport` | `Supported`, `Default`（`:105-108`） | `Supported`（`:206-208`） | app 多 `Default` |
| `VideoCapabilityConfig` | 13 字段，含 `FixedScreenSpec`、`Processing`（`:110-126`） | 11 字段，无 `FixedScreenSpec` / `Processing`（`:210-222`） | generation 缺 AutoDL 固定规格与处理类模型 |
| `VideoReferenceConfig` | 10 字段，含 `MaxVideoDuration`, `MaxAudios`, `MaxAudioBytes`, `MaxAudioDuration`（`:154-165`） | 同（`:224-235`） | 一致 |
| `VideoDurationConfig` / `VideoBooleanConfig` | `:172-184` | `:237-249` | 一致 |

app 独有支撑类型：`ReferenceMediaTransport`、`TextThinkingConfig`、`ImageResolutionConfig`、`VideoProcessingConfig`、`VideoScreenSpecConfig`、`VideoBooleanConfig` 扩展语义等。若直接以 generation 子集替换，会丢字段、丢校验、丢 Agent 选模语义。

### 1.4 关键引用点

- 生产解码/归一化：`backend/internal/app/model_capability.go:186`, `:221`, `:225`；默认值 `:12`, `:155`；路由规格投影 `:397`；任务校验入口 `backend/internal/app/model_capability_validate.go:276`。
- 目录注入：`backend/internal/app/provider_catalog.go:391-408` 把 `providercatalog.Model.CapabilityConfig`（`json.RawMessage`，`backend/internal/providercatalog/catalog.go:92`）解码成 app 版配置。
- 外部稳定面：`backend/internal/service/aliases_types.go:216` 再导出类型；`backend/internal/service/aliases_funcs.go:13,21,24-25,45-46` 再导出函数；`cmd/migrate-channel-model-price-tiers/main.go:523` 等使用 `service.DecodeModelCapabilityConfig`。
- generation 已接线部分（非零）：`generation_registry_bridge.go:16-52` 委托注册表/白名单，`provider_protocol_result.go:189` 委托 `TerminalError`，`task_diagnostic.go:86` 使用 `generation.HTTPError`，`taskruntime/billing.go:129` 使用 `generation.TerminalError`。**未接线的是 Engine 与能力配置/校验**。

## 2. git 历史取证

| 核验项 | 命令（要点） | 结果 |
| --- | --- | --- |
| 首次出现 | `git log --oneline --all -- backend/internal/generation/types.go`；`git show --stat 7ce967df0 -- ...` | `7ce967df0 refactor(*): 平台架构 - 拆分后端领域模块并同步插件协议与模型能力` 同时新增 `generation/types.go` 312 行与 `app/model_capability.go` 1047 行。**双真相同源同日，不是 merge 冲突产物。** |
| merge 是否吞掉接线 | `git show --no-patch --format='%H%nparents: %P' 6a461bdfd`；`git diff <parent> 6a461bdfd -- <paths>` | `6a461bdfd` 父为 `f540ad272`（本地）与 `0a84450ad`（4AI 上游）；对 `backend/internal/generation` 与 6 个 app 能力文件的 diff **两次都为空**。 |
| blob 一致性 | `git rev-parse <commit>:<path>` | `generation/types.go` 在 p1/p2/merge 均为 `3a9a6950a3a36cb86cf260c45483edfac3b099fa`；`app/model_capability_validate.go` 均为 `b79308ce61dfa00ccaa328749c2daa3bc8f4028a`。 |
| 4AI 仓库对比 | `git -C F:/Trae projects/open-ai-canvas4AI log/show/rev-parse` | 4AI 本地仓库含同一 `6a461bdfd`；该提交与当前 HEAD `6771f51a6` 的 `generation/types.go` blob 同为 `3a9a6950...`。4AI 当前 `ModelCapabilityConfig` 双真相仍在，`NewEngine` 仍只在 `engine_test.go:10`。 |
| 是否曾接线 | `git log --all -p -S "generation.NewEngine" -- backend`；`git log --all -name-only ...`；`git log --all -S "generation.NewEngine" -- backend/internal/service backend/cmd backend/internal/app` | 所有命中文件只有 `backend/internal/generation/engine_test.go`（及一次 `registry_contract_test.go`），涉及 `7ce967df0`、`028c48bad`、`e62290e18`、`a8fca0fa8`、`713012ac1` 等；**service/cmd/app 零命中**。没有“曾接线后被删”的提交。 |
| 配置字段接线 | `git log --oneline --all -S "CapabilityConfig      *ModelCapabilityConfig" -- backend/internal/generation/types.go` | 只有 `7ce967df0` 及后续机械同步提交；字段从建立至今未被消费。 |

**判定**：`6a461bdfd` 没有碰这些路径；`4AI` 侧没有更体系化实现可“全取”。这是域包拆分时的**骨架先行、生产面未接线**遗留，不是 2026-12-04 merge 的回归。若一定要说“上游遗留”，只能说上游也保留了同一骨架，而非“merge 丢失”。

### 2.1 抽包当时到底做了什么（回应「门面是否收口失败」）

`git show --name-status 7ce967df0` 对该提交的实际动作：

| 动作 | 文件证据 | 是否收口 |
| --- | --- | --- |
| 能力实现从 service 层**平移**到 app 组合根 | `R098 backend/internal/service/model_capability.go → backend/internal/app/model_capability.go`（测试同理 R093） | ❌ 只换目录，从未进域包 |
| 新建 `generation/` 域包骨架 | `A generation/{deps,doc,engine,registry,types}.go` + `engine_test.go` | ❌ `types.go` 附带一份能力类型（字段子集），**零门面函数、零生产消费** |
| 协议注册表/白名单委托 | `A app/generation_registry_bridge.go` | ✅ 生产真实消费（`:16-52`） |

**精确结论**：不是「门面建了但没收口」——`generation` 包至今**没有任何能力配置/校验门面函数**（导出函数只有 `NewEngine`、协议适配器/注册表、`OfficialPluginPackageDir` 等；`Decode/Normalize/Validate/Defaults` 一个都没有）。当时只做了三件事中的两件半：实现从 `service` 平移到 `app`、generation 放了一份类型副本、顺带真正收口了注册表与终态错误。能力门面**从未被实现**，调用点**从未迁移**，「接线」的前提（有门面可接）当时就不存在。

这比「生产面未接线」更前置：是**骨架先行 + 类型副本 + 门面从未落地**。双真相由此而来——app 版是平移保留的活实现（超集），generation 版是从未消费的类型副本（子集）。

## 3. 并入设计

### 3.1 目标形态

保持顶层包不变，在 `backend/internal/generation/` 内拆文件（全部 `package generation`）：

| 文件 | 职责 | 预估行数 |
| --- | --- | --- |
| `capability_types.go` | 单一真相类型：app 超集 + `CapabilitySpec` / `InputConstraint` / `OptionConstraint` + 类型化 `TaskValidationInput` / `CatalogModel` / `CapabilityArgumentError` | ≤260 |
| `capability_defaults.go` | `DefaultModelCapabilityConfig*`、`DefaultImageCapabilityConfig`、Kemei 预设 | ≤240 |
| `capability_normalize.go` | `Decode*`、`Normalize*`、`CapabilitySpecFrom*`、旧配置投影 | ≤480 |
| `capability_validate_config.go` | profile 级校验：`validateText/Image/VideoCapabilityConfig`、`validateVideoDuration` | ≤420 |
| `capability_validate_task.go` | `ValidateTaskCapability` 门面 + text/video 任务校验 | ≤480 |
| `capability_image_size.go` | 图片尺寸/preset/tier 辅助（从 1177 行 validate 中拆出） | ≤420 |
| `capability_video_screen.go` | AutoDL 固定规格归一化与分辨率标签清洗 | ≤180 |
| `capability_ports.go` | 窄端口：`CapabilityCatalog`、`ScreenSpecResolver`、`ProtocolRegistryOption` | ≤120 |

约束映射：`AGENTS.md:64` 要求单文件 ≤600 行、函数 ≤120 行、圈复杂度 ≤20；当前超限函数（`baseline.json:111-119`）必须拆分，不能平移。`generation/doc.go:4` 与 `AGENTS.md:62` 禁止域包 import `internal/app` / `internal/service`，因此 app 私有 helper 不得被直接调用。

### 3.2 导出 API（generation 根包）

```go
// 类型：app 超集，json tag 保持不变
type ModelCapabilityConfig struct { /* MediaTransport, Version, Text, Image, Video */ }
type TextCapabilityConfig struct { /* 含 toolCalling/vision/strictTools/streaming/context/maxOutput/thinking */ }
type ImageCapabilityConfig struct { /* 含 Parameters/Resolution/ResolutionUsesQuality/DefaultTier */ }
type VideoCapabilityConfig struct { /* 含 FixedScreenSpec/Processing */ }
type CapabilitySpec struct { /* 现有 typed map 字段保持，不新增 map[string]any */ }

// 类型化任务校验输入：替代 map[string]any
type TaskValidationInput struct {
    Mode, Prompt          string
    Config                TaskProviderConfig
    ReferenceImages       []CapabilityMedia
    ReferenceVideos       []CapabilityMedia
    ReferenceAudios       []CapabilityMedia
    Mask                  *CapabilityMedia
    TextOptions           TextOptions
    Metadata              json.RawMessage // 不用 map[string]any
}

// 门面函数
func DecodeModelCapabilityConfig(raw string) (*ModelCapabilityConfig, error)
func DefaultModelCapabilityConfig(protocol string) *ModelCapabilityConfig
func DefaultModelCapabilityConfigForModel(protocol, modelName string) *ModelCapabilityConfig
func NormalizeModelCapabilityConfig(capability, protocol string, in *ModelCapabilityConfig, opts ...NormalizeOption) (*ModelCapabilityConfig, error)
func NormalizeModelCapabilityConfigForModel(capability, protocol, modelName string, in *ModelCapabilityConfig, opts ...NormalizeOption) (*ModelCapabilityConfig, error)
func CapabilitySpecFromModelCapabilityConfig(cfg *ModelCapabilityConfig, capability string) (CapabilitySpec, error)
func ValidateTaskCapability(in TaskValidationInput, deps TaskValidationDeps) error
```

- 不导出 `map[string]any` 参数/返回；现有 `normalizeLegacyImageResolutionRequest(config map[string]any)` 改为返回类型化 `ImageResolutionProjection`，由 app 写回自己的请求 map。
- `CapabilitySpec.Inputs/Options` 是有界 typed map（`map[string]InputConstraint` / `map[string]OptionConstraint`），可保留；不要退化成 `map[string]any`。
- `BadAuthRequest` / `newModelCapabilityArgumentError` 不能从 app 反向引入；在 generation 定义 `CapabilityArgumentError{Field, Code, Message}`，app 在 HTTP 边界映射成现有错误。

### 3.3 app 侧迁移策略

- **全量迁移调用点**：`app/model_capability*.go` 的 2190 行实现删除；app 业务文件直接调用 `generation.DecodeModelCapabilityConfig` 等。
- **保留零逻辑别名**（仅 `backend/internal/app/model_capability_alias.go`，约 30 行）：`type ModelCapabilityConfig = generation.ModelCapabilityConfig` 及嵌套类型别名，供 `service/aliases_types.go` 与 app 测试继续用短名。函数别名不保留；`service/aliases_funcs.go` 的 6 个能力函数改为再导出 `generation.*`，或由 app 一行透传（二选一，取决于是否坚持 `AGENTS.md:61` 的“service 只再导出 app”）。这是类型别名，不是第二份规则或第二执行路径。
- **不保留 app 侧 wrapper 实现**：尤其 `ValidateTaskCapability` 不能继续在 app 里做 `json.Marshal(map) -> canvasGenerationInput`（`model_capability_validate.go:276-284`）；该转换改到 HTTP/task 入口，产出 `TaskValidationInput`。

### 3.4 validate 规则落点与注入

| 规则 | 落点 | 去 app 依赖方式 |
| --- | --- | --- |
| profile 级 `validateText/Image/VideoCapabilityConfig` | `capability_validate_config.go` | 纯规则，直接搬；错误改 `CapabilityArgumentError` |
| 任务级 `validateTextTaskReferences` / `validateImageTask` / `validateVideoTask` | `capability_validate_task.go` | `canvasGenerationInput` 换成 `TaskValidationInput`；`providerMedia` 换成 `CapabilityMedia` |
| `ValidateTaskCapability` 中的 `s.repo.ChannelModelByKey`（`model_capability_validate.go:311`） | `capability_ports.go` 的 `CapabilityCatalog.ChannelModelByKey(channelID, modelKey) (CatalogModel, error)` | app/service 组合根实现；generation 不 import repository |
| AutoDL 插件清单读取（`model_capability_screen_spec.go:22-29`） | `ScreenSpecResolver.AutoDLVideoScreenSpec(modelID string)` | 用已有 `protocol.Registry` / 插件包加载能力注入，不 import app 文件系统 helper |
| `providercatalog.Model.CapabilityConfig` 解码（`provider_catalog.go:391`） | app 侧适配成 `generation.CatalogModel` 或把 `json.RawMessage` 传给 `DecodeModelCapabilityConfig` | **不把 providercatalog 导入 generation**；域间导入虽被 `package_roles.go:4` 允许，但注入能保持规则可测且避免目录格式反向绑定 |
| 图片参数投影 `applyImageParameterValues`、`videoResolutionNameRequest` 等 | 随规则迁入 `capability_image_size.go` / `capability_video_screen.go`；不可迁的经 `NormalizeOption` 注入 | 保持零 repository/gorm |

## 4. 落地步骤（可分次提交，均不 push）

> 统一环境前缀：`GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp`。Go 构建必须 `-p 1`。
> 每步开始前先 `git status --short`，只处理本任务文件，避开并发 session 文档。

### 步骤 1：契约冻结测试（先证明 app 超集）

- 新增 `backend/internal/generation/capability_contract_test.go`：用现有 app 测试用例里的 JSON 样本，断言 generation 类型能 round-trip 所有 app 字段，且 `Config.CapabilityConfig` 可承载完整配置。
- 验证：

```bash
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/generation -run CapabilityContract
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" build -p 1 ./...
```

### 步骤 2：类型单一真相

- 把 app 全部类型搬入 `capability_types.go`；`generation/types.go` 保留 `Config.CapabilityConfig *ModelCapabilityConfig`。
- 建 `app/model_capability_alias.go`；删除 app 6 文件中的 struct 定义；保持 `service/aliases_types.go:216` 可用。
- 验证：

```bash
grep -R "^type ModelCapabilityConfig struct" backend/internal   # 只应命中 generation
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" build -p 1 ./...
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/app -run 'TestModelCapability|TestImageSize|TestMediaTransport'
```

### 步骤 3：纯规则迁移（defaults / normalize / config validate）

- 迁 `model_capability.go`、`_defaults.go`、`_kemei.go`、`_options.go` 及 profile 校验；拆 `validateImageCapabilityConfig`（复杂度 64）等函数到 ≤20。
- 验证：

```bash
grep -R "repository\|gorm" backend/internal/generation/capability_*.go   # 应为空
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" build -p 1 ./...
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/app -run 'TestChannelModel|TestImageParameters|TestTextThinking|TestAutoDL'
```

### 步骤 4：任务校验迁移（含端口）

- 定义 `TaskValidationInput` / `TaskValidationDeps`；迁 `ValidateTaskCapability` 与 image/video 校验；app 入口负责把请求 map 转成 typed DTO。
- 验证：

```bash
grep -R "func ValidateTaskCapability(input map\[string\]any)" backend/internal   # 应为空
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/generation ./internal/app ./internal/handler
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" build -p 1 ./...
```

### 步骤 5：基线收口与最终验证

- 删除 `baseline.json:111-119` 中 9 条 app 能力债务（新代码必须直接满足上限）；如需保留债务，先在 `baseline-moves.json` 做一对一 `from/to/reason`，且数值不得增长。
- 验证：

```bash
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/architecture
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" build -p 1 ./...
GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C "f:/Trae projects/open-ai-canvas/backend" test -count=1 ./internal/generation ./internal/app ./internal/handler ./internal/taskruntime
```

## 5. 风险清单

| 风险 | 证据 | 处理 |
| --- | --- | --- |
| app 私有符号依赖 | `model_capability_validate.go:276-348` 依赖 `s.repo`、`canvasGenerationInput`、`providerConfig`、`metadataString`、`firstNonEmpty`、`isWorkflowProviderInterface`、`systemChannelIDFromBaseURL`、`providerChannelModelKey`、`officialPluginPackageDir`、`applyImageParameterValues`、`videoResolutionNameRequest` 等 | 能搬的搬进 generation；仓储/插件清单走 §3.4 端口；HTTP 错误映射留 app |
| 测试同步迁移 | `ModelCapabilityConfig` 测试 17 文件 31 次；嵌套类型 16 文件 49 次；校验函数测试约 65 文件 | 类型别名可先保编译；断言语义的测试必须在同批或下一批跟进，避免“别名掩盖字段丢失” |
| 基线变化 | `backend/internal/architecture/baseline.json:111-119` 共 9 条能力债务；`baseline-moves.json` 当前为 `[]` | 迁移会让旧 ID 消失并触发 stale-baseline；同提交删除或一对一迁移，不许新增/扩额 |
| 当前基线已红 | 本次实测 `go test ./internal/architecture` 失败两项：`internal/app/cloud_agent_json.go:func:decodeCloudAgentCanvasArgs:complexity` 45 > 43；`internal/database/migrations.go:file_lines` 960，限制 961（需下调） | 与能力迁移无关；落地时先记录基线噪声，不要把它算到本次变更 |
| JSON 兼容 | app 是超集，generation 是子集；`CapabilityConfigJSON` 是持久化真相（`model/models_channel.go:68`） | 契约测试覆盖所有字段 round-trip；禁止用旧 generation 子集覆盖目录配置 |
| 非类型化 map 泄漏 | 现有 `Input.Metadata map[string]interface{}`（`generation/types.go:21`）、`ValidateTaskCapability(input map[string]any)` | 新导出 API 不新增 map；`ValidateTaskCapability` 改 typed DTO；原始 JSON 用 `json.RawMessage` |
| 4AI 判据 | 4AI 仓库双真相与本地一致，没有更体系化实现 | 不存在“全取上游”素材；取 app 超集属技术实现合并，不涉及产品减法裁决 |

## 6. 附：本次只读验证记录

- 起始 `git status --short`：仅 `docs/design/local-first-agent-product-plan.md` 被修改，另有 7 个未跟踪设计文档；未改动它们。
- `GOTMPDIR=F:/tmp TMP=F:/tmp TEMP=F:/tmp go -C ".../backend" build -p 1 ./...`：**通过**。
- `go -C ".../backend" test -count=1 ./internal/generation`：**通过**（2.614s）。
- `go -C ".../backend" test -count=1 ./internal/architecture`：**失败**，失败项见 §5，均为存量/并发噪声，非本次分析造成。
- 未修改任何生产代码，未 git add/commit/push。
