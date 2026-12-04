package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"yingce/backend/internal/canvascommand/plan"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/observability"
	"yingce/backend/internal/repository"
)

// cloudAgentServerTokenArgKeys 列出写调用里由服务端静默注入的令牌参数。
// 键名来自执行器结构体的 json tag，不进模型可见 schema；模型未携带时才注入，
// 且只注入到执行用 clone，绝不写回 state.Calls / 审批 CallHash。
//
// "canvas" 命令面不在此表内：其写路径 prepareCloudAgentCanvasMutation 已按读账本
// 对读集对账，gate.RejectModelTokens 又明确拒绝模型携带任何版本令牌；注入既无用
// 又与命令面契约矛盾，新鲜度完全由服务端读账本（cloudAgentReadLedger + revision CAS）判定。
var cloudAgentServerTokenArgKeys = map[string]string{
	"canvas_build_board":      "snapshotHash",
	"canvas_bind_asset":       "snapshotHash",
	"canvas_edit_batch_table": "snapshotHash",
	"canvas_undo":             "snapshotHash",
	"canvas_redo":             "snapshotHash",
	"storyboard":              "snapshotHash",
	"generate_media":          "snapshotHash",
	"generate_media_batch":    "snapshotHash",
}

// cloudAgentCallWithServerToken 给执行用 clone 补上服务端记下的令牌值。
// 服务端没有记录时返回语义错误——模型只需知道"先读目标再提交"，不接触令牌字段名。
func cloudAgentCallWithServerToken(state *cloudAgentRuntime, call cloudAgentCall) (cloudAgentCall, error) {
	key, needed := cloudAgentServerTokenArgKeys[call.Function.Name]
	if !needed || state == nil {
		return call, nil
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &args); err != nil || args == nil {
		return call, nil // 参数契约错误由预检负责；这里只处理合法参数对象
	}
	if _, supplied := args[key]; supplied {
		return call, nil
	}
	value := state.ServerSnapshotHashes[cloudAgentTokenKeyName(key)]
	if value == "" {
		return call, &cloudAgentFieldArgumentError{
			error: &cloudAgentArgumentError{BadAuthRequest(cloudAgentRereadTargetMessage)},
			Field: "target", Issue: "reread_required",
		}
	}
	args[key] = value
	encoded, err := json.Marshal(args)
	if err != nil {
		return call, nil
	}
	injected := call
	injected.Function.Arguments = string(encoded)
	return injected, nil
}

// executeCloudAgentToolCall applies one preflighted business tool call. Pi owns
// the model loop; this function performs the Go-side operation and records its
// result in the same run transaction.
func (s *Service) executeCloudAgentToolCallAttempt(run *model.CloudAgentExecution, state *cloudAgentRuntime) error {
	if run == nil || state == nil || (run.Status != "running" && run.Status != "queued") {
		return nil
	}
	if state.CallIndex < 0 || state.CallIndex >= len(state.Calls) {
		return s.failCloudAgent(run, state, "Agent 工具调用状态无效，本轮已停止")
	}
	call := state.Calls[state.CallIndex]
	if cloudAgentLegacyStoryboardTool(call.Function.Name) {
		return s.recordStoryboardResult(run, state, call, nil, cloudAgentFieldError("tool", "retired", "旧分镜工具已退役；请使用 storyboard 的 read/write_rows/update 等 action。"))
	}
	if admission, ok := cloudAgentAdmissionFor(state, state.CallIndex); ok && !admission.Allowed {
		return s.recordCloudAgentToolReceipt(run, state, call, nil, cloudAgentAdmissionError(admission))
	}
	if err := s.checkRegisteredAgentToolBeforeDispatch(run, state, call); err != nil {
		return s.recordCloudAgentToolReceipt(run, state, call, nil, err)
	}
	// director preview 挂起在浏览器视口上：回传由 SubmitCloudAgentDirectorPreview 处理，
	// 这里只负责超时回执，避免页面未打开时卡死运行。
	if cloudAgentDirectorPreviewPending(state, call) {
		return s.advanceCloudAgentDirectorPreview(run, state, call)
	}
	state.Calls[state.CallIndex] = call
	if state.Approval != nil && state.Approval.Decision == "" {
		return nil
	}
	if state.Approval != nil && state.Approval.Decision != "" && state.Approval.CallHash != "" && state.Approval.CallHash != cloudAgentApprovalCallHash(call) {
		return s.terminateCloudAgent(run, "审批内容与待执行操作不一致，本轮已停止")
	}
	allowed := cloudAgentRunAllowsTool(state, call.Function.Name)
	if allowed {
		normalized, err := cloudAgentResolveWorkflowIDs(run.UserID, run.ID, state, call)
		if err != nil {
			return s.recordCloudAgentToolReceipt(run, state, call, nil, err)
		}
		call = normalized
		state.Calls[state.CallIndex] = call
	}
	if cloudAgentWriteCall(call) {
		execCall, err := cloudAgentCallWithServerToken(state, call)
		if err != nil {
			return s.recordCloudAgentToolReceipt(run, state, call, nil, err)
		}
		call = execCall // 仅执行用 clone 携带令牌；state.Calls 保持模型原样
	}
	return s.dispatchRegisteredAgentTool(run, state, call, allowed)
}

