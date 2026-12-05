package task

import (
	"encoding/json"
	"strings"

	"yingce/backend/internal/assets"
)

// CapabilityFromTaskType 把任务类型映射到媒体能力；未知类型返回空串。
func CapabilityFromTaskType(taskType string) string {
	value := strings.ToLower(taskType)
	for _, capability := range []string{"video", "image", "audio", "text"} {
		if strings.Contains(value, capability) {
			return capability
		}
	}
	if strings.Contains(value, "storyboard") || strings.Contains(value, "agent") {
		return "text"
	}
	return ""
}

// OutputMediaType 是任务输出媒体类型；非视频一律按图片回退。
func OutputMediaType(taskType string) string {
	if strings.Contains(strings.ToLower(taskType), "video") {
		return "video"
	}
	return "image"
}

// OutputResource 从结果 JSON 中提取首个资源 ID 与媒体类型。
func OutputResource(raw string, taskType string) (string, string) {
	if strings.TrimSpace(raw) == "" {
		return "", ""
	}
	var value any
	if json.Unmarshal([]byte(raw), &value) != nil {
		return "", ""
	}
	return FindOutputResource(value, OutputMediaType(taskType))
}

// FindOutputResource 递归查找 resource: 键或资源文件 URL。
func FindOutputResource(value any, mediaType string) (string, string) {
	switch item := value.(type) {
	case []any:
		for _, child := range item {
			if id, kind := FindOutputResource(child, mediaType); id != "" {
				return id, kind
			}
		}
	case map[string]any:
		for _, key := range []string{"resourceId", "storageKey", "url", "dataUrl", "resultUrl", "outputUrl"} {
			if raw, ok := item[key].(string); ok {
				text := strings.TrimSpace(raw)
				if strings.HasPrefix(text, "resource:") {
					return strings.TrimPrefix(text, "resource:"), mediaType
				}
				if id := assets.IDFromFileURL(text); id != "" {
					return id, mediaType
				}
			}
		}
		for _, child := range item {
			if id, kind := FindOutputResource(child, mediaType); id != "" {
				return id, kind
			}
		}
	}
	return "", ""
}
