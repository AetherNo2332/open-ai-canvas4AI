package app

import (
	"strings"

	"yingce/backend/internal/generation"
)

func (s *Service) syncProviderTaskProgress(taskID string, responseBody []byte) {
	if s == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	s.generationEngine().SyncProgress(taskID, responseBody)
}

func providerProgressFromResponse(responseBody []byte) (int, bool) {
	return generation.ProgressFromResponse(responseBody)
}
