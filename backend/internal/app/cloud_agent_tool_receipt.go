package app

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/canvascommand/execute"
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
	request.subagent = state.Subagent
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

// 模型边界的版本令牌清洗。内部实现（读账本、写前置校验、版本链、UI 事件）允许
// 继续携带令牌；只有进入 Canonical.Messages 的那一份被剥离，并把令牌值静默记到
// ServerSnapshotHashes 供写调用执行时注入。权威始终在服务端读账本。
var cloudAgentModelTokenKeys = map[string]bool{
	"snapshot": true, "snapshothash": true, "beforesnapshothash": true,
	"aftersnapshothash": true, "canvassnapshothash": true, "mediasnapshothash": true,
	"expectedscenehash": true, "scenehash": true,
}

// cloudAgentTokenKeyName 把键归一成只看字母的形态，兼容 camelCase / snake_case / 大小写变体。
func cloudAgentTokenKeyName(key string) string {
	var out strings.Builder
	for _, r := range strings.ToLower(key) {
		if r >= 'a' && r <= 'z' {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func cloudAgentIsModelTokenKey(key string) bool {
	return cloudAgentModelTokenKeys[cloudAgentTokenKeyName(key)]
}

// 文本里的令牌形态（含 stale_snapshot 这类 issue 名）也属于模型可见面，统一抹掉。
var cloudAgentTokenInText = regexp.MustCompile(`(?i)[A-Za-z0-9_]*snapshot[A-Za-z0-9_]*`)
var cloudAgentRepeatedSpace = regexp.MustCompile(` {2,}`)

func cloudAgentScrubTokenText(text string) string {
	cleaned := cloudAgentTokenInText.ReplaceAllString(text, "")
	cleaned = strings.ReplaceAll(cleaned, "版本令牌", "")
	return strings.TrimSpace(cloudAgentRepeatedSpace.ReplaceAllString(cleaned, " "))
}

// cloudAgentScrubModelValue 递归剥离所有版本令牌键，并顺带清理字符串值里的令牌字样。
// 嵌套令牌一律只剥离不记账；顶层令牌由 cloudAgentRecordTopLevelTokens 静默记录。
func cloudAgentScrubModelValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			if cloudAgentIsModelTokenKey(key) {
				continue
			}
			out[key] = cloudAgentScrubModelValue(item)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = cloudAgentScrubModelValue(item)
		}
		return out
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for index, item := range typed {
			out[index] = cloudAgentScrubModelValue(item).(map[string]any)
		}
		return out
	case string:
		return cloudAgentScrubTokenText(typed)
	default:
		return value
	}
}

// cloudAgentRecordTopLevelTokens 在剥离前静默记下该工具交付的令牌值。
func cloudAgentRecordTopLevelTokens(state *cloudAgentRuntime, fields map[string]any) {
	if state == nil {
		return
	}
	for key, item := range fields {
		name := cloudAgentTokenKeyName(key)
		if name == "snapshot" || !cloudAgentModelTokenKeys[name] {
			continue
		}
		text, ok := item.(string)
		if !ok || strings.TrimSpace(text) == "" || strings.HasPrefix(text, "<") ||
			cloudAgentTokenKeyName(text) == name {
			continue
		}
		if state.ServerSnapshotHashes == nil {
			state.ServerSnapshotHashes = map[string]string{}
		}
		state.ServerSnapshotHashes[name] = text
	}
}

// cloudAgentRewriteModelStale 把"快照过期"的模型可见错误换成语义提示：模型不需要知道
// 令牌字段名，只要知道要重读目标再提交。内部错误类型与事件载荷保持原样。
func cloudAgentRewriteModelStale(fields map[string]any, issue string) map[string]any {
	clean := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		switch key {
		case "field", "issue", "guidance", "parameters", "argumentHints", "exampleArguments", "retryArgumentsPatch":
			continue
		}
		clean[key] = value
	}
	clean["requiredAction"] = "reread"
	if issue == "reread_required" {
		clean["message"] = cloudAgentRereadTargetMessage
	} else {
		clean["message"] = "目标内容已被其他改动更新，请重新读取后重试"
	}
	return clean
}

// agentReceiptProjector 是模型视界的精简规则：handled=false 表示这条规则不认识
// 该回执，交给下一条 / 通用递归。规则只收在这张表里，序列化出口与内部对象都不动。
type agentReceiptProjector func(toolName string, value any) (projected any, handled bool)

// cloudAgentReceiptProjectors 是全部精简规则的单一真相源。新增 / 调整规则只加改这里。
var cloudAgentReceiptProjectors = []agentReceiptProjector{
	projectCanvasNewReceipt,
}

