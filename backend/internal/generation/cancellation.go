package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/outbound"
	"yingce/backend/internal/protocol"
)

// CancellationOutcome 表示向上游对账取消请求后的确认结果。
type CancellationOutcome string

const (
	CancellationPending   CancellationOutcome = "pending"
	CancellationConfirmed CancellationOutcome = "confirmed"
	CancellationSucceeded CancellationOutcome = "succeeded"
	CancellationFailed    CancellationOutcome = "failed"
)

// SupportsBuiltInCancellation 判断内置手写协议是否支持安全的上游取消与对账。
func SupportsBuiltInCancellation(interfaceType string) bool {
	return interfaceType == string(model.ChannelInterfaceGeminiVeo) || model.IsVolcengineArkVideoProtocol(model.ChannelInterfaceType(interfaceType))
}

// SupportsCancellation 判断协议（含分离式声明式插件）是否支持安全的上游取消。
func (e *Engine) SupportsCancellation(ctx context.Context, interfaceType string) bool {
	if SupportsBuiltInCancellation(interfaceType) {
		return true
	}
	_, _, ok := e.declarativeCancellationAdapter(ctx, interfaceType)
	return ok
}

func (e *Engine) declarativeCancellationAdapter(ctx context.Context, interfaceType string) (context.Context, protocol.Adapter, bool) {
	ctx = e.withRegistry(ctx)
	adapter, ok := DeclarativeProtocolAdapterForContext(ctx, strings.TrimSpace(interfaceType))
	if !ok {
		return ctx, nil, false
	}
	metadata := adapter.Metadata()
	return ctx, adapter, metadata.DetachedPolling && metadata.Cancel != "" && metadata.Poll != ""
}

// CancelProviderTask 向下游发送供应商取消请求。
func (e *Engine) CancelProviderTask(ctx context.Context, input Input, providerRequestID string) error {
	if SupportsBuiltInCancellation(input.Config.InterfaceType) {
		return e.cancelBuiltInProviderTask(ctx, input.Config, providerRequestID)
	}
	ctx, adapter, ok := e.declarativeCancellationAdapter(ctx, input.Config.InterfaceType)
	if !ok {
		return errors.New("当前上游协议不支持取消")
	}
	request := ProtocolRequestFromInput(input)
	spec, err := adapter.BuildCancel(ctx, protocol.PollContext{
		BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: providerRequestID,
	})
	if err != nil {
		return err
	}
	_, err = e.ExecuteProtocolRequest(ctx, input.Config, spec)
	return err
}

// QueryProviderCancellation 查询上游任务在取消请求后的最终状态（仅读状态，不下载产物）。
func (e *Engine) QueryProviderCancellation(ctx context.Context, input Input, providerRequestID string) (CancellationOutcome, string, error) {
	if SupportsBuiltInCancellation(input.Config.InterfaceType) {
		return e.queryBuiltInCancellation(ctx, input.Config, providerRequestID)
	}
	ctx, adapter, ok := e.declarativeCancellationAdapter(ctx, input.Config.InterfaceType)
	if !ok {
		return "", "", errors.New("当前上游协议不支持取消状态查询")
	}
	request := ProtocolRequestFromInput(input)
	pollContext := protocol.PollContext{
		BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: providerRequestID,
	}
	spec, err := adapter.BuildPoll(ctx, pollContext)
	if err != nil {
		return "", "", err
	}
	body, err := e.ExecuteProtocolRequest(ctx, input.Config, spec)
	if err != nil {
		return "", "", err
	}
	state, err := adapter.ParsePoll(ctx, pollContext, body)
	if err != nil {
		return "", "", err
	}
	return mapDeclarativeCancellationState(state), firstCancellationLabel(state), nil
}

func mapDeclarativeCancellationState(state protocol.PollResult) CancellationOutcome {
	switch state.Status {
	case protocol.StatusCancelled:
		return CancellationConfirmed
	case protocol.StatusSucceeded:
		return CancellationSucceeded
	case protocol.StatusFailed:
		return CancellationFailed
	default:
		return CancellationPending
	}
}

func firstCancellationLabel(state protocol.PollResult) string {
	status := string(state.Status)
	switch state.Status {
	case protocol.StatusFailed:
		return kernel.FirstNonEmpty(state.Message, status)
	case protocol.StatusCancelled, protocol.StatusSucceeded:
		return status
	default:
		return kernel.FirstNonEmpty(state.Stage, status)
	}
}