// routeCloudAgentToolCall 检查只读限制、分镜执行器和审批闸门；都不命中时交给已准入调用的执行路径。
func (s *Service) routeCloudAgentToolCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) error {
	if err, handled := s.routeCloudAgentReadOnlyCall(run, state, call, allowed); handled {
		return err
	}
	if err, handled := s.routeCloudAgentSpecialCall(run, state, call, allowed); handled {
		return err
	}
	if err, handled := s.routeCloudAgentApprovalCall(run, state, call, allowed); handled {
		return err
	}
	return s.executeCloudAgentAdmittedToolCall(run, state, call, allowed)
}

// cloudAgentRunReadOnly 统一只读判据：冻结目录优先，缺失时回落到内部 profile 态。
func cloudAgentRunReadOnly(state *cloudAgentRuntime) bool {
	if state == nil {
		return false
	}
	if state.Capabilities != nil {
		return state.Capabilities.ReadOnly
	}
	return state.Request.readOnlyProfile
}

// routeCloudAgentReadOnlyCall 在只读配置里拒绝写 action；返回 handled=true 表示已经回执。
func (s *Service) routeCloudAgentReadOnlyCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) (error, bool) {
	// 只读配置只放行 director read；写 action 即使绕过了预检 schema 也在执行前拒绝。
	if allowed && cloudAgentReadOnlyDirectorWrite(state, call) {
		return s.recordCloudAgentToolReceipt(run, state, call, nil, kernel.Forbidden("只读模式下 director 只允许 action=read")), true
	}
	// canvas 命令工具按命令敏感度分叉：只读会话里的写命令在任何执行之前拒绝，
	// 避免出现「前几步写了、后面才被权限挡住」。
	if allowed && cloudAgentReadOnlyCanvasWrite(state, call) {
		return s.recordCloudAgentToolReceipt(run, state, call, nil, cloudAgentCanvasCommandReadOnlyError(call)), true
	}
	return nil, false
}

// routeCloudAgentSpecialCall 处理复用独立执行器的工具（canvas run、storyboard）。
func (s *Service) routeCloudAgentSpecialCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) (error, bool) {
	// canvas run 展开为现有 generate_media_batch：审批、报价、并发、逐条回写和
	// 取消/重试都复用同一套批次状态机，不另建任务提交路径。
	if allowed && call.Function.Name == "canvas" && state.Approval == nil {
		if handled, err := s.requestCloudAgentCanvasRunApproval(run, state, call); handled {
			return err, true
		}
	}
	if allowed && call.Function.Name == "storyboard" {
		return s.executeCloudAgentStoryboard(run, state, call), true
	}
	return nil, false
}

