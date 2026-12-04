package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"

	"gorm.io/gorm"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// cloudAgentRunDraft carries one run creation through its steps. Steps run in
// the original order: request checks, idempotency, parent turn, history,
// frozen inputs, prompt and tools, runtime state, then the holding task.
type cloudAgentRunDraft struct {
	userID, parentID   string
	scope              *cloudAgentRunScope
	req                CloudAgentRequest
	canvas             *model.CanvasProject
	id, conversationID string
	linkedParentID     string
	fingerprint        string
	history            []providerTextMessage
	creativeAnchor     cloudAgentCreativeAnchor
	inheritedPlan      []cloudAgentPlanItem
	inheritedUsage     *cloudAgentTokenAnchor
	workspace          WorkspaceSnapshot
	skillSnapshots     []cloudAgentSkill
	contextSnapshot    AgentContextSnapshot
	definition         AgentDefinition
	capabilities       AgentCapabilitySnapshot
	canvasSummary      string
	system             string
	policy             cloudAgentPolicySnapshot
	state              cloudAgentState
	canonical          canonicalAgentRequest
	tools              []map[string]any
	advertisedNames    []string
	// prewarmDeclared 区分「创建方显式声明了 prewarm」与「程序只是服务端自动补位」：
	// 前者声明了却跑不了要拒绝建 run，后者跳过并写进 PresetNote。
	prewarmDeclared bool
}

func (s *Service) createCloudAgentRunScoped(userID string, req CloudAgentRequest, parentID string, scope *cloudAgentRunScope) (*CloudAgentRun, error) {
	draft := &cloudAgentRunDraft{userID: userID, parentID: parentID, scope: scope, req: req}
	if err := s.checkCloudAgentRunRequest(draft); err != nil {
		return nil, err
	}
	// prewarm 前置步骤：续轮清空、首轮拒绝挂载变更、程序只读校验与技能入口补位。
	// 必须在指纹计算之前，Prewarm 字段随请求进指纹。
	if err := s.cloudAgentPrewarmBeforeFingerprint(draft); err != nil {
		return nil, err
	}
	draft.id = cloudAgentID(userID, draft.req.IdempotencyKey)
	draft.conversationID = s.cloudAgentConversationIDFor(userID, draft.id, parentID)
	draft.linkedParentID = parentID
	if scope != nil && scope.ConversationID != "" {
		draft.conversationID = scope.ConversationID
		draft.linkedParentID = scope.ParentID
	}
	draft.fingerprint = cloudAgentFingerprint(draft.req, parentID)
	// 幂等判断必须走统一读路径：新形态的运行没有 `cloud_agent` 根任务（只有不可领取的
	// 占位行，操作名不同），只认旧根任务会在重投时误判成"不存在"，于是再建一次——
	// 那正好是重复计费。cloudAgentRunRefFor 同时覆盖旧根任务与执行记录两种形态。
	if ref, lookupErr := s.cloudAgentRunRefFor(userID, draft.id); lookupErr == nil {
		if ref.State.Fingerprint == "" || ref.State.Fingerprint != draft.fingerprint {
			return nil, agentIdempotencyConflict("幂等键已用于不同请求，请使用新的幂等键")
		}
		return s.CloudAgentRun(userID, ref.Identity.ID)
	} else {
		var appErr *AppError
		if !errors.As(lookupErr, &appErr) || appErr.Status != 404 {
			return nil, lookupErr
		}
	}
	if err := agentSDKAdmissionEnabled(draft.req); err != nil {
		return nil, err
	}
	if parentID != "" {
		if err := s.inheritCloudAgentParent(draft); err != nil {
			return nil, err
		}
	}
	if err := s.freezeCloudAgentRunInputs(draft); err != nil {
		return nil, err
	}
	if err := s.buildCloudAgentRunPrompt(draft); err != nil {
		return nil, err
	}
	return s.admitCloudAgentRun(draft)
}

