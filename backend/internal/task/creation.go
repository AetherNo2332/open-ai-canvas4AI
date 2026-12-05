package task

import (
	"errors"
	"fmt"
	"strings"
)

// PreflightRequest 是创建任务前的标准化输入；admission 与持久化仍由 app 组合根完成。
type PreflightRequest struct {
	ProjectID     string
	Type          string
	Operation     string
	Prompt        string
	Input         map[string]any
	WorkbenchKind string
}

// Routing 是已解析的逻辑模型/渠道字段；task 只搬运中性值，不持有 app 类型。
type Routing struct {
	LogicalModelID         string
	LogicalModelRevisionID string
	RouteID                string
	ChannelModelID         string
	Code                   string
	Provider               string
	Run                    int
}

// VideoProcessing 是视频处理任务的服务器生成提示词。
type VideoProcessing struct {
	Prompt string
}

// PreflightResult 是创建流程的准入结果。
type PreflightResult struct {
	Prompt        string
	Input         map[string]any
	WorkbenchKind string
	Routing       *Routing
	TextReplay    bool
}

// CreationHost 是创建任务前置编排的宿主能力；adapter 捕获本次请求上下文。
type CreationHost interface {
	RequireFeatures(userID, projectID, taskType, operation, workbenchKind string, input map[string]any) error
	PrepareEcommerceWorkbench(userID string, input map[string]any, prompt string) (string, error)
	PrepareEcommerceModel(input map[string]any) error
	PrepareVideoProcessing(userID string, input map[string]any) (*VideoProcessing, error)
	ValidatePromptMentions(userID, taskType, prompt string, input map[string]any) error
	PrepareModelRoute(userID, taskType string, input map[string]any) (*Routing, map[string]any, error)
	IsTextReplay(input map[string]any) bool
	ValidateVideoConfig(input map[string]any) error
	RequireCustomChannels(input map[string]any) error
	ValidateCapability(input map[string]any) error
	ActiveTaskLimit() (int, error)
	ActiveTaskCount(userID string) (int64, error)
	RequireStorageCapacity(userID, taskType string) error
	EnsureProjectActive(userID, projectID string) error
}

// Creator 收敛任务进入系统前的标准化、模型路由、能力/额度校验。
type Creator struct {
	host CreationHost
}

// NewCreator 构造创建前置编排；host 为空时显式失败。
func NewCreator(host CreationHost) *Creator {
	return &Creator{host: host}
}

// Preflight 执行创建前置校验，不写数据库、不扣费。
func (c *Creator) Preflight(userID string, req PreflightRequest) (PreflightResult, error) {
	if c == nil || c.host == nil {
		return PreflightResult{}, errors.New("task creation service unavailable")
	}
	prompt, taskType, input, err := c.prepareInput(userID, req)
	if err != nil {
		return PreflightResult{}, err
	}
	prompt, input, routing, textReplay, err := c.prepareRoute(userID, taskType, prompt, input)
	if err != nil {
		return PreflightResult{}, err
	}
	workbenchKind := req.WorkbenchKind
	if workbenchKind == "" {
		workbenchKind = WorkbenchKind(input, taskType)
	}
	result := PreflightResult{Prompt: prompt, Input: input, WorkbenchKind: workbenchKind, Routing: routing, TextReplay: textReplay}
	if textReplay {
		return result, nil
	}
	if err := c.admitQueue(userID, req.ProjectID, taskType, input); err != nil {
		return PreflightResult{}, err
	}
	return result, nil
}

func (c *Creator) prepareInput(userID string, req PreflightRequest) (string, string, map[string]any, error) {
	prompt := strings.TrimSpace(req.Prompt)
	taskType := strings.TrimSpace(req.Type)
	if err := ValidateType(taskType); err != nil {
		return "", "", nil, err
	}
	input, err := NormalizeInput(req.Input)
	if err != nil {
		return "", "", nil, err
	}
	if err := c.host.RequireFeatures(userID, req.ProjectID, taskType, req.Operation, req.WorkbenchKind, input); err != nil {
		return "", "", nil, err
	}
	if prompt, err = c.host.PrepareEcommerceWorkbench(userID, input, prompt); err != nil {
		return "", "", nil, err
	}
	if err := c.host.PrepareEcommerceModel(input); err != nil {
		return "", "", nil, err
	}
	processing, err := c.host.PrepareVideoProcessing(userID, input)
	if err != nil {
		return "", "", nil, err
	}
	if processing != nil {
		prompt = processing.Prompt
		input["prompt"] = prompt
	}
	if prompt == "" {
		return "", "", nil, errors.New("prompt is required")
	}
	if err := c.host.ValidatePromptMentions(userID, taskType, prompt, input); err != nil {
		return "", "", nil, err
	}
	return prompt, taskType, input, nil
}

func (c *Creator) prepareRoute(userID, taskType, prompt string, input map[string]any) (string, map[string]any, *Routing, bool, error) {
	routing, input, err := c.host.PrepareModelRoute(userID, taskType, input)
	if err != nil {
		return "", nil, nil, false, err
	}
	if strings.HasPrefix(taskType, "video_") {
		if err := c.host.ValidateVideoConfig(input); err != nil {
			return "", nil, nil, false, err
		}
	}
	// 前端自管的文本持久化任务：直连模型生成、增量上报 text-deltas，不排入 worker 队列生成。
	return prompt, input, routing, c.host.IsTextReplay(input), nil
}

func (c *Creator) admitQueue(userID, projectID, taskType string, input map[string]any) error {
	if err := c.host.RequireCustomChannels(input); err != nil {
		return err
	}
	if err := c.host.ValidateCapability(input); err != nil {
		return err
	}
	if containsInlineMediaDataURL(input) {
		return lifecycleReject("任务输入不能包含内嵌媒体，请先上传到资源存储")
	}
	activeLimit, err := c.host.ActiveTaskLimit()
	if err != nil {
		return err
	}
	activeTasks, err := c.host.ActiveTaskCount(userID)
	if err != nil {
		return err
	}
	if activeTasks >= int64(activeLimit) {
		return lifecycleReject(fmt.Sprintf("同时排队或运行的任务最多 %d 个，请等待已有任务完成", activeLimit))
	}
	if err := c.host.RequireStorageCapacity(userID, taskType); err != nil {
		return err
	}
	return c.host.EnsureProjectActive(userID, projectID)
}

// containsInlineMediaDataURL 拒绝任务输入里的内嵌媒体正文。
func containsInlineMediaDataURL(value any) bool {
	switch item := value.(type) {
	case string:
		text := strings.ToLower(strings.TrimSpace(item))
		return strings.HasPrefix(text, "data:image/") || strings.HasPrefix(text, "data:video/") || strings.HasPrefix(text, "data:audio/")
	case map[string]any:
		for _, child := range item {
			if containsInlineMediaDataURL(child) {
				return true
			}
		}
	case []any:
		for _, child := range item {
			if containsInlineMediaDataURL(child) {
				return true
			}
		}
	}
	return false
}