// requestCloudAgentCanvasRunApproval 只把 run 寻址展开成批次参数；其余命令返回 handled=false。
func (s *Service) requestCloudAgentCanvasRunApproval(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall) (bool, error) {
	_, hasRun, err := cloudAgentCanvasRunStep(call)
	if err != nil {
		return true, s.recordCloudAgentToolReceipt(run, state, call, nil, err)
	}
	if !hasRun {
		return false, nil
	}
	batchArgs, _, err := cloudAgentCanvasRunBatchArgs(s.repo, run.UserID, state.Request.CanvasID, call)
	if err != nil {
		return true, s.recordCloudAgentToolReceipt(run, state, call, nil, err)
	}
	return true, s.requestCloudAgentMediaBatchApprovalWithArgs(run, state, call, batchArgs)
}

// routeCloudAgentApprovalCall 是普通写工具、媒体工具和计划工具的审批闸门。
func (s *Service) routeCloudAgentApprovalCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) (error, bool) {
	if allowed && call.Function.Name == "generate_media_batch" && state.Approval == nil {
		return s.requestCloudAgentMediaBatchApproval(run, state, call), true
	}
	mediaTool := call.Function.Name == "generate_media"
	destructiveCanvas := cloudAgentCanvasCommandDestructiveCall(call)
	if allowed && cloudAgentWriteCall(call) && (state.Request.PermissionMode == "request_approval" || mediaTool || destructiveCanvas) && state.Approval == nil {
		return s.requestCloudAgentWriteApproval(run, state, call), true
	}
	if allowed && call.Function.Name == "plan_update" && cloudAgentPlanRequiresFirstApproval(state, call) {
		if preview, ok := cloudAgentPlanApprovalPreview(call); ok {
			return s.requestCloudAgentPlanApproval(run, state, call, preview), true
		}
	}
	return nil, false
}

func cloudAgentReadOnlyCanvasWrite(state *cloudAgentRuntime, call cloudAgentCall) bool {
	return call.Function.Name == "canvas" && cloudAgentRunReadOnly(state) && cloudAgentWriteCall(call)
}

func cloudAgentCanvasCommandDestructiveCall(call cloudAgentCall) bool {
	return call.Function.Name == "canvas" && cloudAgentCanvasCommandDestructive(call)
}

// executeCloudAgentAdmittedToolCall 执行已过审批闸门的调用：已批准的媒体生成、导演台预览和子代理创建在检查点事务外执行，
// 其余工具在检查点事务里执行。
func (s *Service) executeCloudAgentAdmittedToolCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) error {
	if allowed && state.MediaBatch != nil && state.Approval != nil && state.Approval.Decision == "approve" && state.MediaBatch.CallID == call.ID {
		return s.startCloudAgentMediaBatch(run, state, call)
	}
	if allowed && call.Function.Name == "media_batch_control" {
		return s.advanceCloudAgentMediaBatchControl(run, state, call)
	}
	if allowed && (call.Function.Name == "generate_media") && state.Approval != nil && state.Approval.Decision == "approve" {
		return s.executeCloudAgentMediaCall(run, state, call)
	}
	if allowed && call.Function.Name == cloudAgentDirectorTool && cloudAgentWriteCall(call) && cloudAgentDirectorPreviewAction(call) {
		return s.startCloudAgentDirectorPreview(run, state, call)
	}
	return s.checkpointCloudAgentToolCall(run, state, call, allowed)
}

// recordCloudAgentToolReceipt 把一条工具回执写入运行检查点，不执行工具本身。
func (s *Service) recordCloudAgentToolReceipt(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, result any, toolErr error) error {
	return s.repo.MutateCloudAgent(run.UserID, run.ID, run.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		cloudAgentRecordToolResult(current, state, call, result, toolErr)
		return cloudAgentSave(current, state)
	})
}

// requestCloudAgentPlanApproval 挂起运行，等待用户确认首次提交的计划。
func (s *Service) requestCloudAgentPlanApproval(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, preview cloudAgentApprovalPreview) error {
	return s.repo.MutateCloudAgent(run.UserID, run.ID, run.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		approvalID := fmt.Sprintf("%s-%d-%d", run.ID, state.Step, state.CallIndex)
		state.Approval = &cloudAgentApproval{ID: approvalID, Call: call, CallHash: cloudAgentApprovalCallHash(call), Preview: preview}
		current.Status = "waiting_approval"
		state.event(run.ID, "approval_requested", map[string]any{"approvalId": approvalID, "toolName": call.Function.Name, "arguments": json.RawMessage(call.Function.Arguments), "preview": preview, "text": preview.Description})
		return cloudAgentSave(current, state)
	})
}

