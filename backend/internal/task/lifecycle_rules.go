package task

import (
	"encoding/json"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// HasAgentOrigin 判断任务输入是否由云端 Agent 创建。
func HasAgentOrigin(raw string) bool {
	var input struct {
		Metadata struct {
			Source string `json:"source"`
		} `json:"metadata"`
	}
	return json.Unmarshal([]byte(raw), &input) == nil && input.Metadata.Source == "cloud_agent"
}

// UpstreamSubmitted 表示任务已进入上游提交/生成阶段，可能已经产生上游费用。
// 调用方应先补齐 ProviderRequestID，避免 request ID 尚未写回时误判。
func UpstreamSubmitted(value *model.Task) bool {
	return strings.TrimSpace(value.ProviderRequestID) != "" || value.MediaStage != "" || !StageAllowsUserCancellation(value.Status, value.Stage)
}

// StageAllowsUserCancellation 只允许排队或准备阶段的用户主动取消。
func StageAllowsUserCancellation(status model.TaskStatus, stage string) bool {
	switch strings.ToLower(strings.TrimSpace(stage)) {
	case "":
		return status == model.TaskStatusQueued
	case "queued", "等待队列调度":
		return true
	case "后端接管任务", "正在准备创作":
		return status == model.TaskStatusRunning || status == model.TaskStatusQueued
	default:
		return false
	}
}

// AuthorizeRetryBillingRelease 只使用锁定的旧执行证据授权释放；缺少诊断或
// 上游状态不明不能推断为未提交。
func AuthorizeRetryBillingRelease(repo *repository.Repository, value *model.Task, order *model.BillingOrder) error {
	diagnostic := ExecutionDiagnostic(value)
	if value.MediaRecoveryJSON != "" || value.ResultJSON != "" || value.TextDraft != "" ||
		value.ProviderCancelStatus == model.ProviderCancelStatusRequested || value.ProviderCancelStatus == model.ProviderCancelStatusUncertain ||
		(diagnostic != nil && (diagnostic.Code == "result_persistence_failed" || diagnostic.RetryClass == "recover_result")) {
		return repository.ErrTaskBillingReview
	}
	hasSuccessfulCall, err := repo.BillingOrderHasSuccessfulBillableCall(order.ID)
	if err != nil {
		return err
	}
	if hasSuccessfulCall {
		return repository.ErrTaskBillingReview
	}
	if diagnostic != nil && !diagnostic.TaskSubmitted && diagnostic.SubmissionOutcome == "not_submitted" && value.ProviderRequestID == "" && order.ProviderRequestID == "" {
		return nil
	}
	terminalFailure, err := repo.BillingOrderHasTerminalFailure(order.ID)
	if err != nil {
		return err
	}
	if !terminalFailure {
		return repository.ErrTaskBillingReview
	}
	return nil
}
