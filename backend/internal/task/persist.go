package task

import (
	"encoding/json"
	"errors"
	"strconv"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// PersistHost 是任务落库前的宿主能力：密钥保护、配额写入、admission 回放与审计。
type PersistHost interface {
	ProtectSecrets(input map[string]any) error
	CreateTaskWithinQuota(value *model.Task, order *model.BillingOrder, after repository.TaskCreateHook) error
	AdmissionTaskForID(userID, taskID string) *model.Task
	RecordActivity(userID, activity string, count int)
	Log(userID, taskID, level, message, payload string) error
}

// PersistRequest 是一条已准入任务的持久化请求。
type PersistRequest struct {
	UserID            string
	Task              *model.Task
	Input             map[string]any
	Order             *model.BillingOrder
	ClientOperationID string
	ActiveTaskLimit   int
	AfterCreate       repository.TaskCreateHook
}

// SerializeInput 先补客户端操作 ID，再保护密钥并序列化任务输入。
func SerializeInput(protect func(map[string]any) error, input map[string]any, clientOperationID string) (string, error) {
	EnsureInputClientOperationID(input, clientOperationID)
	if protect != nil {
		if err := protect(input); err != nil {
			return "", err
		}
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// PersistAdmitted 在配额内创建任务；admission 已落库但检查点未落库时回放既有任务。
func PersistAdmitted(host PersistHost, req PersistRequest) (*model.Task, error) {
	if host == nil || req.Task == nil {
		return nil, errors.New("task persist service unavailable")
	}
	inputJSON, err := SerializeInput(host.ProtectSecrets, req.Input, req.ClientOperationID)
	if err != nil {
		return nil, err
	}
	value := req.Task
	value.InputJSON = inputJSON
	if req.Order != nil {
		value.BillingOrderID = req.Order.ID
	}
	if err := host.CreateTaskWithinQuota(value, req.Order, req.AfterCreate); err != nil {
		if mapped, rejected := persistError(err, req.ActiveTaskLimit); rejected {
			return nil, mapped
		}
		// 幂等准入：Agent 的 admission ID 是确定性任务 ID，worker 在"任务已落库、
		// 但运行检查点未落库"之间崩溃后必然用同一 ID 重投。此时任务与计费都已存在，
		// 必须返回既有任务，而不是把它当成准入失败再回写一条假失败工具结果。
		if existing := host.AdmissionTaskForID(req.UserID, value.ID); existing != nil {
			return existing, nil
		}
		return nil, err
	}
	host.RecordActivity(req.UserID, "task", 1)
	_ = host.Log(req.UserID, value.ID, "info", "任务已进入队列", "")
	return value, nil
}

func persistError(err error, activeTaskLimit int) (error, bool) {
	switch {
	case errors.Is(err, repository.ErrActiveTaskLimit):
		return lifecycleReject("同时排队或运行的任务最多 " + strconv.Itoa(activeTaskLimit) + " 个，请等待已有任务完成"), true
	case errors.Is(err, repository.ErrInsufficientCredits):
		return lifecycleReject("积分不足，请先使用兑换码充值"), true
	case errors.Is(err, repository.ErrLogicalModelUnavailable):
		return lifecycleReject("所选模型已停用、归档或配置已更新，请重新选择"), true
	default:
		return nil, false
	}
}