// cloudAgentToolOutsideReads 是检查点事务之前完成的识图准备、服务读取和长期记忆写入的结果。
type cloudAgentToolOutsideReads struct {
	inspectionResult any
	inspectionErr    error
	skillResult      any
	skillErr         error
}

// cloudAgentToolCheckpoint 是在检查点事务里执行一次工具调用所需的上下文。
type cloudAgentToolCheckpoint struct {
	run     *model.CloudAgentExecution
	state   *cloudAgentRuntime
	call    cloudAgentCall
	allowed bool
	policy  RuntimePolicySetting
	outside cloudAgentToolOutsideReads
	repo    *repository.Repository
	// finishContinuation/finishBatch 是本次 finish_run 通过闸门后要登记的生成续接。
	finishContinuation *cloudAgentFinishRunContinuation
	finishBatch        *model.AgentGenerationBatch
}

// cloudAgentToolOutcome 是检查点事务内一次工具执行的产出。finished 为 true 时工具已自行保存检查点或要求回滚，
// 事务直接返回 err，不再走统一收尾。
type cloudAgentToolOutcome struct {
	result   any
	toolErr  error
	finished bool
	err      error
	// canvasPlanState 是门面返回的执行游标，只在成功结算时由 settle 写入 state；
	// 执行/准备阶段暂存于此，绝不提前落到 cloudAgentRuntime。
	canvasPlanState *plan.PlanState
}

func cloudAgentToolFinished(err error) cloudAgentToolOutcome {
	return cloudAgentToolOutcome{finished: true, err: err}
}

// checkpointCloudAgentToolCall 在检查点事务里执行其余工具。
func (s *Service) checkpointCloudAgentToolCall(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) error {
	policy, err := s.RuntimePolicy()
	if err != nil {
		return s.terminateCloudAgent(run, "Agent 运行策略不可用，本轮已停止")
	}
	state.CallLimits = cloudAgentCallLimitsForPolicy(policy.Task)
	outside, budgetExhausted := s.readCloudAgentToolOutsideCheckpoint(run, state, call, allowed)
	if budgetExhausted {
		return s.failCloudAgent(run, state, cloudAgentImageInspectionBudgetMessage)
	}
	s.storageMu.Lock()
	defer s.storageMu.Unlock()
	tc := &cloudAgentToolCheckpoint{run: run, state: state, call: call, allowed: allowed, policy: policy, outside: outside, repo: s.repo}
	checkpoint := func(dbRepo *repository.Repository) error {
		tc.repo = dbRepo
		return dbRepo.MutateCloudAgent(run.UserID, run.ID, run.Revision, func(current *model.CloudAgentExecution, repo *repository.Repository) error {
			tc.repo = repo
			outcome := s.runCloudAgentCheckpointTool(tc, current, repo)
			if outcome.finished {
				return outcome.err
			}
			return s.settleCloudAgentToolResult(tc, current, outcome)
		})
	}
	return checkpoint(s.repo)
}

// readCloudAgentToolOutsideCheckpoint 在检查点事务之前完成识图准备、服务读取和长期记忆写入。
// budgetExhausted 表示识图额度已用尽，调用方终止本轮。
func (s *Service) readCloudAgentToolOutsideCheckpoint(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, allowed bool) (reads cloudAgentToolOutsideReads, budgetExhausted bool) {
	// 看图的资源与能力校验在写事务外完成；真实图片只在模型任务执行时读取。
	if allowed && call.Function.Name == "canvas_inspect_image" && state.Request.VisionEnabled {
		reads.inspectionResult, reads.inspectionErr = s.prepareCloudAgentImageInspection(run.UserID, state.Request.CanvasID, state, call)
		if errors.Is(reads.inspectionErr, errCloudAgentImageInspectionBudget) {
			return reads, true
		}
	}
	// Service-backed reads, including outbound search, run before the checkpoint
	// transaction to avoid nested DB reads and holding a write lock during HTTP.
	if allowed && (call.Function.Name == "web_search" || call.Function.Name == "model_list" ||
		call.Function.Name == "canvas_preflight" || call.Function.Name == "drama_read_episode") {
		reads.skillResult, reads.skillErr = cloudAgentReadToolCached(s.repo, run.UserID, state, call, s)
	}
	// 长期记忆写的是用户自己的记忆文件（独立的 CAS 与修订事务），不是画布：在检查点事务外执行，
	// 回执与 memory_updated 事件随下面的检查点一起落库。同一 callID 重放时返回原修订，不重复写入。
	if allowed && call.Function.Name == "memory_update" {
		reads.skillResult, reads.skillErr = s.cloudAgentHandleMemoryUpdate(s.repo, run.UserID, run.ID, state, call)
	}
	return reads, false
}