// checkCloudAgentRunRequest validates the request, the caller and the canvas,
// and enforces subagent consent when the run asks for subagents.
func (s *Service) checkCloudAgentRunRequest(draft *cloudAgentRunDraft) error {
	if draft.req.Workflow == "image_to_director" {
		return BadAuthRequest("图片转导演台工作流已下线：请在图片工具栏使用「生成预演台」，或让 Agent 调用 director 工具")
	}
	if draft.scope != nil {
		draft.req.subagent = draft.scope.Subagent
	}
	if err := validateCloudAgentRequest(&draft.req); err != nil {
		return err
	}
	if draft.userID == "" {
		return kernel.Unauthorized("请先登录")
	}
	definition, err := s.ResolveAgentDefinition(agentBusinessScope(draft.req).Type, draft.req.AgentDefinitionID)
	if err != nil {
		return err
	}
	draft.definition = definition
	// 只读是 profile 的内部态，不占权限模式枚举；冻结进请求供工具编译与提示词裁剪使用。
	draft.req.readOnlyProfile = definition.ReadOnly
	canvas, err := s.authorizeAgentDefinition(definition, draft.userID, draft.req)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return kernel.NotFound("画布不存在或尚未保存到服务端，请先完成画布同步")
		}
		return err
	}
	draft.canvas = canvas
	// subagent 已退役：不再校验子代理授权与写入 carve；权限仅由请求自身的
	// PermissionMode 与注册工具面决定（见 cloud_agent_permission.go）。
	return nil
}

// inheritCloudAgentParent resolves the previous turn, archives it when its
// contract can no longer resume, and inherits history, plan, anchor and usage.
func (s *Service) inheritCloudAgentParent(draft *cloudAgentRunDraft) error {
	userID, parentID := draft.userID, draft.parentID
	// 父轮解析也必须走统一读路径：P1.5 之后的新形态运行没有 `cloud_agent` 根任务，
	// 只认根任务会让"续聊"直接 404。LegacyTask 只在旧形态下非空。
	parentRef, parentErr := s.cloudAgentRunRefFor(userID, parentID)
	if parentErr != nil {
		return parentErr
	}
	if agentBusinessScope(parentRef.State.Request) != agentBusinessScope(draft.req) {
		return kernel.Forbidden("不能跨业务对象追加 Agent 消息")
	}
	if err := agentRequireIsolatedContext(parentRef.State.Context, userID, agentBusinessScope(draft.req)); err != nil {
		return err
	}
	if parentRef.State.Capabilities != nil && parentRef.State.Capabilities.DefinitionID != draft.definition.ID {
		return kernel.Forbidden("不能更换同一 Agent 会话的配置身份")
	}
	if parentRef.Identity.Status == "queued" || parentRef.Identity.Status == "running" {
		return kernel.NewAppError(409, "上一轮仍在执行，请等待结束")
	}
	superseded := s.cloudAgentParentCanBeSuperseded(userID, parentID)
	// Pi 是唯一引擎：不再由 Go 推进上一轮。续聊要求上一轮已经终结（上方与下方终态
	// 检查会拒绝仍在跑的上一轮），运行由 agent/ 的 Node worker 独占驱动。
	// 续轮收束要读上一轮**全部**事件（运行详情默认只返回尾部一窗）：长会话一旦被截断，
	// 新轮就看不到上一轮改过哪些节点、提交过哪些任务，表现为"忘了自己做过什么"。
	parentRun, err := s.CloudAgentRun(userID, parentID, CloudAgentRunViewOptions{EventLimit: cloudAgentContinuationEventLimit})
	if err != nil {
		return err
	}
	if superseded {
		if err := s.archiveSupersededCloudAgentParent(userID, parentID, parentRun); err != nil {
			return err
		}
	} else if !cloudAgentRunTerminal(parentRun.Status) || parentRun.CleanupPending {
		return kernel.NewAppError(409, "上一轮 Agent 尚未结束")
	}
	parentExecution, err := s.repo.CloudAgent(userID, parentID)
	if err != nil {
		return err
	}
	parentState, err := cloudAgentDecode(parentExecution)
	if err != nil {
		return WrapAppError(409, "上一轮 Agent 历史记录不完整，无法继续对话；请新建对话", err)
	}
	// 跨轮只继承"视觉事实"：已经看过的画面与模型写下的观察（锚点会按当前画布重建）。
	// 视觉事实跨轮继承：这一轮已经看过的画面与模型自己写下的观察随锚点带过来，
	// 否则新轮会把看过的图重新标成"没有视觉识别证据"并再花一次视觉 token。
	draft.creativeAnchor = parentState.CreativeAnchor
	draft.inheritedPlan = parentState.Plan
	draft.inheritedUsage = cloudAgentInheritedTokenAnchor(&parentState, draft.req)
	// 父轮的"原始要求"：旧形态取自根任务正文，新形态取自运行请求 —— 同一份事实，
	// 两种形态都必须能续聊。
	parentPrompt := parentState.Request.Prompt
	if parentRef.LegacyTask != nil && strings.TrimSpace(parentRef.LegacyTask.Prompt) != "" {
		parentPrompt = parentRef.LegacyTask.Prompt
	}
	history := parentState.TextHistory
	if history == nil {
		history = cloudAgentLegacyHistory(parentState.Canonical.Messages, parentPrompt)
	}
	text, context, err := cloudAgentContinuationReply(parentRef.LegacyTask, parentRun)
	if err != nil {
		return err
	}
	// 压缩时 TextHistory 与 Canonical 长度相同；压缩后本轮仍可能继续回答或收到插话。
	// 只补压缩边界之后的内容，不能重复原始要求，也不能丢掉最终回复。
	history = cloudAgentContinuationHistory(history, parentState, parentPrompt, text)
	// 事实交接帧不能因为压缩而缺席：长会话恰恰最需要它，而且"别重复提交收费任务"的
	// 依据只在这份帧里（它带的是上一轮真实的工具结果与画布改动）。
	if strings.TrimSpace(context) != "" {
		history = append(history, providerTextMessage{Role: "user", Content: context, AgentContextSource: "continuation"})
	}
	draft.history = history
	return nil
}

