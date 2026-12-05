package task

import (
	"errors"
	"strings"
)

// MentionHost 解析提示词里的工具引用；准入阶段只关心是否可解析。
type MentionHost interface {
	ResolveToolMentionTokens(userID, mode, prompt string) error
}

// ValidatePromptMentions 在入队/扣费前校验提示词与输入 prompt 中的工具引用，
// 避免排队后才发现引用失效。
func ValidatePromptMentions(host MentionHost, userID, taskType, prompt string, input map[string]any) error {
	if host == nil {
		return errors.New("task mention host unavailable")
	}
	mode, _ := input["mode"].(string)
	if mode == "" {
		if strings.HasPrefix(taskType, "video_") || taskType == "canvas_video" {
			mode = "video"
		} else if taskType == "canvas_image" {
			mode = "image"
		}
	}
	if err := host.ResolveToolMentionTokens(userID, mode, prompt); err != nil {
		return err
	}
	if inputPrompt, ok := input["prompt"].(string); ok && inputPrompt != prompt {
		return host.ResolveToolMentionTokens(userID, mode, inputPrompt)
	}
	return nil
}