// runCloudAgentCheckpointTool 在检查点事务里执行一次工具调用。未下发的工具最先拒绝；其余工具名互不重叠，按类别分发。
func (s *Service) runCloudAgentCheckpointTool(tc *cloudAgentToolCheckpoint, current *model.CloudAgentExecution, repo *repository.Repository) cloudAgentToolOutcome {
	call := tc.call
	if call.Function.Name == "read" {
		// 原生运行的 Skill read 由 Worker 在本地执行，不进入 Go 工具通道。业务正文、
		// 图片和短剧分集各有具名工具；走到这里说明调用走错了通道。
		return cloudAgentToolOutcome{toolErr: cloudAgentSkillReadChannelRejection()}
	}
	if !tc.allowed {
		_, message := cloudAgentUnadvertisedToolAdmission(tc.state, tc.call.Function.Name)
		return cloudAgentToolOutcome{toolErr: BadAuthRequest(message)}
	}
	if outcome, ok := s.runCloudAgentCanvasWriteTool(tc, repo); ok {
		return outcome
	}
	return s.runCloudAgentControlTool(tc, current, repo)
}

// cloudAgentSkillReadChannelRejection 是对错误通道 read 调用的可纠正拒绝：既说明
// read 的实际职责，也点名本轮可用的具名工具。
func cloudAgentSkillReadChannelRejection() error {
	return &cloudAgentArgumentError{BadAuthRequest(
		"read 只读取本轮已授权 Skill 的文本文件，不接受业务内容路径；画布正文用 canvas_read_content，看图用 canvas_inspect_image，短剧分集用 drama_read_episode")}
}

