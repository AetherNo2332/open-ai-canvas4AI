package task

import (
	"context"
	"errors"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// Service 是 task 模块对 app 暴露的最小查询门面。当前只收单任务读取；
// 列表与 Agent 事实投影在后续 Step 1 子步迁入，避免一次搬运过多 app 依赖。
type Service struct {
	repo *repository.Repository
}

// New 构造查询门面；repo 为空时所有查询显式失败，不做默认放行。
func New(repo *repository.Repository) *Service {
	return &Service{repo: repo}
}

// Query 按归属读取一条任务，并补齐只在服务端可见的上游请求 ID。
func (s *Service) Query(ctx context.Context, userID, taskID string) (*model.Task, error) {
	if s == nil || s.repo == nil {
		return nil, errors.New("task service unavailable")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	value, err := s.repo.TaskForUser(userID, taskID)
	if err != nil {
		return nil, err
	}
	HydrateProviderRequestID(s.repo, value)
	return value, nil
}

// ListFilter 是任务列表的服务端过滤条件；limit 由调用方按接口分页校验。
type ListFilter struct {
	Limit         int
	ProjectID     string
	ActiveOnly    bool
	WorkbenchKind string
}

// ListPage 是列表查询的原始行与账务行；面向模型的摘要投影仍由调用方
// 的适配层完成，task 模块只拥有查询与归属口径。
type ListPage struct {
	Tasks  []model.Task
	Orders map[string]model.BillingOrder
}

// List 按归属与过滤条件读取任务，并用账务订单与请求日志补齐上游请求 ID。
func (s *Service) List(ctx context.Context, userID string, filter ListFilter) (ListPage, error) {
	if s == nil || s.repo == nil {
		return ListPage{}, errors.New("task service unavailable")
	}
	if err := ctx.Err(); err != nil {
		return ListPage{}, err
	}
	tasks, err := s.repo.TasksWithWorkbenchKind(userID, filter.Limit, filter.ProjectID, filter.ActiveOnly, filter.WorkbenchKind)
	if err != nil {
		return ListPage{}, err
	}
	orders, err := s.repo.BillingOrdersByTaskIDs(userID, billingTaskIDs(tasks))
	if err != nil {
		return ListPage{}, err
	}
	taskIDs := make([]string, 0, len(tasks))
	for _, value := range tasks {
		taskIDs = append(taskIDs, value.ID)
	}
	providerRequestIDs, err := s.repo.LatestProviderRequestIDsForTasks(taskIDs)
	if err != nil {
		return ListPage{}, err
	}
	for index := range tasks {
		if strings.TrimSpace(tasks[index].ProviderRequestID) != "" {
			continue
		}
		if order, ok := orders[tasks[index].ID]; ok && strings.TrimSpace(order.ProviderRequestID) != "" {
			tasks[index].ProviderRequestID = strings.TrimSpace(order.ProviderRequestID)
			continue
		}
		tasks[index].ProviderRequestID = providerRequestIDs[tasks[index].ID]
	}
	return ListPage{Tasks: tasks, Orders: orders}, nil
}

func billingTaskIDs(tasks []model.Task) []string {
	ids := make([]string, 0, len(tasks))
	seen := map[string]struct{}{}
	for _, value := range tasks {
		if value.BillingOrderID == "" {
			continue
		}
		if _, ok := seen[value.ID]; ok {
			continue
		}
		seen[value.ID] = struct{}{}
		ids = append(ids, value.ID)
	}
	return ids
}

// HydrateProviderRequestID 在任务行尚未写回上游请求 ID 时，从账务订单与
// 请求日志补齐；它只填补空值，不覆盖任务行已有的事实。
func HydrateProviderRequestID(repo *repository.Repository, value *model.Task) {
	if value == nil || value.ProviderRequestID != "" || repo == nil {
		return
	}
	if value.BillingOrderID != "" {
		if order, err := repo.BillingOrder(value.BillingOrderID); err == nil {
			value.ProviderRequestID = strings.TrimSpace(order.ProviderRequestID)
		}
	}
	if value.ProviderRequestID == "" {
		if providerRequestID, err := repo.LatestProviderRequestIDForTask(value.ID); err == nil {
			value.ProviderRequestID = providerRequestID
		}
	}
}