func projectAgentReceiptForModel(toolName string, value any) (any, bool) {
	for _, projector := range cloudAgentReceiptProjectors {
		if projected, handled := projector(toolName, value); handled {
			return projected, true
		}
	}
	return nil, false
}

// projectCanvasNewReceipt 只认 canvas 命令回执：把 new 的内部字段信封投影成
// writtenFields / defaultFields，显式值与整份渲染正文都不进模型视界。
// 没带信封的回执交回通用链路，避免影响其它工具与非 new 命令。
func projectCanvasNewReceipt(toolName string, value any) (any, bool) {
	if toolName != cloudAgentCanvasToolName {
		return nil, false
	}
	switch typed := value.(type) {
	case execute.Receipt:
		out := canvasNewReceiptMap(map[string]any{}, typed.Output)
		out["steps"] = projectCanvasNewStepValue(typed.Steps)
		if typed.Summary != "" {
			out["summary"] = typed.Summary
		}
		if typed.Error != "" {
			out["error"] = typed.Error
		}
		return out, true
	case *execute.Receipt:
		if typed == nil {
			return nil, false
		}
		return projectCanvasNewReceipt(toolName, *typed)
	case map[string]any:
		output, _ := typed["output"].(string)
		steps := typed["steps"]
		if !canvasNewReceiptHasEnvelope(output) && !canvasNewReceiptHasEnvelope(steps) {
			return nil, false
		}
		out := make(map[string]any, len(typed)+2)
		for key, item := range typed {
			if key != "output" && key != "steps" {
				out[key] = item
			}
		}
		out = canvasNewReceiptMap(out, output)
		if _, exists := typed["steps"]; exists {
			out["steps"] = projectCanvasNewStepValue(steps)
		}
		return out, true
	default:
		return nil, false
	}
}

// canvasNewReceiptMap 把一条 output 拆成「首行 + writtenFields + defaultFields」，
// 60 rune 截断与标题剔除都在这里，源侧不参与显示口径。
func canvasNewReceiptMap(out map[string]any, output string) map[string]any {
	projected, written, defaults := canvasNewReceiptFields(output)
	out["output"] = projected
	if len(written) > 0 {
		out["writtenFields"] = written
	}
	if len(defaults) > 0 {
		out["defaultFields"] = defaults
	}
	return out
}

// canvasNewReceiptFields 剥掉输出里的内部信封，返回面向模型的首行与两份清单。
func canvasNewReceiptFields(output string) (string, []string, []string) {
	var written, defaults []string
	kept := make([]string, 0, 1)
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, canvasNewReceiptMarker) {
			kept = append(kept, line)
			continue
		}
		envelope := canvasNewFieldEnvelope{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, canvasNewReceiptMarker)), &envelope); err != nil {
			continue
		}
		for _, field := range envelope.Fields {
			name := strings.TrimSpace(field.Name)
			if name == "" || name == "title" || strings.HasPrefix(name, "title.") || strings.Contains(name, "=") {
				continue
			}
			if field.Explicit {
				// 显式字段只报名字：值是调用方刚写进去的，回显即重复计费。
				written = append(written, name)
				continue
			}
			value := strings.TrimSpace(strings.ReplaceAll(field.Value, "\r", ""))
			value = strings.ReplaceAll(value, "\n", " / ")
			if value == "" {
				continue
			}
			defaults = append(defaults, name+"="+truncateRunes(value, canvasNewFieldReceiptRunes))
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), written, defaults
}

// canvasNewReceiptHasEnvelope 递归报告值里是否带 new 字段信封。
func canvasNewReceiptHasEnvelope(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.Contains(typed, canvasNewReceiptMarker)
	case execute.Receipt:
		return canvasNewReceiptHasEnvelope(typed.Output) || canvasNewReceiptHasEnvelope(typed.Steps)
	case map[string]any:
		for _, item := range typed {
			if canvasNewReceiptHasEnvelope(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if canvasNewReceiptHasEnvelope(item) {
				return true
			}
		}
	case []execute.OpResult:
		for _, item := range typed {
			if canvasNewReceiptHasEnvelope(item.Output) {
				return true
			}
		}
	}
	return false
}

