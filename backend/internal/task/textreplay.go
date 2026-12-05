package task

import (
	"encoding/json"
	"errors"
	"strings"

	"yingce/backend/internal/model"
)

// TextReplayHost 是前端自管文本持久化任务的宿主能力；创建准备期直接返回未落库任务。
type TextReplayHost interface {
	NewTaskID() string
	HasCreationPrepare() bool
	CompleteCreationPrepare(value *model.Task)
	ProtectSecrets(input map[string]any) error
	CreateWithinQuota(value *model.Task) error
	Log(userID, taskID, level, message, payload string) error
}

// TextReplayRequest 是文本持久化任务的创建输入。
type TextReplayRequest struct {
	UserID            string
	TraceID           string
	RequestID         string
	ProjectID         string
	Type              string
	Prompt            string
	Operation         string
	Provider          string
	Model             string
	ClientOperationID string
	Input             map[string]any
}

// CreateTextReplay 创建不进入 worker 队列的文本持久化任务。
func CreateTextReplay(host TextReplayHost, req TextReplayRequest) (*model.Task, error) {
	if host == nil {
		return nil, errors.New("task text replay service unavailable")
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		if inputPrompt, ok := req.Input["prompt"].(string); ok {
			prompt = strings.TrimSpace(inputPrompt)
		}
	}
	if prompt == "" {
		return nil, errors.New("prompt is required")
	}
	taskType := strings.TrimSpace(req.Type)
	if err := ValidateType(taskType); err != nil {
		return nil, err
	}
	value := &model.Task{
		ID: host.NewTaskID(), UserID: req.UserID, TraceID: req.TraceID, RequestID: req.RequestID, ProjectID: req.ProjectID,
		Type: taskType, Status: model.TaskStatusTextReplay, Stage: "文本持久化（前端自管）", Progress: 5,
		Prompt: prompt, Operation: req.Operation, Provider: req.Provider, Model: strings.TrimSpace(req.Model),
	}
	if host.HasCreationPrepare() {
		EnsureInputClientOperationID(req.Input, req.ClientOperationID)
		encoded, err := json.Marshal(req.Input)
		if err != nil {
			return nil, err
		}
		value.InputJSON = string(encoded)
		host.CompleteCreationPrepare(value)
		return value, nil
	}
	inputJSON, err := SerializeInput(host.ProtectSecrets, req.Input, req.ClientOperationID)
	if err != nil {
		return nil, err
	}
	value.InputJSON = inputJSON
	if err := host.CreateWithinQuota(value); err != nil {
		return nil, err
	}
	_ = host.Log(req.UserID, value.ID, "info", "文本持久化任务已创建（前端自管）", "")
	return value, nil
}
