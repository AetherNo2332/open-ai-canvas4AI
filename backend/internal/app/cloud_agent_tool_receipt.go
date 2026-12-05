package app

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/agentreceipt"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// Only expose known failure categories; raw provider errors can contain URLs and credentials.
func cloudAgentModelFailure(task *model.Task) (string, string) {
	detail, reason := "模型任务未成功", "model_task_failed"
	if diagnostic := taskExecutionDiagnostic(task); diagnostic != nil && diagnostic.Code == string(ReasonUpstreamDNSFailed) {
		return "模型服务域名解析失败，请检查渠道域名和后端 DNS 配置；本轮已停止。请在任务中心检查模型任务 " + task.ID, string(ReasonUpstreamDNSFailed)
	}
	raw := strings.ToLower(task.Error)
	switch {
	case strings.Contains(task.Error, "没有返回内容"):
		// 思考模型的典型失败：整个输出预算被推理吃掉，正文与工具调用皆空。
		detail, reason = "上游连续返回空内容（通常是思考占满输出预算）；已自动关思考并放大预算重试仍失败，建议换用非思考模型或调小上下文", "model_empty_output"
	case strings.Contains(task.Error, cloudAgentStepTimeoutError):
		detail, reason = "Agent 超时失败：单步模型调用超过执行时限", "model_step_timeout"
	case cloudAgentStreamStalled(task):
		// 中转在流内回报的空闲断流，不是本服务的超时；已自动重试过一次。
		detail, reason = "模型中转在生成中途断开（长时间没有输出，超过中转的空闲时限）；已自动重试一次仍失败，可调大中转空闲超时，或让 Agent 把大写入拆小", "model_stream_stalled"
	case strings.Contains(raw, "connection reset by peer"):
		detail, reason = "模型连接被对端或中间网络设备重置", "model_connection_reset"
	case strings.Contains(raw, "timeout"), strings.Contains(raw, "deadline exceeded"):
		detail, reason = "Agent 超时失败：模型请求超时", "model_request_timeout"
	case strings.Contains(raw, "connection refused"):
		detail, reason = "无法连接模型服务（连接被拒绝）", "model_connection_refused"
	}
	return detail + "；本轮已停止。请在任务中心检查模型任务 " + task.ID, reason
}

func cloudAgentSafeToolError(err error) string {
	if err == nil {
		return ""
	}
	var lease *repository.CanvasEditLeaseError
	if errors.As(err, &lease) {
		if lease.Reason == "node_locked" {
			return "用户正在编辑该节点（nodeId=" + lease.NodeID + "）；本次写入未生效，请等待用户编辑结束后重读画布再试，或先处理其他节点"
		}
		return "节点编辑租约冲突；请保留当前工作，等待编辑结束或重新获取有效证明后再操作"
	}
	var readLoopErr *cloudAgentReadLoopError
	if errors.As(err, &readLoopErr) {
		return readLoopErr.Error()
	}
	var appErr *AppError
	if errors.As(err, &appErr) && appErr != nil {
		message := strings.TrimSpace(appErr.Message)
		if cloudAgentSafeUserMessage(message) {
			return message
		}
	}
	return "工具执行失败，请检查输入或稍后重试"
}

func cloudAgentSafeUserMessage(message string) bool {
	if message == "" || !utf8.ValidString(message) || strings.ContainsAny(message, "\x00\r\n") || utf8.RuneCountInString(message) > 240 {
		return false
	}
	lower := strings.ToLower(message)
	for _, marker := range []string{
		"http://", "https://", "ftp://", "file://", "authorization", "cookie", "secret", "token", "api_key", "apikey", "x-api-key",
		"/var/", "/tmp/", "\\", "stack trace", "traceback", " at ", "sql:", "sqlite", "postgres",
	} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	return true
}

// cloudAgentSafeMediaTaskError preserves a short, user-facing task diagnostic
// while refusing provider details that commonly contain URLs, credentials, or
// internal request metadata. Task.Error is not a safe presentation field.
func cloudAgentSafeMediaTaskError(task *model.Task) string {
	if task == nil {
		return "媒体任务未成功"
	}
	detail := strings.TrimSpace(task.Error)
	if detail == "" || !utf8.ValidString(detail) || strings.ContainsAny(detail, "\r\n\x00") {
		return "媒体任务未成功"
	}
	lower := strings.ToLower(detail)
	for _, marker := range []string{
		"http://", "https://", "ftp://", "authorization", "cookie", "secret", "token", "api_key", "apikey", "x-api-key",
	} {
		if strings.Contains(lower, marker) {
			return "媒体任务未成功"
		}
	}
	runes := []rune(detail)
	if len(runes) > 240 {
		detail = string(runes[:240]) + "…"
	}
	return detail
}

