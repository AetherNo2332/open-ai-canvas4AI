// canvas 调试 CLI 的窄入口：它是独立于模型循环的窗口，但调用的 tool 与 bash
// 都走 agent 同一条执行链——审批闸门、canvascommand 门面、canonical tool message
// 投影都不另造第二套。
//
// 与旧形态的差别：这里为 CLI 建立一个真实但轻量的 canvas-agent 运行身份
// （engine=canvas-cli，不进 Pi worker 领取链），RuntimeRunID 就是该 run 的 ID。
// 因此工具回执有会话归属，审批也直接复用 4AI 的运行审批状态机。
package app

import (
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// canvasCLICommandMaxRunes 与 Agent 的 prompt 上限对齐（cloud_agent.go 的 16000 rune）。
const canvasCLICommandMaxRunes = 16000

// canvasCLIEngine 让 CLI run 与 Pi worker 的领取条件（engine=pi AND status=queued）
// 天然隔离：CLI 会话不需要模型步，只在用户提交命令时推进一次工具调用。
const canvasCLIEngine = "canvas-cli"

// CanvasCLIResult 是一次 CLI 命令的回执。Receipt 是 canonical tool message 的
// content 原文（等待审批等控制态除外），终端所见即 Agent 工具消息所发。
type CanvasCLIResult struct {
	SessionID  string `json:"sessionId"`
	Receipt    string `json:"receipt"`
	Status     string `json:"status,omitempty"`
	ApprovalID string `json:"approvalId,omitempty"`
	RunID      string `json:"runId,omitempty"`
}

// ExecuteCanvasCommand 执行一条用户手写的 canvas 命令或工具调用。
//
// sessionID 为空时新建轻量 CLI 会话；非空时按用户 + 画布归属恢复同一会话，
// 让审批后的续接与命令历史都落在同一个 run 身份上。
func (s *Service) ExecuteCanvasCommand(userID, canvasID, sessionID, command string) (CanvasCLIResult, error) {
	canvasID = strings.TrimSpace(canvasID)
	if canvasID == "" {
		return CanvasCLIResult{}, BadAuthRequest("CLI 必须绑定画布：canvasId 不能为空")
	}
	if utf8.RuneCountInString(command) > canvasCLICommandMaxRunes {
		return CanvasCLIResult{}, BadAuthRequest("命令过长，最多 16000 个字符")
	}
	_, err := s.repo.CanvasProjectForUser(userID, canvasID)
	if err != nil {
		return CanvasCLIResult{}, NotFound("画布不存在或无权访问")
	}

	// 元命令（tools / tool schema）不调用工具，但同样挂到会话身份上。
	run, state, err := s.canvasCLISession(userID, canvasID, sessionID)
	if err != nil {
		return CanvasCLIResult{}, err
	}
	if receipt, handled, metaErr := canvasCLIToolMeta(command); handled {
		if metaErr != nil {
			return CanvasCLIResult{}, metaErr
		}
		return CanvasCLIResult{SessionID: run.ID, Receipt: receipt, Status: "ok"}, nil
	}

	call, ok, callErr := canvasCLICall(command)
	if !ok {
		return CanvasCLIResult{}, callErr
	}
	return s.canvasCLIDispatch(run, state, call)
}

// canvasCLISession 建立或恢复 CLI 会话身份。恢复时校验 engine 与画布归属，
// 绝不把普通 Agent run 当成 CLI 会话来用。
func (s *Service) canvasCLISession(userID, canvasID, sessionID string) (*model.CloudAgentExecution, *cloudAgentRuntime, error) {
	if sessionID != "" {
		run, err := s.repo.CloudAgent(userID, sessionID)
		if err != nil {
			return nil, nil, NotFound("CLI 会话不存在或无权访问")
		}
		if run.Engine != canvasCLIEngine || run.CanvasID != canvasID {
			return nil, nil, NotFound("CLI 会话不属于当前画布")
		}
		state, err := cloudAgentDecodeForExecution(run)
		if err != nil {
			return nil, nil, err
		}
		return run, &state, nil
	}

	sessionKey := canvasCLIEngine + "-" + newID()
	id := cloudAgentID(userID, sessionKey)
	state, err := s.newCanvasCLIState(userID, canvasID, id, sessionKey)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	run := &model.CloudAgentExecution{
		ID: id, UserID: userID, CanvasID: canvasID, Engine: canvasCLIEngine,
		Status: "completed", Title: "Canvas CLI", Revision: 1,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := cloudAgentSave(run, state); err != nil {
		return nil, nil, err
	}
	if err := s.repo.EnsureCloudAgent(run); err != nil {
		return nil, nil, err
	}
	return run, state, nil
}

// newCanvasCLIState 复用 4AI 的请求、策略快照与检查点构造器，只填 CLI 会话必需的身份。
// 这里不写模型任务、不预留积分、不注入任何模型可见的令牌字段。
func (s *Service) newCanvasCLIState(userID, canvasID, id, sessionKey string) (*cloudAgentRuntime, error) {
	req := CloudAgentRequest{
		CanvasID: canvasID, Prompt: "canvas CLI 调试会话", PermissionMode: "auto",
		ContextScope: []string{"canvas"}, LogicalModelID: canvasCLIEngine,
		IdempotencyKey: sessionKey,
	}
	req.Budget.MaxCredits = 1
	if err := validateCloudAgentRequest(&req); err != nil {
		return nil, err
	}
	_, policy, err := compileCloudAgentPoliciesForRuntime(req, nil, "", cloudAgentSkillRuntimeNative)
	if err != nil {
		return nil, err
	}
	return &cloudAgentRuntime{
		RuntimeRunID: id, Request: req, Policy: policy,
		Decisions: map[string]string{}, Events: []CloudAgentEvent{},
		// 占位任务 ID 只用来满足检查点身份不变式；CLI 不创建模型任务、不扣费。
		TaskIDs:           []string{id},
		PlaceholderTaskID: id,
		Canonical:         cloudAgentCanonicalWithTools("", nil, req.Prompt, req, compileCloudAgentTools(req)),
	}, nil
}

// canvasCLIDispatch 把一次 CLI 调用交给 agent 同一条分派链。
//
// routeCloudAgentToolCall 与 agent 的 executeCloudAgentToolCallAttempt 共用审批闸门、
// canvascommand 门面与 cloudAgentToolResult 投影；CLI 只省去模型专属的准入预检。
// 命令由人手写、不携带版本令牌：canvas 命令面不做任何令牌注入，新鲜度完全由
// 服务端读账本（cloudAgentReadLedger + revision CAS）判定。
func (s *Service) canvasCLIDispatch(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall) (CanvasCLIResult, error) {
	if state.Approval != nil && state.Approval.Decision == "reject" {
		return CanvasCLIResult{
			SessionID: run.ID, RunID: run.ID, Status: "rejected",
			Receipt: `{"status":"rejected","message":"本次操作已拒绝，未执行"}`,
		}, nil
	}
	if state.Approval != nil && state.Approval.Decision == "" {
		return canvasCLIPending(run, state.Approval), nil
	}
	// 审批通过后由下一次 CLI 调用续接已批准的调用，不重发、不改参数。
	if state.Approval != nil && state.Approval.Decision == "approve" {
		approved := state.Approval.Call
		// 审批卡里的调用 ID 由服务端在准备期确定；用户重发同一命令时 CLI 会发新 ID，
		// 因此只比对工具名与参数，执行仍用已批准的那一条。
		if approved.Function.Name != call.Function.Name || approved.Function.Arguments != call.Function.Arguments {
			return CanvasCLIResult{}, BadAuthRequest("待执行操作与本次命令不一致，请重新输入确认")
		}
		call = approved
	}
	state.Calls = []cloudAgentCall{call}
	state.CallIndex = 0
	state.Canonical.Messages = nil
	run.Status = "running" // 仅用于分派入口的运行态守卫；持久化由共用闸门负责。
	execCall := call
	var tokenErr error
	if cloudAgentWriteCall(call) {
		execCall, tokenErr = cloudAgentCallWithServerToken(state, call)
	}
	var dispatchErr error
	if tokenErr != nil {
		dispatchErr = s.recordCloudAgentToolReceipt(run, state, call, nil, tokenErr)
	} else {
		dispatchErr = s.routeCloudAgentToolCall(run, state, execCall, true)
	}
	if dispatchErr != nil {
		return CanvasCLIResult{}, dispatchErr
	}
	if state.Approval != nil && state.Approval.Decision == "" {
		return canvasCLIPending(run, state.Approval), nil
	}
	content := canvasCLICanonicalToolContent(state, call.ID)
	if content == "" {
		// 没有 canonical tool message 说明这条命令未进入执行出口，按业务拒绝回执。
		content = canvasCLIReceipt(call.Function.Name, nil, BadAuthRequest("命令未被执行"))
	}
	if err := s.canvasCLICloseSession(run, state); err != nil {
		return CanvasCLIResult{}, err
	}
	status := "ok"
	var receipt map[string]any
	if json.Unmarshal([]byte(content), &receipt) == nil && (receipt["error"] != nil || receipt["err"] != nil) {
		status = "error"
	}
	return CanvasCLIResult{SessionID: run.ID, Receipt: content, Status: status}, nil
}

// canvasCLICloseSession 把已结束的 CLI 会话落回稳定终态；工具回执与门面游标已由
// saveCloudAgentToolCheckpoint 在同一次检查点里写入，这里只收口 run 状态。
func (s *Service) canvasCLICloseSession(run *model.CloudAgentExecution, state *cloudAgentRuntime) error {
	// 共用闸门已经在检查点事务里推进过 revision；重读后再收口，避免拿旧 revision 撞 CAS。
	latest, err := s.repo.CloudAgent(run.UserID, run.ID)
	if err != nil {
		return err
	}
	return s.repo.MutateCloudAgent(run.UserID, run.ID, latest.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		current.Status = "completed"
		return cloudAgentSave(current, state)
	})
}

// canvasCLIPending 是等待审批时的控制态回执，不是工具消息：此时工具尚未执行，
// canonical tool message 按设计不产生。审批本身完全走 4AI 原有卡片与决定接口。
func canvasCLIPending(run *model.CloudAgentExecution, approval *cloudAgentApproval) CanvasCLIResult {
	encoded, err := json.Marshal(map[string]any{
		"status": "waiting_approval", "approvalId": approval.ID,
		"preview": approval.Preview, "message": "本次操作需要审批；请在 Agent 审批卡片确认后用同一会话重发命令",
	})
	if err != nil {
		encoded = []byte(`{"status":"waiting_approval","message":"本次操作需要审批"}`)
	}
	return CanvasCLIResult{SessionID: run.ID, RunID: run.ID, Status: "waiting_approval", ApprovalID: approval.ID, Receipt: string(encoded)}
}

// canvasCLIReceipt 是 CLI 侧调用统一投影出口的薄封装；canonical tool message 与
// 终端输出都经 cloudAgentReceiptForAgent，二者逐字同源。
func canvasCLIReceipt(toolName string, result any, err error) string {
	encoded, marshalErr := json.Marshal(cloudAgentReceiptForAgent(toolName, result, err))
	if marshalErr != nil {
		return `{"error":"工具执行失败，请检查输入或稍后重试"}`
	}
	return string(encoded)
}

// canvasCLICall 把一行输入解析成工具调用：工具名走工具面，其余走 canvas 命令面。
func canvasCLICall(command string) (cloudAgentCall, bool, error) {
	trimmed := strings.TrimSpace(command)
	if trimmed == "" {
		return cloudAgentCall{}, false, BadAuthRequest("命令不能为空")
	}
	if invocation, ok := canvasCLIResolveToolInvocation(trimmed); ok {
		call, err := newCanvasCLIToolCall(invocation)
		return call, err == nil, err
	}
	arguments, err := json.Marshal(map[string]string{"command": trimmed})
	if err != nil {
		return cloudAgentCall{}, false, err
	}
	call := cloudAgentCall{ID: canvasCLINextCallID()}
	call.Function.Name = "canvas"
	call.Function.Arguments = string(arguments)
	return call, true, nil
}

// canvasCLINextCallID 用现有发号源，不硬编码 canvas-cli-1。
func canvasCLINextCallID() string {
	return "cli-" + newID()
}