// archiveSupersededCloudAgentParent 旧轮使用旧版执行合同，Pi 也无法恢复它：必须在这里显式归档为终态。
// 之前依赖已被删除的 Go 调度器在推进时发现合同不匹配才归档，删除后
// 这类运行会永远停在 running，既占用"活跃运行"语义也让用户看到卡住的一轮。
func (s *Service) archiveSupersededCloudAgentParent(userID, parentID string, parentRun *CloudAgentRun) error {
	parentExecution, execErr := s.repo.CloudAgent(userID, parentID)
	if execErr != nil {
		return execErr
	}
	if !cloudAgentRunTerminal(parentExecution.Status) {
		if err := s.terminateCloudAgent(parentExecution, "本轮使用旧版执行合同，已归档；请在新一轮继续对话"); err != nil {
			return err
		}
		parentRun.Status = "failed"
	}
	log.Printf("agent run %s cannot resume after a contract change; archived and continuing in a new turn", parentID)
	return nil
}

// freezeCloudAgentRunInputs trims the history and freezes everything the run
// keeps fixed: creative anchor, workspace, skills, vision, memory, web search
// and the canvas catalog.
func (s *Service) freezeCloudAgentRunInputs(draft *cloudAgentRunDraft) error {
	// 分工说明：跨轮历史由上游的 trimCloudAgentTextHistory 兜底（保最近 10 轮 + 64KB 字节闸），
	// 它是**兜底裁剪**；轮内的语义压缩由我们的 token 线（输入预算的 85%）触发。
	// 两者判断的对象不同（前者是跨轮 textHistory，后者是轮内 canonical 消息），不会互相打架。
	draft.history = trimCloudAgentTextHistory(draft.history, cloudAgentHistoryKeepRounds, cloudAgentHistoryMaxBytes)
	encodedHistory, err := json.Marshal(draft.history)
	if err != nil {
		return err
	}
	// 语义压缩正常情况下让这份历史远低于硬安全上限；这里只给损坏/旧记录留最终序列化边界，
	// 不恢复过去固定的八轮产品上限。
	if len(encodedHistory) > 192<<10 {
		return BadAuthRequest("对话上下文超过 192KB 安全上限，请新建对话")
	}
	var inheritedAnchor *cloudAgentCreativeAnchor
	if draft.creativeAnchor.Version > 0 {
		inheritedAnchor = &draft.creativeAnchor
	}
	if draft.canvas != nil {
		draft.creativeAnchor, err = cloudAgentCreativeAnchorForCanvas(s.repo, draft.userID, draft.canvas, draft.req.Prompt, inheritedAnchor)
		if err != nil {
			return err
		}
	}
	if err := s.freezeCloudAgentRunWorkspace(draft); err != nil {
		return err
	}
	// 看图能力取决于本轮渠道模型自己的合同，在建 run 时定格，运行期间不再变化。
	draft.req.VisionEnabled = s.cloudAgentVisionEnabled(draft.req)
	// 短剧资产工具只在短剧工作台的集画布上有对象可操作，同样在建 run 时按画布定格。
	draft.req.ShortplayEnabled = s.cloudAgentShortplayCanvas(draft.userID, draft.canvas)
	// 技能配方裁剪：taskProfile 命中 → 冻结 PresetTools → 按声明裁剪 definition 的工具面。
	// 必须早于能力目录编译，否则裁完的声明不会进本轮 tools 前缀（全量 403 风险）。
	if err := s.cloudAgentPresetFreeze(draft); err != nil {
		return err
	}
	contextScope := AgentContextScope{UserID: draft.userID, Business: agentBusinessScope(draft.req)}
	contextPolicy := AgentContextPolicy{MemoryPolicy: draft.definition.MemoryPolicy}
	draft.contextSnapshot, err = s.LoadAgentContextSnapshot(contextScope, contextPolicy)
	if err != nil {
		return err
	}
	draft.req.MemoryMode = draft.contextSnapshot.Memory.Mode
	draft.req.WebSearchEnabled, err = s.agentWebSearchEnabled()
	if err != nil {
		return err
	}
	draft.capabilities, draft.tools, err = compileAgentRunCapabilityDirectory(draft.definition, draft.req, len(draft.skillSnapshots) > 0)
	if err != nil {
		return err
	}
	// 预执行成员资格：程序与内部项用的工具必须在本轮最终工具集内；显式声明的失败，
	// 服务端自动补位的跳过并写进 PresetNote。
	if err := s.cloudAgentPrewarmAdmit(draft); err != nil {
		return err
	}
	if err := s.checkAgentModelToolSupport(draft.req, draft.id); err != nil {
		return err
	}
	draft.capabilities.DirectoryVersion = agentCapabilityDirectoryVersion
	draft.capabilities.DirectoryHash, err = agentCapabilityDirectoryHash(draft.capabilities, draft.tools)
	if err != nil {
		return agentCapabilityConfigurationError("无法冻结工具目录", "")
	}
	if len(draft.req.ContextScope) != 0 {
		draft.canvasSummary, err = cloudAgentCanvasSummary(draft.canvas, draft.req.FocusNodeIDs...)
		if err != nil {
			return err
		}
	}
	return nil
}

