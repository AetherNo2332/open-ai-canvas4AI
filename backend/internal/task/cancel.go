package task

import (
	"context"
	"errors"
	"fmt"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	"yingce/backend/internal/task/runtime"
)

// CancelHost 是 app 组合根对取消收尾的宿主能力；所有方法必须幂等。
type CancelHost interface {
	CancelActiveTask(taskID string)
	FinalizeTextReplay(taskID string, status model.TaskStatus) error
	Log(userID, taskID, level, message, payload string) error
	RunWorkerTask(run func()) bool
	RequestProviderCancellation(ctx context.Context, value *model.Task) error
	RefundBilling(orderID, reason string) error
	MarkBillingUncertain(orderID, reason string) error
}

// Canceller 负责任务取消写命令；上游取消与对账通过窄端口交给 app。
type Canceller struct {
	repo *repository.Repository
	host CancelHost
}

// NewCanceller 构造取消门面；repo 为空时显式失败。
func NewCanceller(repo *repository.Repository, host CancelHost) *Canceller {
	return &Canceller{repo: repo, host: host}
}

// Cancel 以数据库终态为准取消任务；已取消的任务直接返回现状。
func (c *Canceller) Cancel(ctx context.Context, userID, id string, intent model.TaskCancellationIntent) (*model.Task, error) {
	if c == nil || c.repo == nil || c.host == nil {
		return nil, errors.New("task cancel service unavailable")
	}
	switch intent.Source {
	case model.TaskCancellationUserRequest, model.TaskCancellationParentCancelled, model.TaskCancellationParentFailed, model.TaskCancellationWorkerContext:
	default:
		return nil, lifecycleReject("取消请求缺少有效来源")
	}
	value, err := c.repo.TaskForUser(userID, id)
	if err != nil {
		return nil, err
	}
	if value.Status != model.TaskStatusQueued && value.Status != model.TaskStatusRunning {
		if value.Status == model.TaskStatusCancelled {
			return value, nil
		}
		return nil, fmt.Errorf("任务当前状态为 %s，无法取消", value.Status)
	}

	// 先从账单和请求日志补齐上游 ID，再做条件更新。取消与 worker 完成之间
	// 以数据库终态为准，避免"用户已取消但迟到结果又把任务写成成功"。
	HydrateProviderRequestID(c.repo, value)
	// 用户一旦看到任务进入上游提交/生成阶段，即使 request ID 尚未来得及写回，
	// 也必须按"可能已经产生上游费用"处理。父任务失败和 worker context 属于
	// 内部协调，仍需继续走下面的上游取消/对账流程。
	if intent.Source == model.TaskCancellationUserRequest && UpstreamSubmitted(value) {
		return nil, lifecycleReject("第三方请求已提交，任务不可取消")
	}
	originalStatus := value.Status
	now := time.Now()
	if intent.RequestedAt.IsZero() {
		intent.RequestedAt = now
	}
	value.Error = "任务已取消"
	taskruntime.RecordTaskDiagnostic(value, "cancellation", "task_cancelled", taskruntime.TaskSubmissionOutcome(value, originalStatus == model.TaskStatusQueued), "reconcile_cancellation", nil)
	intent.Diagnostic = *value.Diagnostic
	cancelled, err := c.repo.CancelTaskIfStatus(userID, id, value.Status, now, intent)
	if err != nil {
		return nil, err
	}
	if !cancelled {
		latest, latestErr := c.repo.TaskForUser(userID, id)
		if latestErr != nil {
			return nil, latestErr
		}
		if latest.Status == model.TaskStatusCancelled {
			return latest, nil
		}
		return nil, errors.New("任务状态已变化，请刷新后重试")
	}

	value.Status = model.TaskStatusCancelled
	value.Stage = "任务已取消"
	value.Error = "任务已取消"
	value.CompletedAt = &now
	value.CancellationSource, value.CancellationActorID, value.CancellationRequestedAt = intent.Source, intent.ActorID, &intent.RequestedAt
	c.host.CancelActiveTask(value.ID)

	// 这些收尾操作必须幂等；任何单项失败都记录日志，但不能让已经落库的
	// cancelled 状态重新对用户表现为"取消失败"。
	if err := c.host.FinalizeTextReplay(value.ID, model.TaskStatusCancelled); err != nil {
		_ = c.host.Log(value.UserID, value.ID, "error", "取消任务后归并文本回放失败", err.Error())
	}
	_ = c.host.Log(value.UserID, value.ID, "warn", "任务取消请求已保存", value.CancellationSource)

	c.settleCancellation(value, intent, originalStatus)
	return value, nil
}

// settleCancellation 在取消已落库后异步确认上游或处理账务；失败只记日志，
// 不能让已经 cancelled 的任务重新对用户表现为取消失败。
func (c *Canceller) settleCancellation(value *model.Task, intent model.TaskCancellationIntent, originalStatus model.TaskStatus) {
	if value.ProviderRequestID != "" {
		c.requestUpstreamCancellation(value)
		return
	}
	if originalStatus == model.TaskStatusQueued {
		if err := c.host.RefundBilling(value.BillingOrderID, "任务取消且尚未开始执行；来源："+intent.Source); err != nil {
			_ = c.host.Log(value.UserID, value.ID, "error", "取消任务后处理积分失败，已保留人工核对线索", err.Error())
		}
		return
	}
	// running 任务可能已经发起上游调用但尚未把 request ID 写回，不能
	// 直接退款后放任上游继续生成，先冻结为待核对更安全。
	if err := c.host.MarkBillingUncertain(value.BillingOrderID, "取消时上游请求 ID 尚未确认，费用待核对；来源："+intent.Source); err != nil {
		_ = c.host.Log(value.UserID, value.ID, "error", "取消任务后处理积分失败，已保留人工核对线索", err.Error())
	}
}

// requestUpstreamCancellation 上游取消可能需要轮询确认，不能阻塞取消接口；
// 请求上下文也不能因浏览器关闭而中断。后台对账会继续负责退款或费用核对。
func (c *Canceller) requestUpstreamCancellation(value *model.Task) {
	cancelTask := *value
	request := func() {
		requestCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := c.host.RequestProviderCancellation(requestCtx, &cancelTask); err != nil {
			_ = c.host.Log(cancelTask.UserID, cancelTask.ID, "error", "发送上游取消请求失败", err.Error())
		}
	}
	if c.host.RunWorkerTask(request) {
		return
	}
	// drain 后不能启动未登记 goroutine；当前 HTTP 请求同步完成首次取消，
	// http.Server.Shutdown 会等待该请求，后续确认仍由持久化对账恢复。
	request()
}
