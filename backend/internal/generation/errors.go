package generation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"yingce/backend/internal/kernel"
)

const (
	ContentModerationErrorCode            = "sensitive_words_detected"
	VolcengineSpeechResourceDeniedMessage = "语音合成服务未开通，或音色与模型版本不匹配。请在火山引擎控制台开通语音合成 1.0，并确认当前音色属于这一版本"
)

var (
	errorURLPattern       = regexp.MustCompile(`(?i)https?://[^\s<>"'，。；）]+`)
	errorSensitivePattern = regexp.MustCompile(`(?i)余额|额度|配额|欠费|账单|充值|计费|密钥|密码|令牌|balance|quota|billing|credit|payment|funds|wallet|api[ _-]?key|authorization|bearer|cookie|(?:access|refresh|auth|session)[ _-]?token|token\s*[=:]|secret|password|credential|sk-[a-z0-9]|tenant|trace[ _-]?id|request[ _-]?id|internal stack|stack\s*trace|dial tcp|no such host|prompt\s*[=:]`)
)

// PayloadError 在进程内保留上游原始原因；对调用方只暴露归类后的稳定文案。
type PayloadError struct {
	raw     string
	message string
}

// NewPayloadError 构造带原始原因与对外稳定文案的 PayloadError。
func NewPayloadError(raw, message string) PayloadError {
	return PayloadError{raw: raw, message: message}
}

func (e PayloadError) Error() string { return e.message }
func (e PayloadError) Raw() string   { return e.raw }

// ResponseDecodeError 表示上游响应解码失败。
type ResponseDecodeError struct {
	Err error
}

func (e ResponseDecodeError) Error() string { return e.Err.Error() }
func (e ResponseDecodeError) Unwrap() error { return e.Err }

// CircuitOpenError 表示当前渠道因连续失败处于熔断状态。
type CircuitOpenError struct{}

func (CircuitOpenError) Error() string {
	return "当前渠道连续失败，已暂时熔断，请稍后重试"
}

// HTTPError 是上游 HTTP 失败的结构化错误。
type HTTPError struct {
	StatusCode int
	Status     string
	Body       string
	RetryAfter time.Duration
}

func (e HTTPError) Error() string {
	if e.StatusCode == http.StatusBadRequest || e.StatusCode == http.StatusUnprocessableEntity {
		return ErrorWithDetail(e.summary(), e.Body)
	}
	if message := SpeechResourceDeniedUserMessage(e.Body); (e.StatusCode == http.StatusUnauthorized || e.StatusCode == http.StatusForbidden) && message != "" {
		return message
	}
	return AppendErrorDetail(e.summary(), e.Body)
}

func (e HTTPError) summary() string {
	switch e.StatusCode {
	case 524:
		return "上游网关超时（524）：模型请求可能仍在服务端执行并产生费用，请勿立即重试，请先到供应商后台核对任务或账单"
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "模型服务拒绝了请求，请检查模型和参数"
	case http.StatusUnauthorized, http.StatusForbidden:
		return "模型服务鉴权失败，请检查 API Key 和模型权限"
	case http.StatusPaymentRequired:
		return "模型服务余额不足（HTTP 402），请到渠道供应商充值或更换渠道后重试"
	case http.StatusNotFound:
		return "模型或模型接口不存在，请检查渠道配置"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "模型服务响应超时，请稍后重试"
	case http.StatusTooManyRequests:
		return "模型服务请求过于频繁或额度不足，请稍后重试"
	}
	if e.StatusCode >= http.StatusInternalServerError {
		return fmt.Sprintf("模型服务暂时不可用（HTTP %d）", e.StatusCode)
	}
	return fmt.Sprintf("模型服务请求失败（HTTP %d）", e.StatusCode)
}

// SpeechResourceDeniedUserMessage 识别火山语音合成未授权资源的固定错误提示。
func SpeechResourceDeniedUserMessage(raw string) string {
	if strings.Contains(strings.ToLower(raw), "requested resource not granted") {
		return VolcengineSpeechResourceDeniedMessage
	}
	return ""
}

// StatePendingError 表示上游任务仍在处理或状态尚未同步，应继续查询原任务。
type StatePendingError struct {
	TaskID    string
	Cause     error
	Stage     string
	Detached  bool
	PollDelay time.Duration
}

func (e StatePendingError) Error() string {
	if e.Detached {
		return fmt.Sprintf("上游任务仍在排队或生成，将继续查询原任务（任务 %s）", e.TaskID)
	}
	return fmt.Sprintf("上游任务状态尚未同步，将继续查询原任务（任务 %s）", e.TaskID)
}

func (e StatePendingError) Unwrap() error { return e.Cause }

type (
	requestKindContextKey       struct{}
	submissionContextKey        struct{}
	resumedProviderIDContextKey struct{}
)

// WithRequestKind 在 context 中标注当前上游请求阶段（create/poll/download/upload/cancel）。
func WithRequestKind(ctx context.Context, kind string) context.Context {
	return context.WithValue(ctx, requestKindContextKey{}, strings.TrimSpace(kind))
}