// freezeCloudAgentRunWorkspace uses the parent's frozen workspace for a
// subagent and freezes a new workspace and skill set for a top-level run.
func (s *Service) freezeCloudAgentRunWorkspace(draft *cloudAgentRunDraft) error {
	scope := draft.scope
	if scope != nil && scope.Workspace != nil {
		draft.workspace, draft.skillSnapshots = *scope.Workspace, scope.Skills
		return nil
	}
	var err error
	if agentBusinessScope(draft.req).Type == "canvas" {
		draft.workspace, err = s.FreezeWorkspaceSnapshot(draft.userID, draft.req.CanvasID)
		if err != nil {
			return err
		}
	}
	selected, err := s.isolatedAgentSkillSelection(draft)
	if err != nil {
		return err
	}
	draft.skillSnapshots, err = s.freezeRunSkillSnapshots(draft.userID, selected)
	return err
}

// buildCloudAgentRunPrompt compiles the system prompt, the canonical request
// and the frozen tool catalog, and checks the projected context budget.
func (s *Service) buildCloudAgentRunPrompt(draft *cloudAgentRunDraft) error {
	req := draft.req
	// The policy prompt is the stable provider-cache prefix. Canvas contents are
	// dynamic run data and must not be embedded in that prefix.
	system, policy, err := compileCloudAgentPoliciesForRuntime(req, draft.skillSnapshots, "", cloudAgentSkillRuntimeNative)
	if err != nil {
		return err
	}
	preferences := agentSharedPreferencesPrompt(draft.contextSnapshot.Preferences)
	_ = preferences // 用户偏好属于用户指令层，由 projectCloudAgentRunContext 投影，不再拼进 system。
	businessType := agentBusinessScope(req).Type
	if businessType == "canvas" {
		canvasRules := workspacePrompt(&draft.workspace)
		system += canvasRules
		cloudAgentRecordSystemSegment(&policy, "canvasRules", "当前画布规则", canvasRules)
		system += "\n每步最多提交一个写工具调用（可包含多项操作）。等待回执后再写；版本变化先重读画布，由服务端读账本判定新鲜度。\n"
	}
	draft.system, draft.policy = system, policy
	draft.state = cloudAgentState{Version: 1, SkillRuntimeMode: cloudAgentSkillRuntimeNative, Request: req, ParentID: draft.linkedParentID, Fingerprint: draft.fingerprint, CreativeAnchor: draft.creativeAnchor, Plan: draft.inheritedPlan, Skills: draft.skillSnapshots, Context: &draft.contextSnapshot, Capabilities: &draft.capabilities, Policy: policy, Subagent: req.subagent}
	if businessType == "canvas" {
		draft.state.Workspace = &draft.workspace
		draft.state.Rules = append(draft.state.Rules, AgentRuleSnapshot{Source: "canvas", Revision: draft.workspace.Revision, Text: draft.workspace.AgentsMD})
	} else if businessType == "drama" {
		if !agentProfilePromptsEnabled() {
			businessPolicy := "\n本轮是短剧项目的只读顾问。使用 drama_read_episode（episodeId 为本项目分集 ID）读取分集剧情与镜头。输出均为待用户采用的提议；不能宣称已修改剧本、已提交生成或已采用。现有短剧后端调度器是作业与采用的唯一权威。\n"
			system += businessPolicy
			draft.state.Rules = []AgentRuleSnapshot{{Source: "drama", Revision: 1, Text: businessPolicy}}
			draft.system = system
			cloudAgentRecordSystemSegment(&policy, "business", "短剧顾问边界", businessPolicy)
			draft.policy, draft.state.Policy = policy, policy
		}
	} else if businessType == AgentPlatformBusinessType {
		if !agentProfilePromptsEnabled() {
			businessPolicy := "\n本轮是普通创作平台对话。只使用已披露的运行控制工具；没有画布、短剧、文件、媒体生成或业务读写权限。不要把普通聊天描述成已修改作品或已提交任务。\n"
			system += businessPolicy
			draft.state.Rules = []AgentRuleSnapshot{{Source: AgentPlatformBusinessType, Revision: 1, Text: businessPolicy}}
			draft.system = system
			cloudAgentRecordSystemSegment(&policy, "business", "普通平台对话边界", businessPolicy)
			draft.policy, draft.state.Policy = policy, policy
		}
	}
	canonical := cloudAgentCanonicalWithTools(system, draft.history, req.Prompt, req, draft.tools)
	if req.DramaEpisodeID != "" {
		last := len(canonical.Messages) - 1
		context := map[string]any{"role": "user", "content": renderCloudAgentDramaEpisode(req.DramaEpisodeID), cloudAgentContextSourceKey: "drama_episode"}
		canonical.Messages = append(canonical.Messages[:last], context, canonical.Messages[last])
	}
	// The model receives the complete eligible catalog, frozen for this run; the
	// runtime snapshot keeps the same list for authorization.
	draft.advertisedNames = cloudAgentSelectAdvertisedTools(canonical.Tools)
	if strings.TrimSpace(draft.canvasSummary) != "" && len(canonical.Messages) > 0 {
		catalog := map[string]any{
			"role":                     "user",
			"content":                  renderCloudAgentCanvasCatalog(draft.canvasSummary),
			cloudAgentContextSourceKey: "canvas_catalog",
		}
		last := canonical.Messages[len(canonical.Messages)-1]
		canonical.Messages = append(append([]map[string]any{}, canonical.Messages[:len(canonical.Messages)-1]...), catalog, last)
	}
	// 记忆快照作为有来源的数据消息放在当前用户消息之前，不进系统提示：系统提示（缓存前缀）
	// 与记忆内容无关，记忆变化也不会让策略/Harness 前缀失效。
	cloudAgentAttachMemorySnapshot(&canonical, draft.contextSnapshot.Memory)
	canonical.PromptCacheKey = cloudAgentPromptCacheKeyForRequest(req.CanvasID, cloudAgentPromptCacheIdentity(req, policy), canonical.SystemPrompt, cloudAgentToolsNamed(canonical.Tools, draft.advertisedNames))
	attachCloudAgentPlan(&canonical, draft.inheritedPlan)
	runtimeProjection := cloudAgentRuntime{
		Request: req, SkillRuntimeMode: cloudAgentSkillRuntimeNative,
		RunContext: cloudAgentRunContextForDraft(draft), Memory: draft.contextSnapshot.Memory,
	}
	projected, err := projectCloudAgentRunContext(&runtimeProjection, canonical)
	if err != nil {
		return err
	}
	draft.canonical = projected
	return s.checkCloudAgentRunContextBudget(draft)
}