// projectCanvasNewStepValue 递归投影 program 批量回执：steps 里可能是结构体、
// map 或嵌套 result，不能只裁顶层。
func projectCanvasNewStepValue(value any) any {
	switch typed := value.(type) {
	case execute.OpResult:
		// new 步骤的命令原文含 heredoc / --prompt 值，回显即重复计费：投影后不保留 command。
		entry := map[string]any{"name": typed.Name, "status": typed.Status}
		if !canvasNewReceiptHasEnvelope(typed.Output) {
			entry["command"] = typed.Source
		}
		entry = canvasNewReceiptMap(entry, typed.Output)
		if typed.Error != "" {
			entry["error"] = typed.Error
		}
		return entry
	case []execute.OpResult:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = projectCanvasNewStepValue(item)
		}
		return out
	case map[string]any:
		hasEnvelope := canvasNewReceiptHasEnvelope(typed["output"]) || canvasNewReceiptHasEnvelope(typed["result"])
		out := make(map[string]any, len(typed)+2)
		for key, item := range typed {
			if hasEnvelope && (key == "command" || key == "source") {
				continue
			}
			switch key {
			case "output":
				out = canvasNewReceiptMap(out, stringValue(item))
			case "result":
				out[key] = projectCanvasNewStepValue(item)
			default:
				out[key] = item
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = projectCanvasNewStepValue(item)
		}
		return out
	default:
		return value
	}
}

// cloudAgentModelToolResult 是"面向模型的那一份"工具结果。
//
// 审批卡明细是写给人看的，而且已经通过 approval_requested 事件进了 SSE/界面；
// 进入模型历史的工具结果只保留模型真正需要的东西：发生了什么、哪个节点。
// 所有版本令牌在这里被剥离，令牌值只留在服务端的 ServerSnapshotHashes。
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
func cloudAgentScrubModelToolResult(state *cloudAgentRuntime, toolName string, result any) any {
	if projected, handled := projectAgentReceiptForModel(toolName, result); handled {
		result = projected
	}
	fields, ok := result.(map[string]any)
	if !ok {
		return cloudAgentScrubModelValue(result)
	}
	fields = cloudAgentWithoutModelHiddenFields(toolName, fields)
	issue, _ := fields["issue"].(string)
	field, _ := fields["field"].(string)
	errorClass, _ := fields["errorClass"].(string)
	requiredAction, _ := fields["requiredAction"].(string)
	if issue == "stale_snapshot" || issue == "reread_required" ||
		cloudAgentIsModelTokenKey(field) ||
		(errorClass == cloudAgentToolErrorStateConflict && requiredAction == "reread_canvas") {
		return cloudAgentScrubModelValue(cloudAgentRewriteModelStale(fields, issue))
	}
	cloudAgentRecordTopLevelTokens(state, fields)
	fields = cloudAgentScrubModelValue(fields).(map[string]any)
	preview, hasPreview := fields["preview"]
	if !hasPreview {
		return fields
	}
	receipt := make(map[string]any, len(fields)+2)
	for key, value := range fields {
		if key == "preview" {
			continue
		}
		receipt[key] = value
	}
	// 审批卡文案是写给人看的（"准备…批准后才会写入画布"）。模型收到的这份工具结果只在写入
	// 真正发生后才会产生，所以必须给出结果口径，否则模型会以为还在等审批并反复重读重试。
	if cloudAgentCanvasWriteTool(toolName) {
		receipt["applied"] = true
		receipt["outcome"] = "本次画布操作已执行；每个模型步骤最多一个写入/生成调用，继续新操作前按需读取目标字段，不要仅凭回执断言当前内容"
		if fields["replayed"] == true {
			receipt["outcome"] = "这是该批次已提交的历史回执，本次没有重复写入或再次申请审批；继续新批次前按需读取目标字段和查缺，不能据历史回执断言当前内容未被人工修改"
		}
		if item := cloudAgentReceiptItemSummary(preview); item != "" {
			receipt["summary"] = item
		}
	}
	receipt["previewOmitted"] = true
	receipt["previewNote"] = "审批卡明细只发给用户；本回执保留变更条目与 nodeId"
	return receipt
}

// cloudAgentRereadTargetMessage 是"服务端没有记录可注入"时的语义错误；不出现任何令牌字段名。
const cloudAgentRereadTargetMessage = "请先读取目标画布/节点后再提交本次写入"

// cloudAgentReceiptItemSummary 取审批预览里面向节点的短句（"修改分镜脚本《…》"），
// 它描述的是发生了什么，而不是"准备做什么"。
func cloudAgentReceiptItemSummary(preview any) string {
	value, ok := preview.(cloudAgentApprovalPreview)
	if !ok || len(value.Items) == 0 {
		return ""
	}
	return strings.TrimSpace(value.Items[0].Summary)
}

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
