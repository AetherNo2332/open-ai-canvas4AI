package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// LifecycleError 是 task 模块对重试/取消写命令的业务拒绝；app 适配层负责
// 映射成现有 HTTP 错误（状态码、业务 code、reason 与 message 保持不变）。
type LifecycleError struct {
	Status    int
	Code      int
	Reason    string
	Message   string
	Retryable bool
}

func (e *LifecycleError) Error() string { return e.Message }

func lifecycleReject(message string) error {
	return &LifecycleError{Status: 400, Code: 400, Message: message}
}

// RetryHost 是 app 组合根对重试流程的宿主能力；task 不感知 Service。
type RetryHost interface {
	Draining() bool
	DecryptInput(raw string) (string, error)
	RequireTaskFeatures(userID, projectID, taskType, operation, workbenchKind string, input map[string]any) error
	PrepareLogicalRetry(value *model.Task, input map[string]any) error
	RequireCustomChannels(input map[string]any) error
	CappedRetryBillingOrder(userID string, value *model.Task, input map[string]any) (*model.BillingOrder, error)
	ActiveTaskLimit() (int, error)
	EnsureProjectActive(userID, projectID string) error
	CheckRetryEligibility(orderID string) error
	Log(userID, taskID, level, message, payload string) error
}

// Retryer 负责任务重试写命令；读模型与 worker 执行细节留在各自边界。
type Retryer struct {
	repo *repository.Repository
	host RetryHost
}

// NewRetryer 构造重试门面；repo 为空时显式失败。
func NewRetryer(repo *repository.Repository, host RetryHost) *Retryer {
	return &Retryer{repo: repo, host: host}
}

// Retry 按既有顺序校验状态、计费、能力与存储，再以 CAS 重新入队。
func (r *Retryer) Retry(userID string, id string) (*model.Task, error) {
	if r == nil || r.host == nil {
		return nil, errors.New("task retry service unavailable")
	}
	// draining 判定先于仓储可用性：维护态下无需触达数据库就要返回 503。
	if r.host.Draining() {
		return nil, &LifecycleError{Status: 503, Code: 503, Message: "服务正在维护，暂不接受任务重试", Retryable: true}
	}
	if r.repo == nil {
		return nil, errors.New("task retry service unavailable")
	}
	value, err := r.repo.TaskForUser(userID, id)
	if err != nil {
		return nil, err
	}
	if err := ValidateRetryState(value); err != nil {
		return nil, err
	}
	if err := r.host.CheckRetryEligibility(value.BillingOrderID); err != nil {
		if errors.Is(err, repository.ErrTaskBillingReview) {
			return nil, lifecycleReject("上一次调用费用仍在核对中，处理完成前不能重复提交")
		}
		return nil, err
	}
	if IsContentModerationFailure(value.Error) {
		return nil, lifecycleReject("内容审核未通过，请修改提示词后重新生成；原任务不能直接重试")
	}
	decryptedInput, err := r.host.DecryptInput(value.InputJSON)
	if err != nil {
		return nil, err
	}
	var billingInput map[string]any
	if err := json.Unmarshal([]byte(decryptedInput), &billingInput); err != nil {
		return nil, err
	}
	if err := r.host.RequireTaskFeatures(userID, value.ProjectID, value.Type, value.Operation, value.WorkbenchKind, billingInput); err != nil {
		return nil, err
	}
	if err := r.host.PrepareLogicalRetry(value, billingInput); err != nil {
		return nil, err
	}
	if err := r.host.RequireCustomChannels(billingInput); err != nil {
		return nil, err
	}
	billingOrder, err := r.host.CappedRetryBillingOrder(userID, value, billingInput)
	if err != nil {
		return nil, err
	}
	activeLimit, err := r.host.ActiveTaskLimit()
	if err != nil {
		return nil, err
	}
	if err := r.host.EnsureProjectActive(userID, value.ProjectID); err != nil {
		return nil, err
	}
	value, err = r.repo.RetryTaskWithBilling(userID, value, billingOrder, activeLimit, AuthorizeRetryBillingRelease)
	if err != nil {
		return nil, retryWriteError(err, activeLimit)
	}
	_ = r.host.Log(userID, value.ID, "info", "任务已重新入队", "")
	return value, nil
}

// ValidateRetryState 判定任务是否允许重试；所有拒绝都带可执行说明。
func ValidateRetryState(value *model.Task) error {
	if value.MediaRecoveryJSON != "" {
		return lifecycleReject("作品已生成，请使用重试保存，不要重复生成")
	}
	if value.Status == model.TaskStatusSubmissionUncertain {
		return lifecycleReject("上游接单状态尚未确认，请核对原任务，不能重新生成")
	}
	if value.CreationSubmissionID != nil {
		return &LifecycleError{Status: 409, Code: 409, Message: "智能创作重做需要新的报价批准，请回到创作会话继续"}
	}
	if value.AgentRunID != "" || value.GenerationID != "" || strings.HasPrefix(value.Operation, "cloud_agent") || HasAgentOrigin(value.InputJSON) {
		return lifecycleReject("Agent 重试需要新的幂等键和预算校验，请回到 Agent 对话重新发送")
	}
	if value.Status != model.TaskStatusFailed && value.Status != model.TaskStatusCancelled {
		return errors.New("only failed or cancelled tasks can be retried")
	}
	if value.ProviderCancelStatus == model.ProviderCancelStatusRequested {
		return lifecycleReject("上游取消状态仍在确认中，请确认费用结果后再重试")
	}
	return nil
}

func retryWriteError(err error, activeLimit int) error {
	switch {
	case errors.Is(err, repository.ErrCanvasTaskRequiresNewVersion):
		return &LifecycleError{Status: 409, Code: 409, Reason: "canvas_task_retry_requires_new_version", Message: "请回到画布重新生成，原作品与版本记录会保留"}
	case errors.Is(err, repository.ErrTaskBillingReview):
		return lifecycleReject("上一次调用费用仍在核对中，处理完成前不能重复提交")
	case errors.Is(err, repository.ErrInsufficientCredits):
		return lifecycleReject("积分不足，请先使用兑换码充值")
	case errors.Is(err, repository.ErrActiveTaskLimit):
		return lifecycleReject(fmt.Sprintf("同时排队或运行的任务最多 %d 个，请等待已有任务完成", activeLimit))
	case errors.Is(err, repository.ErrTaskNotRetryable):
		return lifecycleReject("任务已被其他请求重新入队，请勿重复重试")
	default:
		return err
	}
}
