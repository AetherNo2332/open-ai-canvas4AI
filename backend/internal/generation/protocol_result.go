package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"yingce/backend/internal/generation/polling"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/outbound"
	"yingce/backend/internal/protocol"
)

const (
	defaultHTTPTimeout          = 5 * time.Minute
	maxFallbackResponseBytes    = 64 << 20
	DetachedProviderTaskMaxAge  = 48 * time.Hour
	DetachedProviderPollDelay   = 15 * time.Second
	IdempotentCreateMaxAttempts = 3
)

// ErrProtocolResultNotReady 表示上游已报告完成，但独立结果清单尚未返回媒体地址。
var ErrProtocolResultNotReady = errors.New("声明式协议结果清单没有返回媒体地址")

// ProtocolDetachedPolling 判断该模式下的声明式协议是否采用分离式后台排队回查。
func ProtocolDetachedPolling(adapter protocol.Adapter, mode string) bool {
	return adapter != nil && adapter.Metadata().DetachedPolling && (mode == "video" || mode == "image")
}

// DetachedProtocolPending 生成分离式回查的“继续等待”信号。
func DetachedProtocolPending(taskID string, stage string, queueAhead int) error {
	return StatePendingError{
		TaskID:    taskID,
		Stage:     kernel.TruncateRunes(strings.TrimSpace(stage), 120),
		Detached:  true,
		PollDelay: DetachedPollDelay(queueAhead),
	}
}

// DetachedPollDelay 根据前方排队条数动态拉长分离式回查间隔。
func DetachedPollDelay(queueAhead int) time.Duration {
	switch {
	case queueAhead > 500:
		return 2 * time.Minute
	case queueAhead > 100:
		return time.Minute
	case queueAhead > 20:
		return 30 * time.Second
	default:
		return DetachedProviderPollDelay
	}
}

// DeclarativePollPolicy 返回指定生成模式的默认轮询策略。
func (e *Engine) DeclarativePollPolicy(ctx context.Context, mode string, asyncTransientRetries int) polling.Policy {
	if mode == "video" {
		if e != nil && e.deps.Lifecycle != nil {
			return e.deps.Lifecycle.DefaultVideoPollPolicy()
		}
		return polling.Policy{
			InitialDelay:          polling.DefaultInterval,
			Interval:              polling.DefaultInterval,
			MaxNotFoundMisses:     3,
			MaxMalformedResponses: 3,
			MaxDownloadTries:      3,
			RetryTransient:        true,
			Sleep:                 polling.SleepContext,
			Translate:             TranslatePollError,
		}
	}
	return polling.Policy{
		Interval:            2500 * time.Millisecond,
		MaxNotFoundMisses:   1,
		MaxDownloadTries:    3,
		TransientRetryLimit: asyncTransientRetries,
		Sleep:               polling.SleepContext,
		Translate:           TranslatePollError,
	}
}

// TranslatePollError 将 generation 域错误适配为 polling 可识别的稳定错误事实。
func TranslatePollError(err error) error {
	var httpErr HTTPError
	if errors.As(err, &httpErr) {
		return &polling.HTTPStatusError{StatusCode: httpErr.StatusCode, Status: httpErr.Status, Body: httpErr.Body, RetryAfter: httpErr.RetryAfter, Cause: err}
	}
	var decode ResponseDecodeError
	if errors.As(err, &decode) {
		return &polling.ResponseDecodeError{Cause: err}
	}
	var circuit CircuitOpenError
	if errors.As(err, &circuit) {
		return &polling.RetryableSignal{Cause: err}
	}
	return err
}

// FinishProtocolAdapterResult 优先消费 create/poll 已带回的输出，必要时下载独立结果端点。
func (e *Engine) FinishProtocolAdapterResult(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, taskID string, result *protocol.Result, pollPolicy polling.Policy) (map[string]interface{}, error) {
	if protocol.ResultHasOutput(input.Mode, result) {
		return e.FinishProtocolResult(ctx, input.Config, input.Mode, taskID, result, pollPolicy)
	}
	resultAdapter, ok := protocol.ResultEndpoint(adapter)
	if !ok {
		return e.FinishProtocolResult(ctx, input.Config, input.Mode, taskID, result, pollPolicy)
	}
	spec, err := resultAdapter.BuildResult(ctx, protocol.PollContext{BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: taskID})
	if err != nil {
		return nil, err
	}
	data, mimeType, err := e.downloadAdapterResultPayload(ctx, input, taskID, spec, pollPolicy)
	if err != nil {
		return nil, fmt.Errorf("声明式协议结果下载失败：%w", err)
	}
	if len(data) == 0 {
		return nil, errors.New("声明式协议结果下载返回空内容")
	}
	mimeType = strings.TrimSpace(strings.Split(mimeType, ";")[0])
	if mimeType == "application/json" || strings.HasSuffix(mimeType, "+json") {
		return e.finishJSONResultManifest(ctx, input, adapter, request, spec, taskID, data, pollPolicy)
	}
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	downloaded, err := wrapDownloadedMediaResult(input.Mode, mimeType, data)
	if err != nil {
		return nil, err
	}
	return e.FinishProtocolResult(ctx, input.Config, input.Mode, taskID, downloaded, pollPolicy)
}