func (s *Service) checkCloudAgentRunContextBudget(draft *cloudAgentRunDraft) error {
	toolTokens, err := cloudAgentToolDirectoryCost(draft.canonical.Tools, draft.id)
	if err != nil {
		return err
	}
	content := draft.canonical
	content.Tools = nil
	content.Messages = draft.creativeAnchor.appendReferenceContext(content.Messages)
	projected, err := cloudAgentRequestEstimatedTokens(&content)
	if err != nil {
		return err
	}
	projected += toolTokens
	// Pi adds the Skill index to its initial prompt after this canonical
	// snapshot. Use index bytes as a conservative token bound; bodies and
	// references enter later requests only after an on-demand read.
	for _, skill := range draft.skillSnapshots {
		projected += int(nativeSkillIndexContextBytes(skill))
	}
	budget := s.cloudAgentContextBudgetForRequest(draft.req)
	if projected > budget.InputBudgetTokens {
		return agentCapabilityBudgetError(draft.id, "context_tokens", "", projected, budget.InputBudgetTokens, toolTokens)
	}
	return nil
}

// admitCloudAgentRun builds the runtime state and the holding task, then stores
// them under the storage quota.
func (s *Service) admitCloudAgentRun(draft *cloudAgentRunDraft) (*CloudAgentRun, error) {
	req, userID, id := draft.req, draft.userID, draft.id
	// 根任务就是第一步模型调用：它的输出上限与后续每一步同源（策略解析结果），
	// 否则"改配置"只影响第二步之后，第一步仍然按旧值跑。
	stepLimits, err := s.cloudAgentStepLimits()
	if err != nil {
		return nil, err
	}
	outputTokens := s.cloudAgentContextBudgetForRequest(req).MaxOutputTokens
	input := map[string]any{"mode": "text", "prompt": req.Prompt, "textHistory": draft.history, "textOptions": map[string]any{"stream": true, "thinking": cloudAgentReasoningEnabled(draft.policy.ReasoningMode), "maxOutputTokens": outputTokens}, "cloudAgent": draft.state,
		"agentRequests": map[string]any{"canonical": draft.canonical},
		"config":        map[string]any{"channelId": req.ChannelID, "channelModelKey": req.ChannelModelKey, "model": firstNonEmpty(req.ChannelModelKey, req.Model), "systemPrompt": draft.system}}
	// Pi 是唯一引擎：不再有 legacy 开关，也不保留双引擎共存分支。
	// 根任务仍然携带完整信封（system/canonical/权限/预算），Node worker 领取后独立驱动循环。
	input["agentEngine"] = "pi"
	runtime := draft.firstStepRuntime(stepLimits)
	run, err := s.newCloudAgentExecution(userID, id, req.CanvasID, draft.linkedParentID, draft.conversationID, &runtime)
	if err != nil {
		return nil, err
	}
	// 占位任务不执行任何模型调用：它的报价只用于"建 run 就要有预留"这一步，
	// 真实首步报价由首个 PiModelStep 按 Node 的最终信封重新计算并在同一事务里换单。
	prepare := &creationTaskPreparation{}
	task, err := s.CreateTask(userID, CreateTaskRequest{ProjectID: agentTaskProjectID(req), Type: "canvas_text", Operation: cloudAgentHoldingOperation, Prompt: req.Prompt, Model: req.Model, LogicalModelID: req.LogicalModelID, Input: input,
		admission: &taskAdmission{ID: id, AgentRunID: id, MaxCharge: int64(math.Floor(req.Budget.MaxCredits * float64(CreditScale))),
			Status: model.TaskStatusHolding, Stage: "等待首个模型步提交（本轮报价已预留）"},
		creationPrepare: prepare})
	if err != nil {
		// A concurrent identical request may have won the transaction. Never
		// replace its result or reserve credits a second time.
		if ref, readErr := s.cloudAgentRunRefFor(userID, id); readErr == nil {
			if ref.State.Fingerprint == "" || ref.State.Fingerprint != draft.fingerprint {
				return nil, agentIdempotencyConflict("幂等键已用于不同请求")
			}
			return s.CloudAgentRun(userID, ref.Identity.ID)
		}
		return nil, err
	}
	// creationPrepare 只做准入计算，不落库；密钥保护与序列化仍由这里负责，
	// 交给仓储的 InputJSON 必须是最终形态。
	if err = s.protectTaskSecrets(input); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, err
	}
	task.InputJSON = string(raw)
	if prepare.Order != nil {
		task.BillingOrderID = prepare.Order.ID
	}
	runtimePolicy, err := s.RuntimePolicy()
	if err != nil {
		return nil, err
	}
	if draft.scope != nil && draft.scope.Prepared != nil {
		*draft.scope.Prepared = repository.CloudAgentAdmission{Execution: run, Task: task, Order: prepare.Order, Skills: cloudAgentConversationSkillRows(run.ConversationID, draft.skillSnapshots)}
		return agentRunOutput(cloudAgentRunIdentity{ID: run.ID, CanvasID: run.CanvasID, Status: run.Status, Model: req.Model, CreatedAt: run.CreatedAt, UpdatedAt: run.UpdatedAt}, draft.state), nil
	}
	if err = s.createCloudAgentRunWithinStorageQuota(run, task, prepare.Order, runtimePolicy, cloudAgentConversationSkillRows(run.ConversationID, draft.skillSnapshots)); err != nil {
		return s.cloudAgentRunStoreError(draft, runtimePolicy, err)
	}
	return s.CloudAgentRun(userID, task.ID)
}