// cloudAgentReadOnlyDirectorWrite：只读配置仍列出 director（仅 action=read），写 action 必须拒绝。
func cloudAgentReadOnlyDirectorWrite(state *cloudAgentRuntime, call cloudAgentCall) bool {
	return call.Function.Name == cloudAgentDirectorTool && cloudAgentRunReadOnly(state) && cloudAgentWriteCall(call)
}

// cloudAgentCallPermitted 判断当前权限下这次调用能否执行，审批决定与执行前检查共用同一规则。
func cloudAgentCallPermitted(state *cloudAgentRuntime, call cloudAgentCall) bool {
	request := state.Request

	return cloudAgentToolAllowed(request, call.Function.Name) && !cloudAgentReadOnlyDirectorWrite(state, call)
}

// cloudAgentModelHiddenFields 列出只供界面、版本链与审计使用、模型不会回传给任何工具参数的字段。
// C 类内部 hash 字段（canvasSnapshotHash / beforeCanvasSnapshotHash / beforeSnapshotHash）在此处隐藏：
// 它们即使仍由旧回执携带，也不得回流给模型；这里只从模型那份里去掉。
var cloudAgentModelHiddenFields = map[string][]string{
	// 导演写入结果仍可能携带内部快照字段（见 director tool）；防御性隐藏，避免回流模型。
	cloudAgentDirectorTool: {"canvasId", "canvasSnapshotHash", "beforeCanvasSnapshotHash"},
	// 撤销/重做的 operationId 是写入记录行 ID，没有工具接收它。
	"canvas_undo": {"operationId", "canvasId"},
	"canvas_redo": {"operationId", "canvasId"},
}

func cloudAgentWithoutModelHiddenFields(toolName string, fields map[string]any) map[string]any {
	hidden := cloudAgentModelHiddenFields[toolName]
	if cloudAgentCanvasWriteTool(toolName) {
		// canvasId 是本轮唯一画布；beforeSnapshotHash 是仍可能残留在旧结果里的内部字段，防御性隐藏。
		hidden = append(append([]string{}, hidden...), "canvasId", "beforeSnapshotHash")
	}
	present := false
	for _, key := range hidden {
		if _, ok := fields[key]; ok {
			present = true
			break
		}
	}
	if !present {
		return fields
	}
	trimmed := make(map[string]any, len(fields))
	for key, value := range fields {
		trimmed[key] = value
	}
	for _, key := range hidden {
		delete(trimmed, key)
	}
	return trimmed
}

func cloudAgentModelToolResult(toolName string, result any) any {
	return cloudAgentScrubModelToolResult(nil, toolName, result)
}

// cloudAgentReceiptForAgent 是 Agent 视界的唯一投影出口：canonical tool message
// 与 CLI 终端输出都必须经它（或带运行态的 withState 变体），终端所见即工具消息所发。
// err 只在这里补一条脱敏后的错误事实，不把原始错误文本带进视界。
func cloudAgentReceiptForAgent(toolName string, result any, err error) any {
	return cloudAgentReceiptForAgentWithState(nil, toolName, result, err)
}

// cloudAgentReceiptForAgentWithState 与无状态版的唯一差别是会静默记账顶层令牌，
// 供真实运行的可执行 clone 注入使用；裁剪规则两张出口共用同一张 projector 表。
func cloudAgentReceiptForAgentWithState(state *cloudAgentRuntime, toolName string, result any, err error) any {
	if err != nil {
		fields, ok := result.(map[string]any)
		if !ok || fields == nil {
			fields = map[string]any{}
		}
		detail := make(map[string]any, len(fields)+1)
		for key, value := range fields {
			detail[key] = value
		}
		if _, exists := detail["error"]; !exists {
			detail["error"] = cloudAgentSafeToolError(err)
		}
		result = detail
	}
	return cloudAgentScrubModelToolResult(state, toolName, result)
}