// runCloudAgentCanvasWriteTool 执行写画布的工具，写入和画布事件与检查点同一事务提交；ok 为 false 表示不是这类工具。
// canvas 分支经门面执行多步计划，不再直接调用单命令整批写原子函数。
func (s *Service) runCloudAgentCanvasWriteTool(tc *cloudAgentToolCheckpoint, repo *repository.Repository) (outcome cloudAgentToolOutcome, ok bool) {
	run, state, call, policy := tc.run, tc.state, tc.call, tc.policy
	var result any
	var toolErr error
	var canvasPlanState *plan.PlanState
	switch {
	case call.Function.Name == "canvas_build_board":
		result, toolErr = applyCloudAgentBuildBoard(repo, run.UserID, state.Request.CanvasID, call, policy, cloudAgentCanvasEventRecorder(run.ID, state))
	case call.Function.Name == "canvas_apply_ops":
		result, toolErr = applyCloudAgentCanvasWithLedger(repo, run.UserID, state.Request.CanvasID, call, policy, state.Request.StoryboardDisabled, state.CanvasRead, cloudAgentCanvasEventRecorder(run.ID, state))
	case call.Function.Name == "canvas_bind_asset":
		result, toolErr = applyCloudAgentAssetBinding(repo, run.UserID, state.Request.CanvasID, call, policy, cloudAgentCanvasEventRecorder(run.ID, state), state.Context != nil)
	case call.Function.Name == "canvas_undo", call.Function.Name == "canvas_redo":
		result, toolErr = applyCloudAgentHistory(repo, run.UserID, state.Request.CanvasID, run.ID, state, call, policy)
	case call.Function.Name == "director" && cloudAgentWriteCall(call):
		var plan *cloudAgentDirectorPlan
		plan, result, toolErr = applyCloudAgentDirectorMutation(repo, run.UserID, state.Request.CanvasID, run.ID, call, policy, cloudAgentCanvasEventRecorder(run.ID, state))
		if toolErr == nil {
			// 写入与 director_open 同一事务提交：前端收到事件时场景已落库。
			state.event(run.ID, "director_open", cloudAgentDirectorOpenPayload(state.Request.CanvasID, plan.NodeID, plan.SceneID, plan.ShotID, plan.Args.Action, ""))
		}
	case call.Function.Name == "canvas_edit_batch_table":
		result, toolErr = applyCloudAgentBatchTableMutation(repo, run.UserID, state.Request.CanvasID, call, policy, cloudAgentCanvasEventRecorder(run.ID, state))
	case call.Function.Name == "canvas_create_character":
		result, toolErr = applyCloudAgentCharacterCreate(repo, run.UserID, state.Request.CanvasID, call, policy, cloudAgentCanvasEventRecorder(run.ID, state))
	case call.Function.Name == "shortplay_asset":
		result, toolErr = applyCloudAgentShortplayAsset(repo, run.UserID, state.Request.CanvasID, call, policy)
	case call.Function.Name == "canvas":
		// 主 dispatch 收口到门面：由编排器按 Connector / Pipeline 逐步调 4AI 原子函数。
		// 审批、租约、CallHash、checkpoint 仍由上层闸门负责，这里只是执行出口。
		facadeService := s.canvasCommandFacadeFor(run, state, call, repo, policy, cloudAgentCanvasEventRecorder(run.ID, state))
		runtime := canvasCommandRuntimeFor(run.UserID, state)
		receipt, nextState, execErr := facadeService.Execute(context.Background(), runtime, toFacadeCall(call), state.CanvasPlanState)
		result, toolErr = receipt, execErr
		if execErr == nil {
			// 只暂存，不写 state：游标必须等检查点成功结算后才推进。
			canvasPlanState = nextState
		}
	default:
		return cloudAgentToolOutcome{}, false
	}
	return cloudAgentToolOutcome{result: result, toolErr: toolErr, canvasPlanState: canvasPlanState}, true
}

// runCloudAgentControlTool 执行其余工具：后台生成提交、工具类别切换、识图回执、显式收尾、事务外已完成的读取，
// 以及默认的只读工具。
func (s *Service) runCloudAgentControlTool(tc *cloudAgentToolCheckpoint, current *model.CloudAgentExecution, repo *repository.Repository) cloudAgentToolOutcome {
	run, state, call := tc.run, tc.state, tc.call
	switch call.Function.Name {
	case "agent_tools_control", "agent_tools_memory", "agent_tools_skills", "agent_tools_canvas_read", "agent_tools_image", "agent_tools_canvas_edit", "agent_tools_generation":
		state.SelectedToolCategory = call.Function.Name
		state.ActivatedToolCategories = cloudAgentAppendActivatedCategory(state.ActivatedToolCategories, call.Function.Name)
		return cloudAgentToolOutcome{result: map[string]any{"category": call.Function.Name, "tools": cloudAgentCategoryChildren(state.Canonical.Tools, call.Function.Name)}}
	case "canvas_inspect_image":
		return s.settleCloudAgentImageInspection(tc, repo)
	case "finish_run":
		if err := refreshActiveSubagents(repo, current, state); err != nil {
			return cloudAgentToolFinished(err)
		}
		// 显式完成：这里的闸门与"纯文本收尾"用的是同一份判据（cloud_agent_completion.go）。
		result, err := cloudAgentFinishRun(tc, current, call)
		return cloudAgentToolOutcome{result: result, toolErr: err}
	case "web_search", "model_list", "memory_update", "canvas_preflight", "drama_read_episode":
		return cloudAgentToolOutcome{result: tc.outside.skillResult, toolErr: tc.outside.skillErr}
	}
	result, err := cloudAgentReadToolCached(repo, run.UserID, state, call)
	return cloudAgentToolOutcome{result: result, toolErr: err}
}