// firstStepRuntime 首个模型步之前的运行状态（P1.5）。它与旧运行的差别只有三处，且都显式记账：
//   - 合同版本与阶段：只有这个阶段允许 TaskIDs 为空，也只有它必须带快照与占位任务；
//   - 不可变快照：服务端策略身份 + 工具 schema 身份在这里定型；
//   - 占位任务：承载本轮报价预留，worker 永不领取。
func (draft *cloudAgentRunDraft) firstStepRuntime(stepLimits cloudAgentStepLimits) cloudAgentRuntime {
	req := draft.req
	var workspace *WorkspaceSnapshot
	if agentBusinessScope(req).Type == "canvas" {
		workspace = &draft.workspace
	}
	return cloudAgentRuntime{
		Context:           &draft.contextSnapshot,
		Capabilities:      &draft.capabilities,
		ToolSchemaVersion: cloudAgentToolSchemaVersion,
		Subagent:          req.subagent,
		Workspace:         workspace,
		RunContext:        cloudAgentRunContextForDraft(draft),
		Rules:             draft.state.Rules,
		RuntimeRunID:      draft.id, Request: req, Policy: draft.policy, ParentID: draft.linkedParentID, Fingerprint: draft.fingerprint,
		SkillRuntimeMode: cloudAgentSkillRuntimeNative, CreativeAnchor: draft.creativeAnchor, TextHistory: draft.history, Skills: draft.skillSnapshots,
		Canonical: draft.canonical, Decisions: map[string]string{}, Events: []CloudAgentEvent{},
		Plan: draft.inheritedPlan, StepLimits: stepLimits, CallLimits: stepLimits.CallLimits,
		VisionRequestTail:   draft.canvas != nil,
		TokenAnchor:         draft.inheritedUsage,
		DisclosureVersion:   cloudAgentToolDisclosureVersion,
		AdvertisedToolNames: draft.advertisedNames,
		ContractVersion:     cloudAgentContractVersionFirstStep, Phase: cloudAgentPhaseAwaitingFirstStep,
		Snapshot: cloudAgentContractSnapshotFor(draft.canonical.SystemPrompt, draft.canonical.Tools), PlaceholderTaskID: draft.id,
	}
}

