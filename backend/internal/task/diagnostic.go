package task

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/canvas/commands"
	"yingce/backend/internal/canvas/mediaversions"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"yingce/backend/internal/task/runtime"
)

// DiagnosticFacts 是模型可读的持久任务事实合同；canvas reads、task_get 与
// 上下文快照共用同一份字段，不允许各自另造字符串键。
type DiagnosticFacts struct {
	TaskID             string                  `json:"taskId"`
	TaskStatus         model.TaskStatus        `json:"taskStatus"`
	TaskType           string                  `json:"taskType,omitempty"`
	Operation          string                  `json:"operation,omitempty"`
	NodeID             string                  `json:"nodeId,omitempty"`
	TaskSubmitted      bool                    `json:"taskSubmitted"`
	SubmissionOutcome  string                  `json:"submissionOutcome"`
	Phase              string                  `json:"phase,omitempty"`
	DiagnosticCode     string                  `json:"diagnosticCode,omitempty"`
	FieldPath          string                  `json:"fieldPath,omitempty"`
	RetryClass         string                  `json:"retryClass,omitempty"`
	Error              string                  `json:"error,omitempty"`
	WritebackOutcome   string                  `json:"writebackOutcome,omitempty"`
	WritebackReason    string                  `json:"writebackReason,omitempty"`
	WritebackNodeID    string                  `json:"writebackNodeId,omitempty"`
	WritebackError     string                  `json:"writebackError,omitempty"`
	CancellationSource string                  `json:"cancellationSource,omitempty"`
	Billing            *DiagnosticBillingFacts `json:"billing,omitempty"`
}

// DiagnosticBillingFacts 只给模型可读的积分数与结论；订单号、微积分整数和
// 授权上限属于账务内部字段，模型不会把它们传回任何工具。
type DiagnosticBillingFacts struct {
	Status          model.BillingStatus `json:"status,omitempty"`
	ReservedCredits float64             `json:"reservedCredits"`
	ActualCredits   float64             `json:"actualCredits"`
	RefundedCredits float64             `json:"refundedCredits"`
	ChargeState     string              `json:"chargeState"`
	ChargeSummary   string              `json:"chargeSummary"`
	StateAvailable  bool                `json:"stateAvailable"`
}

// ChargeState 把账务状态收成模型可读的结论。
func ChargeState(status model.BillingStatus) (string, string) {
	switch status {
	case model.BillingStatusSettled:
		return "settled", "已结算，实际扣费以 actualCredits 为准"
	case model.BillingStatusRefunded:
		return "refunded", "已退款，本次不计入已消费"
	case model.BillingStatusReserved, model.BillingStatusRunning:
		return "pending", "仅预授权/执行中，尚未确认实际扣费"
	case model.BillingStatusUncertain:
		return "uncertain", "扣费状态待确认，不得称为已扣费"
	default:
		return "unknown", "扣费状态未知，不得称为已扣费"
	}
}

// Diagnostic 生成任务事实回执；nil 任务返回 unavailable 而不是空对象。
func Diagnostic(repo *repository.Repository, value *model.Task) map[string]any {
	if value == nil {
		return map[string]any{"taskStatus": "unavailable", "taskSubmitted": false, "submissionOutcome": "unavailable"}
	}
	facts := diagnosticBaseFacts(value)
	diagnosticApplyExecution(&facts, value)
	facts.Billing = diagnosticBilling(repo, value)
	result := diagnosticResult(facts, value)
	if result == nil {
		return diagnosticFallback(value)
	}
	diagnosticCanvasWriteback(repo, value, result)
	return result
}

func diagnosticBaseFacts(value *model.Task) DiagnosticFacts {
	facts := DiagnosticFacts{
		TaskID: value.ID, TaskStatus: value.Status, TaskType: value.Type, Operation: value.Operation,
		TaskSubmitted: true, SubmissionOutcome: SubmissionOutcome(value),
		CancellationSource: value.CancellationSource,
	}
	if context := ClientContextOf(value.InputJSON); context != nil {
		facts.NodeID = context.NodeID
	}
	return facts
}

func diagnosticApplyExecution(facts *DiagnosticFacts, value *model.Task) {
	diagnostic := ExecutionDiagnostic(value)
	if diagnostic == nil {
		if value.Status == model.TaskStatusFailed || value.Status == model.TaskStatusCancelled {
			facts.Error = SafeMediaTaskError(value)
		}
		return
	}
	facts.TaskSubmitted = diagnostic.TaskSubmitted
	facts.SubmissionOutcome = diagnostic.SubmissionOutcome
	facts.Phase = diagnostic.Phase
	facts.DiagnosticCode = diagnostic.Code
	facts.FieldPath = diagnostic.FieldPath
	facts.RetryClass = diagnostic.RetryClass
	facts.Error = diagnostic.SafeMessage
	facts.WritebackOutcome = diagnostic.WritebackOutcome
	facts.WritebackReason = diagnostic.WritebackReason
	facts.WritebackNodeID = diagnostic.WritebackNodeID
	facts.WritebackError = diagnostic.WritebackMessage
}