// RequestKindFromContext 读取当前上下文中的请求阶段标识。
func RequestKindFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	kind, _ := ctx.Value(requestKindContextKey{}).(string)
	return strings.TrimSpace(kind)
}

// WithSubmissionKey 在 context 中写入本次持久化的幂等提交键。
func WithSubmissionKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, submissionContextKey{}, strings.TrimSpace(key))
}

// SubmissionKeyFromContext 读取上下文中的幂等提交键。
func SubmissionKeyFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	key, _ := ctx.Value(submissionContextKey{}).(string)
	return strings.TrimSpace(key)
}

// WithResumedProviderRequestID 在 context 中写入已提交的上游任务 ID，避免恢复时重复下单。
func WithResumedProviderRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, resumedProviderIDContextKey{}, strings.TrimSpace(id))
}

// ResumedProviderRequestIDFromContext 读取上下文中的恢复任务 ID。
func ResumedProviderRequestIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	id, _ := ctx.Value(resumedProviderIDContextKey{}).(string)
	return strings.TrimSpace(id)
}

// ConnectionError 将提前断连转换为明确的核对提示。
func ConnectionError(err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("模型服务连接提前关闭，未收到完整结果；请先核对中转站任务和扣费记录，再决定是否重试：%w", err)
	}
	return err
}

// ParseRetryAfter 解析上游 HTTP 响应的 Retry-After 头。
func ParseRetryAfter(value string, now time.Time) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at.Sub(now)
	}
	return 0
}

// ErrorDetail 只提取安全的错误消息字段，避免泄露密钥、HTML 网关或诊断信息。
func ErrorDetail(raw string) string {
	raw = strings.TrimSpace(raw)
	var payload any
	if json.Unmarshal([]byte(raw), &payload) == nil {
		raw = errorMessageField(payload)
	} else if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") {
		return ""
	}
	if strings.HasPrefix(raw, "{") || strings.HasPrefix(raw, "[") || strings.ContainsAny(raw, "<>") || errorSensitivePattern.MatchString(raw) {
		return ""
	}
	raw = errorURLPattern.ReplaceAllString(raw, "[链接已隐藏]")
	return kernel.TruncateRunes(strings.Join(strings.Fields(raw), " "), 1_500)
}

func errorMessageField(value any) string {
	switch value := value.(type) {
	case string:
		return strings.TrimSpace(value)
	case map[string]any:
		for _, key := range []string{"error", "message", "msg", "detail"} {
			if message := errorMessageField(value[key]); message != "" {
				return message
			}
		}
	}
	return ""
}

// ErrorWithDetail 根据上游原始错误归类并拼接脱敏明细。
func ErrorWithDetail(fallback, raw string) string {
	if message, ok := PayloadErrorCategory(raw); ok {
		fallback = message
	}
	return AppendErrorDetail(fallback, raw)
}

// AppendErrorDetail 将安全的上游明细附加到基础文案之后。
func AppendErrorDetail(fallback, raw string) string {
	if detail := ErrorDetail(raw); detail != "" && detail != fallback {
		return fallback + "；上游：" + detail
	}
	return fallback
}

// PayloadErrorMessage 返回带归类和脱敏明细的统一载荷失败文案。
func PayloadErrorMessage(raw string) string {
	return ErrorWithDetail("模型服务返回失败，请检查请求内容或渠道配置", raw)
}

// PayloadErrorCategory 把上游失败正文归类为稳定的用户可读原因。
func PayloadErrorCategory(raw string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(raw))
	if normalized == "" {
		return "", false
	}
	switch {
	case strings.Contains(normalized, "privacyinformation"), strings.Contains(normalized, "sensitivecontentdetected"):
		return "输入素材疑似包含真人形象，该模型拒绝生成，请更换为非真人素材或改用其他模型", true
	case containsAny(normalized, "safety", "moderation", "content policy", "blocked", "违反了关于", "防护限制", "安全策略", "内容安全", "违规内容"):
		return "请求内容未通过模型服务安全审核，请调整后重试", true
	case containsAny(normalized, "must be followed by tool messages", "insufficient tool messages following"):
		return "会话里的工具调用与结果不匹配，本轮已停止；这不是额度或提示词问题，如反复出现请反馈", true
	case containsAny(normalized, "quota", "insufficient", "balance", "billing"):
		return "模型服务额度不足，请检查渠道余额或配额", true
	case strings.Contains(normalized, "model") && containsAny(normalized, "not found", "permission", "access"):
		return "模型不存在或当前渠道未获得模型权限", true
	case isUnsupportedThinkingToolChoice(normalized):
		return "当前模型为思考/推理模式，不支持强制工具调用（tool_choice=required），请改用自动工具选择或更换非思考模式模型", true
	case containsAny(normalized, "invalid", "parameter", "argument"):
		return "模型服务拒绝了请求，请检查模型和参数", true
	}
	return "", false
}