// cloudAgentRunStoreError maps a failed store into its user-facing error. A
// concurrent identical request that already committed still wins.
func (s *Service) cloudAgentRunStoreError(draft *cloudAgentRunDraft, runtimePolicy RuntimePolicySetting, err error) (*CloudAgentRun, error) {
	userID, id, fingerprint := draft.userID, draft.id, draft.fingerprint
	if errors.Is(err, repository.ErrAgentMessageQuestionPending) {
		return nil, creationConflict(err.Error())
	}
	if errors.Is(err, repository.ErrCloudAgentStaleParent) {
		// A competing identical request may have committed between the
		// initial lookup and the parent lock. Its receipt still wins.
		if ref, readErr := s.cloudAgentRunRefFor(userID, id); readErr == nil {
			if ref.State.Fingerprint != fingerprint {
				return nil, kernel.NewAppError(409, "幂等键已用于不同请求")
			}
			return s.CloudAgentRun(userID, id)
		}
		return nil, &kernel.AppError{Status: 409, Code: 409, Reason: "agent_conversation_stale_parent", Message: repository.ErrCloudAgentStaleParent.Error()}
	}
	if errors.Is(err, repository.ErrCreationConflict) {
		return nil, creationConflict("同一 Agent 对话已有新的活动运行，请刷新对话后继续")
	}
	if errors.Is(err, repository.ErrActiveTaskLimit) {
		return nil, BadAuthRequest(fmt.Sprintf("同时排队或运行的任务最多 %d 个，请等待已有任务完成", runtimePolicy.Task.ActiveTaskLimit))
	}
	if errors.Is(err, repository.ErrInsufficientCredits) {
		return nil, BadAuthRequest("积分不足，请先使用兑换码充值")
	}
	if errors.Is(err, repository.ErrLogicalModelUnavailable) {
		return nil, BadAuthRequest("所选模型已停用、归档或配置已更新，请重新选择")
	}
	// 同一事务里可能已经有并发请求提交成功：只有确认幂等键一致才当作命中。
	if ref, readErr := s.cloudAgentRunRefFor(userID, id); readErr == nil {
		if ref.State.Fingerprint == "" || ref.State.Fingerprint != fingerprint {
			return nil, kernel.NewAppError(409, "幂等键已用于不同请求")
		}
		return s.CloudAgentRun(userID, ref.Identity.ID)
	}
	return nil, err
}