// cloudAgentScrubModelToolResult 是真正挂在运行态上的入口：state 非空时顺带静默记账。
// L2 安全职责（隐藏字段、令牌记账、陈旧改写、递归清洗）留在本函数；给模型看的
// 回执形态委托给 agentreceipt 契约层，按工具族收口。
func cloudAgentScrubModelToolResult(state *cloudAgentRuntime, toolName string, result any) any {
	// 强类型回执先经契约层委托投影转成中性结构，L2 才能递归脱敏。
	result = agentreceipt.DefaultRegistry().Delegate(toolName, result)
	fields, ok := result.(map[string]any)
	if !ok {
		return agentreceipt.DefaultRegistry().Project(toolName, cloudAgentScrubModelValue(result))
	}
	fields = cloudAgentWithoutModelHiddenFields(toolName, fields)
	issue, _ := fields["issue"].(string)
	field, _ := fields["field"].(string)
	errorClass, _ := fields["errorClass"].(string)
	requiredAction, _ := fields["requiredAction"].(string)
	if issue == "stale_snapshot" || issue == "reread_required" ||
		(cloudAgentIsModelTokenKey(field) && issue != "unknown_field") ||
		(errorClass == cloudAgentToolErrorStateConflict && requiredAction == "reread_canvas") {
		rewritten := cloudAgentScrubModelValue(cloudAgentRewriteModelStale(fields, issue))
		return agentreceipt.DefaultRegistry().Project(toolName, rewritten)
	}
	if toolName == cloudAgentDirectorTool {
		cloudAgentRecordDirectorRead(state, fields)
	} else {
		cloudAgentRecordTopLevelTokens(state, fields)
	}
	fields = cloudAgentScrubModelValue(fields).(map[string]any)
	_, hasPreview := fields["preview"]
	if !hasPreview {
		return agentreceipt.DefaultRegistry().Project(toolName, fields)
	}
	receipt := make(map[string]any, len(fields)+1)
	for key, value := range fields {
		if key == "preview" {
			continue
		}
		receipt[key] = value
	}
	receipt["previewOmitted"] = true
	return agentreceipt.DefaultRegistry().Project(toolName, receipt)
}

// cloudAgentRereadTargetMessage 是"服务端没有记录可注入"时的语义错误；不出现任何令牌字段名。
const cloudAgentRereadTargetMessage = "请先读取目标画布/节点后再提交本次写入"

// 批内 rebase 与版本链登记已整体退役：读账本负责"读时记账、写时对账"，
// 写落库由 revision CAS 串行化。服务端不再生成、缓存或回传版本令牌给模型。

// cloudAgentReadResultInContext reports whether the full cached result is still
// present in the canonical transcript. Context compaction deliberately removes old
// tool bodies, so a replay must restore the body once instead of returning a receipt
// that refers to history the model can no longer see.
func cloudAgentReadResultInContext(state *cloudAgentRuntime, result json.RawMessage) bool {
	if state == nil || len(result) == 0 {
		return false
	}
	// Unit-level callers may exercise the cache helper without constructing a
	// transcript. The real runtime always has the first tool message here.
	if len(state.Canonical.Messages) == 0 {
		return true
	}
	want := string(result)
	for _, message := range state.Canonical.Messages {
		if stringValue(message["role"]) == "tool" && stringValue(message["content"]) == want {
			return true
		}
	}
	return false
}

// cloudAgentBatchableReadTool identifies read calls that are independent of
// each other and safe to execute from one model tool-call response. Keeping
// this list limited to the cacheable read contract is important: mutations,
// approvals, user questions, media and vision calls remain ordered state
// transitions and must each retain their existing semantics.
func cloudAgentBatchableReadTool(name string) bool {
	return cloudAgentReadToolReadOnly(name)
}

func cloudAgentInvalidateReadCache(state *cloudAgentRuntime) {
	if state == nil {
		return
	}
	// Canvas writes invalidate only canvas projections. Skill documents and
	// the model catalog remain valid, avoiding unrelated repeated reads.
	for key := range state.ToolReadResults {
		if strings.HasPrefix(key, "canvas_get_state:") || strings.HasPrefix(key, "canvas:") || strings.HasPrefix(key, "storyboard:") || strings.HasPrefix(key, cloudAgentDirectorTool+":") {
			delete(state.ToolReadResults, key)
			delete(state.ToolReadReplays, key)
		}
	}
}

// cloudAgentToolErrorIsBusiness 判断工具错误是否可以安全地作为"业务回执"交回模型。
// 业务拒绝（参数不合法、快照冲突、权限/准入类 AppError、读循环纠错）→ true，可入回执；
// 其余（数据库/存储/事务等基础设施错误）→ false，必须向上返回以回滚事务。
func cloudAgentToolErrorIsBusiness(err error) bool {
	if err == nil {
		return false
	}
	var lease *repository.CanvasEditLeaseError
	if errors.As(err, &lease) {
		return false
	} // even if an adapter wrapped it in AppError
	var argumentErr *cloudAgentArgumentError
	if errors.As(err, &argumentErr) {
		return true
	}
	var readLoopErr *cloudAgentReadLoopError
	if errors.As(err, &readLoopErr) {
		return true
	}
	if cloudAgentSnapshotConflict(err) {
		return true
	}
	var appErr *AppError
	if errors.As(err, &appErr) && appErr != nil {
		return true
	}
	return false
}
