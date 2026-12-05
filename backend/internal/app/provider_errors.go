// 供应商调用的错误类型与用户可读文案。
//
// 原始上游错误（状态码、响应体片段）只进诊断与调用日志；返回给用户的文案按类别归一，
// 不泄露密钥、内部地址或冗长响应体。

package app

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/model"
)

type (
	providerError               = generation.UpstreamError
	providerPayloadError        = generation.PayloadError
	providerHTTPError           = generation.HTTPError
	providerResponseDecodeError = generation.ResponseDecodeError
	providerCircuitOpenError    = generation.CircuitOpenError
	providerStatePendingError   = generation.StatePendingError
)

type providerAnalyticsKey struct{}

type providerAnalyticsContext struct {
	Service           *Service
	Billing           taskBillingLifecycle
	UserID            string
	TaskID            string
	TraceID           string
	RequestID         string
	BillingOrderID    string
	BillingMode       string
	Capability        string
	Operation         string
	ChannelID         string
	ProxyURL          string
	Model             string
	VideoSeconds      int
	RequestKind       string
	ProviderRequestID string
	ConcurrencyLimit  int
}

func withProviderAnalytics(ctx context.Context, service *Service, task model.Task) context.Context {
	metadata := providerAnalyticsContext{Service: service, UserID: task.UserID, TaskID: task.ID, TraceID: task.TraceID, RequestID: task.RequestID, BillingOrderID: task.BillingOrderID, Capability: capabilityFromTaskType(task.Type), Operation: task.Operation, Model: task.Model, ProviderRequestID: task.ProviderRequestID}
	if service != nil {
		metadata.Billing = service.taskBilling()
	}
	// 账单模式随请求上下文传递，流式协议据此只为 Token 计费开启 usage 终态块。
	if service != nil && task.BillingOrderID != "" {
		if order, err := service.repo.BillingOrder(task.BillingOrderID); err == nil {
			metadata.BillingMode = order.BillingMode
		}
	}
	var input struct {
		Mode   string         `json:"mode"`
		Config providerConfig `json:"config"`
	}
	if json.Unmarshal([]byte(task.InputJSON), &input) == nil {
		metadata.ChannelID = firstNonEmpty(input.Config.ChannelID, systemChannelIDFromBaseURL(input.Config.BaseURL))
		metadata.Model = firstNonEmpty(input.Config.ChannelModelKey, input.Config.Model, metadata.Model)
		metadata.VideoSeconds, _ = strconv.Atoi(input.Config.VideoSeconds)
		if normalized := normalizeCapability(input.Mode); normalized != "" {
			metadata.Capability = normalized
		}
		if metadata.ChannelID != "" && service != nil {
			if ch, err := service.repo.SystemChannel(metadata.ChannelID); err == nil {
				metadata.ProxyURL = ch.ProxyURL
			}
		}
	}
	return context.WithValue(ctx, providerAnalyticsKey{}, metadata)
}

func resumedProviderRequestID(ctx context.Context) string {
	if id := generation.ResumedProviderRequestIDFromContext(ctx); id != "" {
		return id
	}
	metadata, _ := ctx.Value(providerAnalyticsKey{}).(providerAnalyticsContext)
	return strings.TrimSpace(metadata.ProviderRequestID)
}

func withProviderRequestKind(ctx context.Context, requestKind string) context.Context {
	ctx = generation.WithRequestKind(ctx, requestKind)
	metadata, ok := ctx.Value(providerAnalyticsKey{}).(providerAnalyticsContext)
	if !ok {
		return ctx
	}
	metadata.RequestKind = requestKind
	return context.WithValue(ctx, providerAnalyticsKey{}, metadata)
}

const volcengineSpeechResourceDeniedMessage = generation.VolcengineSpeechResourceDeniedMessage

func speechResourceDeniedUserMessage(raw string) string {
	return generation.SpeechResourceDeniedUserMessage(raw)
}

func providerUserFacingErrorMessage(err error) string {
	return generation.UserFacingErrorMessage(err)
}

func providerPayloadErrorCategory(raw string) (string, bool) {
	return generation.PayloadErrorCategory(raw)
}

func providerPayloadErrorMessage(raw string) string {
	return generation.PayloadErrorMessage(raw)
}