func (e *Engine) cancelBuiltInProviderTask(ctx context.Context, config Config, providerRequestID string) error {
	switch {
	case config.InterfaceType == string(model.ChannelInterfaceGeminiVeo):
		path := "/" + strings.TrimLeft(providerRequestID, "/") + ":cancel"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, GeminiVeoURL(config.BaseURL, path), bytes.NewReader([]byte("{}")))
		if err != nil {
			return err
		}
		req.Header.Set("x-goog-api-key", config.APIKey)
		req.Header.Set("Content-Type", "application/json")
		outbound.ApplyOutboundHeaders(req, config.Headers)
		data, mimeType, err := e.doBinary(ctx, req)
		if err != nil {
			return err
		}
		var out map[string]any
		return decodeJSONResponse(data, mimeType, &out)
	case model.IsVolcengineArkVideoProtocol(model.ChannelInterfaceType(config.InterfaceType)):
		path := "/contents/generations/tasks/" + url.PathEscape(providerRequestID)
		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, ChannelAPIURL(config.BaseURL, path), nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+config.APIKey)
		outbound.ApplyOutboundHeaders(req, config.Headers)
		data, _, err := e.doBinary(ctx, req)
		if err != nil {
			return err
		}
		if len(bytes.TrimSpace(data)) > 0 && !json.Valid(data) {
			return errors.New("上游取消接口返回了无法识别的内容")
		}
		return nil
	default:
		return errors.New("当前上游协议不支持取消")
	}
}

func (e *Engine) queryBuiltInCancellation(ctx context.Context, config Config, providerRequestID string) (CancellationOutcome, string, error) {
	switch {
	case config.InterfaceType == string(model.ChannelInterfaceGeminiVeo):
		return e.queryGeminiCancellation(ctx, config, providerRequestID)
	case model.IsVolcengineArkVideoProtocol(model.ChannelInterfaceType(config.InterfaceType)):
		return e.queryArkCancellation(ctx, config, providerRequestID)
	default:
		return "", "", errors.New("当前上游协议不支持取消状态查询")
	}
}

func (e *Engine) queryGeminiCancellation(ctx context.Context, config Config, providerRequestID string) (CancellationOutcome, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, GeminiVeoURL(config.BaseURL, "/"+strings.TrimLeft(providerRequestID, "/")), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("x-goog-api-key", config.APIKey)
	outbound.ApplyOutboundHeaders(req, config.Headers)
	data, mimeType, err := e.doBinary(ctx, req)
	if err != nil {
		return "", "", err
	}
	var operation map[string]any
	// Gemini 用 operation.error 表示取消终态，不能经过通用 map[string]any 业务错误拦截器提前转换成 PayloadError。
	if !strings.Contains(mimeType, "json") && !json.Valid(data) {
		return "", "", ResponseDecodeError{Err: fmt.Errorf("接口返回非 JSON 内容：%s", mimeType)}
	}
	if err := json.Unmarshal(data, &operation); err != nil {
		return "", "", ResponseDecodeError{Err: err}
	}
	if done, _ := operation["done"].(bool); !done {
		return CancellationPending, "running", nil
	}
	if errorValue, ok := operation["error"].(map[string]any); ok {
		code := strings.TrimSpace(fmt.Sprint(errorValue["code"]))
		message := strings.ToLower(StringField(errorValue, "message"))
		if code == "1" || code == "1.0" || strings.Contains(message, "cancel") {
			return CancellationConfirmed, "cancelled", nil
		}
		return CancellationFailed, kernel.FirstNonEmpty(message, "failed"), nil
	}
	return CancellationSucceeded, "succeeded", nil
}

func (e *Engine) queryArkCancellation(ctx context.Context, config Config, providerRequestID string) (CancellationOutcome, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ChannelAPIURL(config.BaseURL, "/contents/generations/tasks/"+url.PathEscape(providerRequestID)), nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+config.APIKey)
	outbound.ApplyOutboundHeaders(req, config.Headers)
	data, mimeType, err := e.doBinary(ctx, req)
	if err != nil {
		return "", "", err
	}
	var state map[string]any
	if err := decodeJSONResponse(data, mimeType, &state); err != nil {
		return "", "", err
	}
	if nested, ok := state["data"].(map[string]any); ok {
		state = nested
	}
	status := strings.ToLower(strings.TrimSpace(StringField(state, "status")))
	switch status {
	case "cancelled", "canceled":
		return CancellationConfirmed, status, nil
	case "succeeded", "completed":
		return CancellationSucceeded, status, nil
	case "failed", "expired":
		return CancellationFailed, status, nil
	case "queued", "running", "processing", "pending":
		return CancellationPending, status, nil
	default:
		return CancellationPending, kernel.FirstNonEmpty(status, "unknown"), nil
	}
}