func diagnosticBilling(repo *repository.Repository, value *model.Task) *DiagnosticBillingFacts {
	if value.BillingOrderID == "" {
		return nil
	}
	// 有账务引用但订单不可见/归属不符时，仍返回"状态不可用"的零值账单，
	// 让模型看到"有账务但不可读"，而不是把字段整个省略。
	billing := &DiagnosticBillingFacts{}
	if repo == nil {
		return billing
	}
	order, err := repo.BillingOrder(value.BillingOrderID)
	if err != nil || order.UserID != value.UserID || (order.TaskID != "" && order.TaskID != value.ID) {
		return billing
	}
	billing.Status = order.Status
	billing.StateAvailable = true
	billing.ReservedCredits = float64(order.ReservedAmountMicrocredits) / float64(model.CreditScale)
	billing.ActualCredits = float64(order.ActualAmountMicrocredits) / float64(model.CreditScale)
	billing.RefundedCredits = float64(order.RefundedAmountMicrocredits) / float64(model.CreditScale)
	billing.ChargeState, billing.ChargeSummary = ChargeState(order.Status)
	return billing
}

func diagnosticResult(facts DiagnosticFacts, value *model.Task) map[string]any {
	raw, err := json.Marshal(facts)
	if err != nil {
		return nil
	}
	result := map[string]any{}
	if json.Unmarshal(raw, &result) != nil {
		return nil
	}
	return result
}

func diagnosticFallback(value *model.Task) map[string]any {
	return map[string]any{"taskId": value.ID, "taskStatus": value.Status, "taskSubmitted": true, "submissionOutcome": "unknown"}
}

// 节点版本任务：写回后回执给出新版本 ID 与是否已自动采用（决定 3）。
func diagnosticCanvasWriteback(repo *repository.Repository, value *model.Task, result map[string]any) {
	if repo == nil {
		return
	}
	binding, err := repo.CanvasTaskBinding(value.ID)
	if err != nil || binding.OwnerID != value.UserID {
		return
	}
	var context commands.StoryboardTaskContext
	if json.Unmarshal([]byte(binding.ResultContextJSON), &context) == nil && context.Result != nil {
		result["splitResult"] = context.Result
	}
	if job, err := repo.CanvasMaterialization(value.ID); err == nil {
		result["canvasWriteback"] = map[string]any{"state": job.State, "outcome": job.Outcome}
	}
	base, versioned, err := mediaversions.BindingBase(binding)
	if err != nil || !versioned {
		return
	}
	result["targetNodeId"] = base.NodeID
	if base.Settled {
		if base.ResultVersionID != "" {
			result["versionId"] = base.ResultVersionID
		}
		result["adopted"] = base.Adopted
	}
	if _, _, doc, err := repo.CanvasDocumentMap(value.UserID, binding.CanvasID); err == nil {
		if current := mediaversions.Current(documentNode(doc["nodes"], base.NodeID)); current != nil {
			result["currentMediaVersionId"] = current["id"]
		}
	}
}

func documentNode(nodes any, nodeID string) map[string]any {
	list, ok := nodes.([]any)
	if !ok {
		return nil
	}
	for _, raw := range list {
		item, ok := raw.(map[string]any)
		if ok && strings.TrimSpace(stringValue(item["id"])) == nodeID {
			return item
		}
	}
	return nil
}

// ExecutionDiagnostic 读取已持久化的执行事实；失败分类不由节点展示态推导。
func ExecutionDiagnostic(value *model.Task) *model.TaskExecutionDiagnostic {
	if value == nil || value.ExecutionDiagnosticJSON == "" {
		return nil
	}
	var diagnostic model.TaskExecutionDiagnostic
	if json.Unmarshal([]byte(value.ExecutionDiagnosticJSON), &diagnostic) != nil {
		return nil
	}
	if value.Status == model.TaskStatusSucceeded {
		diagnostic.SafeMessage = ""
	} else if diagnostic.SafeMessage != "" || value.Status == model.TaskStatusFailed || value.Status == model.TaskStatusCancelled {
		diagnostic.SafeMessage = taskruntime.SafeTaskDiagnosticMessage(diagnostic.SafeMessage)
	}
	return &diagnostic
}

// SubmissionOutcome 描述"这一步到底有没有送到上游"。
func SubmissionOutcome(value *model.Task) string {
	if value == nil {
		return "unavailable"
	}
	if strings.TrimSpace(value.ProviderRequestID) != "" {
		return "accepted"
	}
	switch value.Status {
	case model.TaskStatusQueued:
		return "queued"
	case model.TaskStatusRunning:
		return "submitted"
	case model.TaskStatusSucceeded, model.TaskStatusFailed, model.TaskStatusCancelled:
		return "completed"
	default:
		return "unknown"
	}
}

// SafeMediaTaskError 保留短的、用户可读的媒体任务诊断，拒绝常见的 URL、
// 凭据与内部请求元数据；Task.Error 本身不是安全的展示字段。
func SafeMediaTaskError(value *model.Task) string {
	if value == nil {
		return "媒体任务未成功"
	}
	detail := strings.TrimSpace(value.Error)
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

// SafeUserMessage 判断一条错误消息能否安全地作为模型回执正文。
func SafeUserMessage(message string) bool {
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

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}
