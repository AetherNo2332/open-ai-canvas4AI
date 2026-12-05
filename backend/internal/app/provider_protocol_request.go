// 声明式协议插件的请求组装：实现已迁至 internal/generation，此处保留未导出转发以兼容现有调用点与测试。

package app

import (
	"context"
	"io"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func protocolRequestFromInput(input canvasGenerationInput) protocol.GenerationRequest {
	return generation.ProtocolRequestFromInput(input)
}

func protocolImageReferences(input canvasGenerationInput) []protocol.MediaReference {
	return generation.ProtocolImageReferences(input)
}

func protocolMediaReferences(values []providerMedia, kind string) []protocol.MediaReference {
	return generation.ProtocolMediaReferences(values, kind)
}

func executeProtocolRequest(ctx context.Context, config providerConfig, spec protocol.RequestSpec) ([]byte, error) {
	return generationEngineForContext(ctx).ExecuteProtocolRequest(ctx, config, spec)
}

func executeProtocolBinaryRequest(ctx context.Context, config providerConfig, spec protocol.RequestSpec) ([]byte, string, error) {
	return generationEngineForContext(ctx).ExecuteProtocolBinaryRequest(ctx, config, spec)
}

func executeProtocolBinaryRequestWithConsumer(ctx context.Context, config providerConfig, spec protocol.RequestSpec, consume func(string, []byte)) ([]byte, string, error) {
	return generationEngineForContext(ctx).ExecuteProtocolBinaryRequestWithConsumer(ctx, config, spec, consume)
}

func protocolRequestBody(ctx context.Context, config providerConfig, spec protocol.RequestSpec) (io.Reader, string, error) {
	return generationEngineForContext(ctx).ProtocolRequestBody(ctx, config, spec)
}

func protocolBodyObject(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}