func containsAny(text string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

func isUnsupportedThinkingToolChoice(normalized string) bool {
	if !strings.Contains(normalized, "tool_choice") {
		return false
	}
	if strings.Contains(normalized, "thinking") || strings.Contains(normalized, "reasoning") {
		return true
	}
	return strings.Contains(normalized, "not support") || strings.Contains(normalized, "unsupported")
}

// FailureDetails 提取供应商明确返回的错误码和短消息。
func FailureDetails(payload map[string]any) (string, string) {
	candidates := make([]map[string]any, 0, 3)
	for _, key := range []string{"error", "data"} {
		if nested, ok := payload[key].(map[string]any); ok {
			candidates = append(candidates, nested)
		}
	}
	candidates = append(candidates, payload)
	code, message := "", ""
	for _, candidate := range candidates {
		if code == "" {
			code = NormalizedErrorCode(candidate["code"])
		}
		if message == "" {
			for _, key := range []string{"message", "msg", "fail_reason"} {
				if message = strings.TrimSpace(StringField(candidate, key)); message != "" {
					break
				}
			}
		}
	}
	return code, kernel.TruncateRunes(message, 500)
}

// ResponseBusinessFailure 检查可能由多帧 JSON 组成的 HTTP 200 响应体是否包含业务失败。
func ResponseBusinessFailure(responseBody []byte) (string, string, bool) {
	if len(responseBody) == 0 {
		return "", "", false
	}
	decoder := json.NewDecoder(bytes.NewReader(responseBody))
	decoder.UseNumber()
	decoded := false
	for {
		var payload map[string]any
		err := decoder.Decode(&payload)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if !decoded {
				return "", "", false
			}
			break
		}
		decoded = true
		if payload == nil {
			continue
		}
		if code, message, failed := PayloadBusinessFailure(payload); failed {
			return code, message, true
		}
	}
	return "", "", false
}

// PayloadBusinessFailure 检查单帧 JSON 响应是否包含业务失败。
func PayloadBusinessFailure(payload map[string]any) (string, string, bool) {
	if header, ok := payload["header"].(map[string]any); ok {
		rawMessage := strings.TrimSpace(StringField(header, "message"))
		if SpeechResourceDeniedUserMessage(rawMessage) != "" {
			if code, message, failed := BusinessFailure(header); failed {
				return code, message, true
			}
			return "resource_not_granted", rawMessage, true
		}
	}
	if code, message, failed := BusinessFailure(payload); failed {
		return code, message, true
	}
	if output, ok := payload["output"].(map[string]any); ok {
		return BusinessFailure(output)
	}
	return "", "", false
}

// BusinessFailure 从标准信封字段判定业务失败。
func BusinessFailure(payload map[string]any) (string, string, bool) {
	if errorValue, ok := payload["error"].(map[string]any); ok {
		code, message := FailureDetails(map[string]any{"error": errorValue})
		if code != "" || message != "" {
			return code, message, true
		}
	}
	code := strings.ToLower(strings.TrimSpace(fmt.Sprint(payload["code"])))
	if code != "" && code != "0" && code != "success" && code != "succeeded" && code != "ok" && code != "<nil>" && !volcengineVisualSuccessEnvelope(code, payload) {
		code, message := FailureDetails(payload)
		return code, message, true
	}
	status := strings.ToLower(strings.TrimSpace(fmt.Sprint(payload["task_status"])))
	switch status {
	case "failed", "failure", "error", "expired":
		code, message := FailureDetails(payload)
		if code == "" {
			code = "task_failed"
		}
		return code, message, true
	}
	return "", "", false
}

func volcengineVisualSuccessEnvelope(code string, payload map[string]any) bool {
	return code == "10000" && strings.EqualFold(strings.TrimSpace(StringField(payload, "message")), "success")
}

// NormalizedErrorCode 归一化上游非零业务错误码。
func NormalizedErrorCode(value any) string {
	var code string
	switch current := value.(type) {
	case string:
		code = current
	case fmt.Stringer:
		code = current.String()
	case float64:
		if current != 0 {
			code = fmt.Sprintf("%g", current)
		}
	case int:
		if current != 0 {
			code = fmt.Sprintf("%d", current)
		}
	case int64:
		if current != 0 {
			code = fmt.Sprintf("%d", current)
		}
	}
	code = strings.TrimSpace(code)
	switch strings.ToLower(code) {
	case "0", "success", "succeeded", "ok":
		return ""
	}
	return kernel.TruncateRunes(code, 80)
}

// IsContentModerationFailure 判断错误文本是否指向内容审核拒绝。
func IsContentModerationFailure(value string) bool {
	return strings.Contains(strings.ToLower(value), ContentModerationErrorCode)
}

// UserFacingErrorMessage 将底层请求错误转为面向用户的安全提示。
func UserFacingErrorMessage(err error) string {
	if err == nil {
		return "模型服务请求失败"
	}
	if errors.Is(err, context.Canceled) {
		return "模型请求已取消"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "模型服务响应超时，请稍后重试"
	}
	var appErr *kernel.AppError
	if errors.As(err, &appErr) && strings.TrimSpace(appErr.Message) != "" {
		return appErr.Message
	}
	var httpErr HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.Error()
	}
	return "连接模型服务失败，请检查渠道地址和网络"
}
