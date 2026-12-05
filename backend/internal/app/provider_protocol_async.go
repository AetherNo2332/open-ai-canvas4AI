// 声明式协议的长排队与分离式回查支持：核心运行时归属 internal/generation，
// 这里保留未导出转发与宿主任务记录逻辑以兼容既有调用点。

package app

import (
	"context"
	"strings"
	"time"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

const (
	detachedProviderTaskMaxAge = generation.DetachedProviderTaskMaxAge
	detachedProviderPollDelay  = generation.DetachedProviderPollDelay
	idempotentCreateAttempts   = generation.IdempotentCreateMaxAttempts
)

func protocolDetachedPolling(adapter protocol.Adapter, mode string) bool {
	return generation.ProtocolDetachedPolling(adapter, mode)
}

func uploadProtocolMedia(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, request *protocol.GenerationRequest) error {
	return generationEngineForContext(ctx).UploadProtocolMedia(ctx, input, adapter, request)
}

func executeIdempotentProtocolCreate(ctx context.Context, input canvasGenerationInput, spec protocol.RequestSpec, idempotent bool) ([]byte, *protocol.Result, error) {
	return generationEngineForContext(ctx).ExecuteIdempotentProtocolCreate(ctx, input, spec, idempotent)
}

// recordProtocolProviderTask 在提交成功后立即保存上游任务 ID。
func recordProtocolProviderTask(ctx context.Context, providerTaskID string) error {
	metadata, ok := ctx.Value(providerAnalyticsKey{}).(providerAnalyticsContext)
	if !ok || metadata.Service == nil || metadata.TaskID == "" || strings.TrimSpace(providerTaskID) == "" {
		return nil
	}
	next := time.Now().Add(detachedProviderPollDelay)
	return metadata.Service.recordWorkflowProviderRequest(ctx, providerTaskID, "accepted", &next)
}

func detachedProtocolPending(taskID string, stage string, queueAhead int) error {
	return generation.DetachedProtocolPending(taskID, stage, queueAhead)
}

func detachedPollDelay(queueAhead int) time.Duration {
	return generation.DetachedPollDelay(queueAhead)
}
