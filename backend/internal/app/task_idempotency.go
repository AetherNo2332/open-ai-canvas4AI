package app

import (
	"strings"

	cp "yingce/backend/internal/creationplatform"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	taskmod "yingce/backend/internal/task"
)

const taskIdempotencyApplication = "tasks"

func recordPreparedRoutedModel(routed *RoutedModel, prep ...*creationTaskPreparation) {
	if len(prep) == 0 || prep[0] == nil || routed == nil {
		return
	}
	prep[0].Routed = routed
	cm := routed.ChannelModel
	prep[0].ChannelModel = &cm
	prep[0].ChannelID = cm.ChannelID
	prep[0].ChannelModelID = cm.ID
}

func recordPreparedSystemChannel(channel model.ModelChannel, channelModel model.ChannelModel, prep ...*creationTaskPreparation) {
	if len(prep) == 0 || prep[0] == nil {
		return
	}
	prep[0].ChannelID = channel.ID
	prep[0].ChannelModelID = channelModel.ID
	prep[0].ChannelModel = &channelModel
	prep[0].ChannelUpdatedAt = channel.UpdatedAt
	prep[0].ModelUpdatedAt = channelModel.UpdatedAt
}

// SubmitTask 是普通画布与 HTTP /tasks 入口的统一提交门面：全部通过 creationPlatform 提交并记录平台事件，
// 携带幂等键时自动回放同键请求或拦截异内容冲突。
func (s *Service) SubmitTask(userID string, req CreateTaskRequest) (*model.Task, error) {
	key, err := taskSubmissionIdempotencyKey(req)
	if err != nil {
		return nil, err
	}
	return s.submitTaskThroughPlatform(userID, req, key)
}

func (s *Service) tryIdempotentTaskCreation(userID string, req CreateTaskRequest) (bool, *model.Task, error) {
	if req.creationPrepare != nil || req.admission != nil {
		return false, nil, nil
	}
	key, err := taskSubmissionIdempotencyKey(req)
	if err != nil {
		return true, nil, err
	}
	if key == "" {
		return false, nil, nil
	}
	task, err := s.submitTaskThroughPlatform(userID, req, key)
	return true, task, err
}

func (s *Service) submitTaskThroughPlatform(userID string, req CreateTaskRequest, key string) (*model.Task, error) {
	if s.IsDraining() {
		return nil, &AppError{Status: 503, Code: 503, Message: "服务正在维护，暂不接受新的生成任务", Retryable: true}
	}
	if req.admission == nil && (strings.HasPrefix(req.Operation, "cloud_agent") || req.Input["cloudAgent"] != nil) {
		return nil, BadAuthRequest("Agent 任务必须通过 Agent 接口创建")
	}
	metadata, _ := req.Input["metadata"].(map[string]any)
	nodeID := stringValue(metadata["nodeId"])
	task, _, err := (&creationPlatform{s: s}).submitResolved(adapterSubmission{
		UserID:  userID,
		Key:     key,
		TaskReq: req,
		Business: cp.BusinessRef{
			Application: taskIdempotencyApplication,
			ProjectID:   strings.TrimSpace(req.ProjectID),
			ObjectType:  "task",
			ObjectID:    nodeID,
			OperationID: key,
		},
	})
	return task, err
}

func taskSubmissionIdempotencyKey(req CreateTaskRequest) (string, error) {
	return taskmod.SubmissionKey(req.IdempotencyKey, req.ClientOperationID, req.Input)
}

func taskSubmissionFingerprint(req CreateTaskRequest) (string, error) {
	normalizedInput, err := normalizeTaskInput(req.Input)
	if err != nil {
		return "", err
	}
	return taskmod.Fingerprint(taskmod.FingerprintInput{
		ProjectID: req.ProjectID, Type: req.Type, Operation: req.Operation, Prompt: req.Prompt,
		Provider: req.Provider, Model: req.Model, LogicalModelID: req.LogicalModelID, RouteKind: req.RouteKind,
		Input: normalizedInput,
	})
}

func ensureTaskInputClientOperationID(normalizedInput map[string]any, clientOperationID string) {
	taskmod.EnsureInputClientOperationID(normalizedInput, clientOperationID)
}

func (s *Service) serializeAdmittedTaskInput(req CreateTaskRequest, normalizedInput map[string]any) (string, error) {
	return taskmod.SerializeInput(func(input map[string]any) error { return s.protectTaskSecrets(input) }, normalizedInput, req.ClientOperationID)
}

func (s *Service) persistAdmittedTask(userID string, req CreateTaskRequest, task *model.Task, normalizedInput map[string]any, billingOrder *model.BillingOrder, policy RuntimePolicySetting) (*model.Task, error) {
	value, err := taskmod.PersistAdmitted(persistHost{service: s, req: req, policy: policy}, taskmod.PersistRequest{
		UserID: userID, Task: task, Input: normalizedInput, Order: billingOrder,
		ClientOperationID: req.ClientOperationID, ActiveTaskLimit: policy.Task.ActiveTaskLimit,
		AfterCreate: req.afterTaskCreate,
	})
	if err != nil {
		return nil, taskRuleError(err)
	}
	return taskForOutput(*value), nil
}

// persistHost 把 Service 的密钥保护、配额写入、admission 回放与审计接到 task 端口。
type persistHost struct {
	service *Service
	req     CreateTaskRequest
	policy  RuntimePolicySetting
}

func (h persistHost) ProtectSecrets(input map[string]any) error {
	return h.service.protectTaskSecrets(input)
}

func (h persistHost) CreateTaskWithinQuota(value *model.Task, order *model.BillingOrder, after repository.TaskCreateHook) error {
	return h.service.createTaskWithinStorageQuota(value, order, h.policy, after)
}

func (h persistHost) AdmissionTaskForID(userID, taskID string) *model.Task {
	return h.service.cloudAgentTaskForAdmissionID(userID, h.req)
}

func (h persistHost) RecordActivity(userID, activity string, count int) {
	h.service.recordActivity(userID, activity, count)
}

func (h persistHost) Log(userID, taskID, level, message, payload string) error {
	return h.service.log(userID, taskID, level, message, payload)
}

func taskInputClientOperationID(raw string) string {
	return taskmod.InputClientOperationID(raw)
}