// settleCloudAgentImageInspection 把事务外准备好的识图结果落到检查点：有摘要时写入识图缓存并记录观察，
// 否则只标记这张图已看过。
func (s *Service) settleCloudAgentImageInspection(tc *cloudAgentToolCheckpoint, repo *repository.Repository) cloudAgentToolOutcome {
	run, state := tc.run, tc.state
	result, toolErr := tc.outside.inspectionResult, tc.outside.inspectionErr
	if toolErr != nil || result == nil {
		return cloudAgentToolOutcome{result: result, toolErr: toolErr}
	}
	inspection, ok := result.(cloudAgentImageInspection)
	if !ok {
		return cloudAgentToolOutcome{result: result}
	}
	if inspection.Summary != nil {
		if writeErr := s.persistCloudAgentVisionCache(repo, run.UserID, state.Request.CanvasID, inspection, tc.policy); writeErr != nil {
			return cloudAgentToolOutcome{result: result, toolErr: writeErr}
		}
	}
	// 两种回执都算一次调用预算：attached=false 表示这次只回执文字、没有附图。
	attached := strings.TrimSpace(inspection.ImageURL) != ""
	if inspection.Summary != nil {
		state.cloudAgentRecordImageObservations(stringValue(inspection.Receipt["nodeId"])+"："+stringValue(inspection.Summary["short"]), true)
	} else {
		state.markCanvasImageInspection(stringValue(inspection.Receipt["nodeId"]), attached && !state.VisionRequestTail, stringValue(inspection.Receipt["contentSignature"]))
	}
	if inspection.CacheKey != "" {
		if state.ImageInspectionReads == nil {
			state.ImageInspectionReads = map[string]int{}
		}
		state.ImageInspectionReads[inspection.CacheKey]++
	}
	return cloudAgentToolOutcome{result: result}
}

// settleCloudAgentToolResult 记录观测事件和工具回执，并处理读循环终止、计划更新、向用户提问和显式收尾。
func (s *Service) settleCloudAgentToolResult(tc *cloudAgentToolCheckpoint, current *model.CloudAgentExecution, outcome cloudAgentToolOutcome) error {
	run, state, call := tc.run, tc.state, tc.call
	result, toolErr := outcome.result, outcome.toolErr
	toolStatus := observability.StatusCompleted
	toolReason := ""
	if toolErr != nil {
		toolStatus = observability.StatusFailed
		toolReason = toolErr.Error()
	}
	s.RecordObservability(observability.Event{TaskID: run.ActiveTaskID, RunID: run.ID, TraceID: run.ID, Kind: observability.KindTool, ToolType: call.Function.Name, Status: toolStatus, StartedAt: time.Now().UTC(), EndedAt: time.Now().UTC(), Reason: toolReason})
	if toolErr == nil && cloudAgentWriteCall(call) {
		// A successful canvas mutation changes the read model. Do not replay a
		// pre-mutation canvas snapshot later in the same Agent run.
		cloudAgentInvalidateReadCache(state)
	}
	var readLoopErr *cloudAgentReadLoopError
	if errors.As(toolErr, &readLoopErr) {
		cloudAgentRecordToolResult(current, state, call, result, toolErr)
		current.Status = "failed"
		current.FailureMessage = truncateRunes(readLoopErr.Error(), 1000)
		cloudAgentDropInterjections(run.ID, "本轮已结束："+truncateRunes(current.FailureMessage, 120), state)
		reason := readLoopErr.reasonCode()
		state.event(run.ID, "run_failed", map[string]any{
			"text": current.FailureMessage, "reason": reason,
			"toolName": call.Function.Name, "readCount": readLoopErr.Count,
		})
		return saveCloudAgentToolCheckpoint(current, state, outcome)
	}
	if call.Function.Name == "plan_update" && toolErr == nil {
		state.event(run.ID, "plan_updated", map[string]any{"items": state.Plan, "pendingTitles": cloudAgentPendingPlanItems(state.Plan)})
	}
	if call.Function.Name == "ask_user" && toolErr == nil {
		payload, _ := result.(map[string]any)
		state.event(run.ID, "user_question", payload)
		cloudAgentRecordToolResult(current, state, call, result, nil)
		skipRemainingCloudAgentCalls(run.ID, state)
		current.Status = "completed"
		return saveCloudAgentToolCheckpoint(current, state, outcome)
	}
	if call.Function.Name == "finish_run" && toolErr == nil {
		if handled, err := s.settleCloudAgentFinishRun(tc, current, result); handled {
			return err
		}
	}
	// 基础设施错误必须让整个事务回滚，不能降级成"工具失败回执"后照常提交：
	// 画布写入与 recorder 共用本事务，recorder 失败时若仍提交，就会出现
	// "画布已改 + 失败回执"的不一致状态（Codex 评审指出）。
	// 只有已知的业务拒绝才作为回执交回模型自纠。
	// Lease errors must also roll back here; the outer call wrapper records
	// their business receipt only after this transaction has been undone.
	if toolErr != nil && !cloudAgentToolErrorIsBusiness(toolErr) {
		return toolErr
	}
	cloudAgentRecordToolResult(current, state, call, result, toolErr)
	return saveCloudAgentToolCheckpoint(current, state, outcome)
}