func (e *Engine) downloadAdapterResultPayload(ctx context.Context, input Input, taskID string, spec protocol.RequestSpec, pollPolicy polling.Policy) ([]byte, string, error) {
	download := func(ctx context.Context) ([]byte, string, error) {
		return e.ExecuteProtocolBinaryRequest(WithRequestKind(ctx, "download"), input.Config, spec)
	}
	if input.Mode == "video" {
		return polling.Download(ctx, taskID, pollPolicy, download)
	}
	return download(ctx)
}

func (e *Engine) finishJSONResultManifest(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, spec protocol.RequestSpec, taskID string, data []byte, pollPolicy polling.Policy) (map[string]interface{}, error) {
	state, parseErr := adapter.ParsePoll(ctx, protocol.PollContext{BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: taskID}, data)
	if parseErr != nil {
		return nil, fmt.Errorf("解析声明式协议结果清单失败：%w", parseErr)
	}
	if state.Status == protocol.StatusFailed || state.Status == protocol.StatusCancelled {
		return nil, e.recordAndBuildTerminalFailure(ctx, state.Status, state.Message, taskID)
	}
	if !protocol.ResultHasOutput(input.Mode, state.Result) {
		return nil, ErrProtocolResultNotReady
	}
	manifestURL, parseErr := ProtocolRequestURL(input.Config.BaseURL, spec)
	if parseErr != nil {
		return nil, parseErr
	}
	if err := protocol.ResolveResultMediaURLs(manifestURL, state.Result); err != nil {
		return nil, err
	}
	return e.FinishProtocolResult(ctx, input.Config, input.Mode, taskID, state.Result, pollPolicy)
}

func wrapDownloadedMediaResult(mode, mimeType string, data []byte) (*protocol.Result, error) {
	reference := protocol.MediaReference{DataURL: DataURL(mimeType, data), MIMEType: mimeType}
	downloaded := &protocol.Result{}
	switch mode {
	case "image":
		downloaded.Images = []protocol.MediaReference{reference}
	case "video":
		downloaded.Videos = []protocol.MediaReference{reference}
	case "audio":
		downloaded.Audios = []protocol.MediaReference{reference}
	default:
		return nil, fmt.Errorf("声明式协议结果下载不支持生成模式 %s", mode)
	}
	return downloaded, nil
}

// FinishProtocolResult 将协议结果中的文本或媒体引用归一为任务输出载荷。
func (e *Engine) FinishProtocolResult(ctx context.Context, config Config, mode string, taskID string, result *protocol.Result, pollPolicy polling.Policy) (map[string]interface{}, error) {
	if result == nil {
		return nil, errors.New("声明式协议已完成但没有返回结果")
	}
	if mode == "text" {
		return protocol.TextResultOutput(result), nil
	}
	references, err := protocol.ResultMediaReferences(mode, result)
	if err != nil {
		return nil, err
	}
	if e != nil && e.deps.Lifecycle != nil {
		if output, handled, recErr := e.deps.Lifecycle.RecoverProtocolMedia(ctx, config, mode, references); handled {
			if recErr == nil {
				protocol.AttachResultUsage(output, mode, result)
			}
			return output, recErr
		}
	}
	items := make([]protocol.DownloadedMedia, 0, len(references))
	for _, reference := range references {
		data, mimeType, dlErr := e.downloadResultReference(ctx, config, mode, taskID, reference, pollPolicy)
		if dlErr != nil {
			return nil, dlErr
		}
		items = append(items, protocol.DownloadedMedia{Data: data, MIMEType: mimeType})
	}
	return protocol.MediaResultOutput(mode, result, items)
}

