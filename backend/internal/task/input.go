package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/model"
)

// InvalidInputError 表示任务输入在进入队列前就被拒绝；调用方负责映射成
// 自己的 API 错误类型（app 仍返回 400 BadAuthRequest）。
type InvalidInputError struct {
	Message string
}

func (e *InvalidInputError) Error() string { return e.Message }

func invalidInput(message string) error {
	return &InvalidInputError{Message: message}
}

// ValidateType 是任务进入队列前的类型边界校验。视频任务允许携带具体操作
// 后缀，其他类型必须是已实现的执行分支，避免未知类型落入假成功工作流。
func ValidateType(taskType string) error {
	switch taskType {
	case "text", "canvas_text", "canvas_image", "canvas_video", "canvas_audio":
		return nil
	}
	if strings.HasPrefix(taskType, "video_") && strings.TrimPrefix(taskType, "video_") != "" {
		return nil
	}
	if taskType == "" {
		return errors.New("task type is required")
	}
	return fmt.Errorf("不支持的任务类型：%s", taskType)
}

// NormalizeInput 把所有任务输入收敛为 JSON 对象，确保计费与密钥保护不会
// 因 Go 结构体类型不同而被绕过。
func NormalizeInput(input map[string]any) (map[string]any, error) {
	if input == nil {
		return map[string]any{}, nil
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		return nil, invalidInput("任务输入格式无效")
	}
	var normalized map[string]any
	if err := json.Unmarshal(encoded, &normalized); err != nil {
		return nil, invalidInput("任务输入格式无效")
	}
	if config, ok := normalized["config"].(map[string]any); ok {
		if encoded, ok := config["imageParameters"].(string); ok {
			var parameters map[string]any
			if err := json.Unmarshal([]byte(encoded), &parameters); err != nil || parameters == nil {
				return nil, invalidInput("图片扩展参数必须为有效对象")
			}
			config["imageParameters"] = parameters
		}
	}
	if snapshot, ok := normalized["canvasSnapshot"]; ok {
		normalized["canvasSnapshot"] = CompactPersistedValue(snapshot)
	}
	return normalized, nil
}

// WorkbenchKind 只从受信 metadata 推导工作台归档类型；mode 不一致时不归档。
func WorkbenchKind(input map[string]any, taskType string) string {
	metadata, ok := input["metadata"].(map[string]any)
	if !ok || metadata["source"] != "workbench" {
		return ""
	}
	kind := stringValue(metadata["workbenchKind"])
	if stringValue(input["mode"]) != kind {
		return ""
	}
	switch kind {
	case model.WorkbenchKindImage:
		if taskType == "canvas_image" {
			return kind
		}
	case model.WorkbenchKindVideo:
		if taskType == "canvas_video" || strings.HasPrefix(taskType, "video_") {
			return kind
		}
	}
	return ""
}

// CompactPersistedValue 清空内联 data URL，避免任务输入持久化媒体正文。
func CompactPersistedValue(value any) any {
	switch item := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(item))
		for key, child := range item {
			if text, ok := child.(string); ok && strings.HasPrefix(text, "data:") {
				result[key] = ""
				continue
			}
			result[key] = CompactPersistedValue(child)
		}
		return result
	case []any:
		result := make([]any, len(item))
		for index, child := range item {
			result[index] = CompactPersistedValue(child)
		}
		return result
	default:
		return value
	}
}
