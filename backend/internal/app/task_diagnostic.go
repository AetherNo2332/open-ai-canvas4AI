package app

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/model"
	taskmod "yingce/backend/internal/task"
	"yingce/backend/internal/task/runtime"
)

func taskHasAgentOrigin(raw string) bool {
	return taskmod.HasAgentOrigin(raw)
}

func safeTaskDiagnosticMessage(message string) string {
	return taskruntime.SafeTaskDiagnosticMessage(message)
}

func recordTaskDiagnostic(task *model.Task, phase, code, outcome, retryClass string, cause error) {
	taskruntime.RecordTaskDiagnostic(task, phase, code, outcome, retryClass, cause)
}

func recordTaskWritebackDiagnostic(task *model.Task, nodeID, outcome, reason string, cause error) {
	if task == nil {
		return
	}
	diagnostic := taskExecutionDiagnostic(task)
	if diagnostic == nil {
		diagnostic = &model.TaskExecutionDiagnostic{
			Code:              "task_terminal",
			Phase:             "completion",
			TaskSubmitted:     true,
			SubmissionOutcome: cloudAgentTaskSubmissionOutcome(task),
			RetryClass:        "none",
			DiagnosticID:      task.ID,
		}
		if task.Status == model.TaskStatusFailed || task.Status == model.TaskStatusCancelled {
			diagnostic.SafeMessage = cloudAgentSafeMediaTaskError(task)
		}
	}
	diagnostic.WritebackOutcome = outcome
	diagnostic.WritebackReason = strings.TrimSpace(reason)
	diagnostic.WritebackNodeID = strings.TrimSpace(nodeID)
	diagnostic.WritebackMessage = ""
	if cause != nil {
		diagnostic.WritebackMessage = safeTaskDiagnosticMessage(cloudAgentSafeToolError(cause))
	}
	raw, _ := json.Marshal(diagnostic)
	task.ExecutionDiagnosticJSON, task.Diagnostic = string(raw), diagnostic
}

// taskExecutionDiagnostic 读取已持久化的执行事实；分类与清洗归 task 模块。
func taskExecutionDiagnostic(task *model.Task) *model.TaskExecutionDiagnostic {
	return taskmod.ExecutionDiagnostic(task)
}

// providerRejectedSubmission 判断上游是否明确拒收了这次提交。408/425/429 与 5xx、524
// 不算：前者可能在排队或已部分处理，后者网关超时时上游可能仍在执行并计费。
func providerRejectedSubmission(err error) bool {
	status := 0
	var upstream providerHTTPError
	var protocol generation.HTTPError
	switch {
	case errors.As(err, &upstream):
		status = upstream.StatusCode
	case errors.As(err, &protocol):
		status = protocol.StatusCode
	default:
		return false
	}
	switch status {
	case http.StatusRequestTimeout, http.StatusTooEarly, http.StatusTooManyRequests:
		return false
	}
	return status >= 400 && status < 500
}