func (e *Engine) downloadResultReference(ctx context.Context, config Config, mode, taskID string, reference protocol.MediaReference, pollPolicy polling.Policy) ([]byte, string, error) {
	if mode == "video" {
		return polling.Download(ctx, taskID, pollPolicy, func(ctx context.Context) ([]byte, string, error) {
			return e.ProtocolMediaBytesOnce(ctx, config, reference)
		})
	}
	return e.ProtocolMediaBytes(ctx, config, reference)
}

// ProtocolMediaBytes 带有限重试下载协议结果或输入参考媒体。
func (e *Engine) ProtocolMediaBytes(ctx context.Context, config Config, reference protocol.MediaReference) ([]byte, string, error) {
	var data []byte
	var mimeType string
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		data, mimeType, err = e.ProtocolMediaBytesOnce(ctx, config, reference)
		if err == nil {
			return data, mimeType, nil
		}
		if attempt == 2 || !protocol.RetryableMediaDownload(err) {
			break
		}
		if waitErr := polling.SleepContext(ctx, time.Duration(attempt+1)*time.Second); waitErr != nil {
			return nil, "", fmt.Errorf("声明式协议媒体结果下载失败：%w", waitErr)
		}
	}
	return nil, "", fmt.Errorf("声明式协议媒体结果下载失败：%w", err)
}

// ProtocolMediaBytesOnce 单次解码或下载媒体引用。
func (e *Engine) ProtocolMediaBytesOnce(ctx context.Context, config Config, reference protocol.MediaReference) ([]byte, string, error) {
	if strings.TrimSpace(reference.DataURL) != "" {
		mimeType, data, err := DecodeDataURL(reference.DataURL)
		return data, mimeType, err
	}
	value := strings.TrimSpace(reference.URL)
	if value == "" {
		return nil, "", errors.New("声明式协议媒体结果地址为空")
	}
	data, mimeType, err := e.downloadExternalBinary(WithRequestKind(ctx, "download"), config, value)
	return data, NormalizedMediaMimeType(mimeType, data), err
}

func (e *Engine) doBinary(ctx context.Context, req *http.Request) ([]byte, string, error) {
	if e != nil && e.deps.Transport != nil {
		return e.deps.Transport.Do(ctx, req)
	}
	return standaloneHTTPBinary(req)
}

func (e *Engine) downloadExternalBinary(ctx context.Context, config Config, rawURL string) ([]byte, string, error) {
	if e != nil && e.deps.Transport != nil {
		return e.deps.Transport.DownloadExternal(ctx, config, rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	if SameProviderOrigin(config.BaseURL, rawURL) {
		ApplyProviderAuth(req, config)
		outbound.ApplyOutboundHeaders(req, config.Headers)
	}
	return standaloneHTTPBinary(req)
}

func standaloneHTTPBinary(req *http.Request) ([]byte, string, error) {
	if _, err := outbound.ValidateOutboundURL(req.URL.String()); err != nil {
		return nil, "", err
	}
	outbound.ApplyDefaultOutboundHeaders(req)
	timeout := defaultHTTPTimeout
	if deadline, ok := req.Context().Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining
		}
	}
	resp, err := outbound.OutboundHTTPClient(timeout).Do(req)
	if err != nil {
		return nil, "", ConnectionError(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFallbackResponseBytes+1))
	if err != nil {
		return nil, "", ConnectionError(err)
	}
	if int64(len(data)) > maxFallbackResponseBytes {
		return nil, "", fmt.Errorf("上游响应超过 %d 字节限制", maxFallbackResponseBytes)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", HTTPError{
			StatusCode: resp.StatusCode,
			Status:     resp.Status,
			Body:       string(data),
			RetryAfter: ParseRetryAfter(resp.Header.Get("Retry-After"), time.Now()),
		}
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func decodeJSONResponse(data []byte, mimeType string, target interface{}) error {
	if !strings.Contains(mimeType, "json") && !json.Valid(data) {
		return ResponseDecodeError{Err: fmt.Errorf("接口返回非 JSON 内容：%s", mimeType)}
	}
	if err := json.Unmarshal(data, target); err != nil {
		return ResponseDecodeError{Err: err}
	}
	if payload, ok := target.(*map[string]interface{}); ok {
		if _, rawMessage, failed := PayloadBusinessFailure(*payload); failed {
			return NewPayloadError(rawMessage, PayloadErrorMessage(rawMessage))
		}
		if errValue, ok := (*payload)["error"].(map[string]interface{}); ok && StringField(errValue, "message") != "" {
			rawMessage := StringField(errValue, "message")
			return NewPayloadError(rawMessage, PayloadErrorMessage(rawMessage))
		}
	}
	return nil
}
