package app

import "yingce/backend/internal/generation"

const (
	contentModerationErrorCode    = generation.ContentModerationErrorCode
	contentModerationRetryMessage = "内容审核未通过，请修改提示词后重新生成；原任务不能直接重试"
)

func providerFailureDetails(payload map[string]any) (string, string) {
	return generation.FailureDetails(payload)
}

func providerResponseBusinessFailure(responseBody []byte) (string, string, bool) {
	return generation.ResponseBusinessFailure(responseBody)
}

func providerPayloadBusinessFailure(payload map[string]any) (string, string, bool) {
	return generation.PayloadBusinessFailure(payload)
}

func normalizedProviderErrorCode(value any) string {
	return generation.NormalizedErrorCode(value)
}

func isContentModerationFailure(value string) bool {
	return generation.IsContentModerationFailure(value)
}