// saveCloudAgentToolCheckpoint 是检查点事务里唯一的成功保存出口：只有工具无错、
// 结算走到保存这一步，才把门面游标写进 state（cloudAgentSave 会序列化 state）。
// 失败/回滚路径不经过这里，因此不会推进游标，也不会碰 state.Calls。
func saveCloudAgentToolCheckpoint(current *model.CloudAgentExecution, state *cloudAgentRuntime, outcome cloudAgentToolOutcome) error {
	if outcome.toolErr == nil && outcome.canvasPlanState != nil {
		state.CanvasPlanState = outcome.canvasPlanState
	}
	return cloudAgentSave(current, state)
}

// settleCloudAgentFinishRun 处理 finish_run 的闸门结果；handled 为 false 时按普通工具回执记录。
func (s *Service) settleCloudAgentFinishRun(tc *cloudAgentToolCheckpoint, current *model.CloudAgentExecution, result any) (handled bool, err error) {
	run, state, call := tc.run, tc.state, tc.call
	// 闸门通过：summary 就是本轮唯一一次最终答复，本轮就此结束。
	if cloudAgentFinishRunAccepted(result) {
		if tc.finishContinuation != nil && tc.finishBatch != nil {
			requestJSON, err := json.Marshal(state.Request)
			if err != nil {
				return true, err
			}
			batch, err := tc.repo.ArmAgentGenerationBatch(run.UserID, tc.finishBatch.ID, tc.finishContinuation.When, tc.finishContinuation.Instruction, string(requestJSON))
			if err != nil {
				return true, err
			}
			tc.finishBatch = batch
		} else if tc.repo != nil {
			if batch, lookupErr := tc.repo.AgentGenerationBatchBySourceRun(run.UserID, run.ID); lookupErr == nil && batch.Status == model.AgentGenerationBatchCollecting {
				if err := tc.repo.DetachAgentGenerationBatch(run.UserID, batch.ID); err != nil {
					return true, err
				}
			}
		}
		err := cloudAgentCompleteByFinishRun(current, state, run.ID, call, result)
		if err == nil {
			s.RecordObservability(observability.Event{TaskID: run.ActiveTaskID, RunID: run.ID, TraceID: run.ID, Kind: observability.KindTask, Status: observability.StatusCompleted, EndedAt: time.Now().UTC()})
		}
		return true, err
	}
	// 申请收尾用的次数也已用尽：与"纯文本收尾"走同一条终止路径。
	if cloudAgentFinishRunExhausted(result) {
		block := cloudAgentEvaluateCompletion(state)
		block.Attempt = state.CompletionNudgeAttempt
		cloudAgentRecordToolResult(current, state, call, result, nil)
		if err := cloudAgentFailBlockedCompletion(current, state, run.ID, block); err != nil {
			return true, err
		}
		// 终止的 source run 不会再登记续接：同一事务里关闭仍在 collecting 的批次。
		return true, s.detachTerminatedGenerationBatch(tc.repo, run.UserID, run.ID)
	}
	return false, nil
}
