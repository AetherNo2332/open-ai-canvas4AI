// 声明式协议插件宿主与接口类型校验：核心执行引擎已迁至 internal/generation。

package app

import (
	"context"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func runDeclarativeProtocolTask(ctx context.Context, input canvasGenerationInput) (map[string]interface{}, error) {
	return generationEngineForContext(ctx).RunDeclarative(ctx, input)
}

func runProtocolAdapterTask(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter) (map[string]interface{}, error) {
	return runProtocolAdapterTaskWithPolicy(ctx, input, adapter, declarativeProtocolPollPolicy(input.Mode))
}

func declarativeProtocolPollPolicy(mode string) videoPollPolicy {
	return standaloneGenerationEngine().DeclarativePollPolicy(context.Background(), mode, asyncPollTransientRetries())
}

const asyncPollTransientRetriesEnv = "CANVAS_ASYNC_POLL_TRANSIENT_RETRIES"

func asyncPollTransientRetries() int {
	return generation.AsyncPollTransientRetries()
}

func runProtocolAdapterTaskWithPolicy(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, policy videoPollPolicy) (map[string]interface{}, error) {
	return generationEngineForContext(ctx).RunProtocolAdapterTaskWithPolicy(ctx, input, adapter, policy)
}

func prepareProtocolCreateRequest(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, request *protocol.GenerationRequest) (protocol.RequestSpec, error) {
	return generationEngineForContext(ctx).PrepareProtocolCreateRequest(ctx, input, adapter, request)
}

func parseProtocolCreateResult(ctx context.Context, adapter protocol.Adapter, request protocol.GenerationRequest, body []byte, streamedResult *protocol.Result) (protocol.CreateResult, error) {
	return generation.ParseProtocolCreateResult(ctx, adapter, request, body, streamedResult)
}

func extractProviderTaskID(body []byte) (string, error) {
	return generation.ExtractProviderTaskID(body)
}

func queryProtocolAdapterVideoTask(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, taskID string) (map[string]interface{}, string, error) {
	return generationEngineForContext(ctx).QueryProtocolVideoTask(ctx, input, adapter, taskID)
}

func validateGenerationInterface(mode string, interfaceType string) error {
	return generation.ValidateInterfaceStandalone(mode, interfaceType)
}

func (s *Service) validateGenerationInterface(mode string, interfaceType string) error {
	return s.generationEngine().ValidateInterface(mode, interfaceType)
}

func validateGenerationInterfaceWithRegistry(registry *protocol.Registry, mode string, interfaceType string) error {
	return generation.ValidateInterfaceWithRegistry(registry, mode, interfaceType)
}

func finishDeclarativeTextCreate(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, request protocol.GenerationRequest, spec protocol.RequestSpec, policy videoPollPolicy) (map[string]interface{}, error) {
	return generationEngineForContext(ctx).FinishDeclarativeTextCreate(ctx, input, adapter, request, spec, policy)
}
