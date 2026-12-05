// 声明式协议插件的结果处理：实现已迁至 internal/generation，此处保留未导出转发与宿主兼容别名。

package app

import (
	"context"
	"strings"
	"time"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func appendProtocolQuery(rawURL string, values map[string][]string) (string, error) {
	return protocol.AppendQuery(rawURL, values)
}

func finishProtocolResult(ctx context.Context, config providerConfig, mode string, taskID string, result *protocol.Result, pollPolicy videoPollPolicy) (map[string]interface{}, error) {
	return generationEngineForContext(ctx).FinishProtocolResult(ctx, config, mode, taskID, result, pollPolicy)
}

func finishProtocolAdapterResult(ctx context.Context, input canvasGenerationInput, adapter protocol.Adapter, request protocol.GenerationRequest, taskID string, result *protocol.Result, pollPolicy videoPollPolicy) (map[string]interface{}, error) {
	return generationEngineForContext(ctx).FinishProtocolAdapterResult(ctx, input, adapter, request, taskID, result, pollPolicy)
}

var errProtocolResultNotReady = generation.ErrProtocolResultNotReady

const (
	protocolLateResultGrace    = protocol.LateResultGrace
	protocolLateResultMaxPolls = protocol.LateResultMaxPolls
	protocolLateResultStage    = protocol.LateResultStage
)

type protocolLateResultWait struct {
	protocol.LateResultWait
}

func (w *protocolLateResultWait) keepWaiting(now time.Time) bool {
	return w.LateResultWait.KeepWaiting(now)
}

func protocolResultReady(mode string, result *protocol.Result, adapter protocol.Adapter) bool {
	return protocol.ResultReady(mode, result, adapter)
}

func protocolMediaBytes(ctx context.Context, config providerConfig, reference protocol.MediaReference) ([]byte, string, error) {
	return generationEngineForContext(ctx).ProtocolMediaBytes(ctx, config, reference)
}

func protocolMediaBytesOnce(ctx context.Context, config providerConfig, reference protocol.MediaReference) ([]byte, string, error) {
	return generationEngineForContext(ctx).ProtocolMediaBytesOnce(ctx, config, reference)
}

func retryableProtocolMediaDownload(err error) bool {
	return protocol.RetryableMediaDownload(err)
}

// providerTaskTerminalError 表示协议适配器已从上游响应解析出明确的失败或取消终态。
type providerTaskTerminalError = generation.TerminalError

// protocolTaskFailure 构造终态错误，并把同一个终态写回本次上游任务的计费根日志。
func protocolTaskFailure(ctx context.Context, status protocol.Status, message, taskID string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "上游返回失败状态"
	}
	failure := providerTaskTerminalError{TaskID: taskID, Status: status, Message: message}
	recordProviderTaskTerminalFailure(ctx, failure)
	return failure
}

func resolveProtocolResultMediaURLs(baseURL string, spec protocol.RequestSpec, result *protocol.Result) error {
	manifestURL, parseErr := protocolRequestURL(baseURL, spec)
	if parseErr != nil {
		return parseErr
	}
	return protocol.ResolveResultMediaURLs(manifestURL, result)
}
