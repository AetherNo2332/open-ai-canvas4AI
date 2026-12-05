package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"yingce/backend/internal/generation/polling"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/outbound"
	"yingce/backend/internal/protocol"
)

const asyncPollTransientRetriesEnv = "CANVAS_ASYNC_POLL_TRANSIENT_RETRIES"

// AsyncPollTransientRetries 读取非视频异步任务轮询的临时错误容错次数。
func AsyncPollTransientRetries() int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(asyncPollTransientRetriesEnv)))
	if err != nil || value <= 0 {
		return 0
	}
	return min(value, 10)
}

// ValidateInterfaceWithRegistry 校验注册表中的协议是否已安装、启用且支持指定生成模式。
func ValidateInterfaceWithRegistry(registry *protocol.Registry, mode string, interfaceType string) error {
	interfaceType = strings.TrimSpace(interfaceType)
	if interfaceType == "" {
		return nil
	}
	if registry == nil {
		return fmt.Errorf("接口类型 %s 未安装", interfaceType)
	}
	adapter, ok := registry.Resolve(interfaceType)
	if !ok {
		return fmt.Errorf("接口类型 %s 未安装", interfaceType)
	}
	metadata := adapter.Metadata()
	if !metadata.Enabled || metadata.UnavailableReason != "" {
		return fmt.Errorf("接口类型 %s 当前不可用：%s", interfaceType, metadata.UnavailableReason)
	}
	if mode != "" && !protocolCapabilityMatches(metadata, protocol.Capability(mode)) {
		return fmt.Errorf("接口类型 %s 不支持%s生成", interfaceType, mode)
	}
	return nil
}

// ValidateInterfaceStandalone 用于无 Engine/runtime 场景的独立接口校验。
func ValidateInterfaceStandalone(mode string, interfaceType string) error {
	registry := LoadOfficialFallbackRegistry()
	if registry == nil {
		registry = protocol.Builtins()
	} else if _, ok := registry.Resolve(strings.TrimSpace(interfaceType)); !ok {
		if _, builtinOK := protocol.Builtins().Resolve(strings.TrimSpace(interfaceType)); builtinOK {
			registry = protocol.Builtins()
		}
	}
	return ValidateInterfaceWithRegistry(registry, mode, interfaceType)
}

// ValidateInterface 使用 Engine 关联的协议注册表校验接口可用性。
func (e *Engine) ValidateInterface(mode string, interfaceType string) error {
	return ValidateInterfaceWithRegistry(e.ProtocolRegistry(), mode, interfaceType)
}

func protocolCapabilityMatches(metadata protocol.Metadata, capability protocol.Capability) bool {
	for _, item := range metadata.Categories {
		if item == capability {
			return true
		}
	}
	return false
}

// RunDeclarative 执行声明式协议生成任务。
func (e *Engine) RunDeclarative(ctx context.Context, input Input) (map[string]interface{}, error) {
	adapter, ok := DeclarativeProtocolAdapterForContext(e.withRegistry(ctx), input.Config.InterfaceType)
	if !ok {
		return nil, fmt.Errorf("接口类型 %s 未安装声明式适配器", input.Config.InterfaceType)
	}
	return e.RunProtocolAdapterTaskWithPolicy(ctx, input, adapter, e.DeclarativePollPolicy(ctx, input.Mode, AsyncPollTransientRetries()))
}

// RunProtocolAdapterTaskWithPolicy 按指定轮询策略执行声明式适配器（create -> poll -> download）。
func (e *Engine) RunProtocolAdapterTaskWithPolicy(ctx context.Context, input Input, adapter protocol.Adapter, policy polling.Policy) (map[string]interface{}, error) {
	request := ProtocolRequestFromInput(input)
	taskID := e.resumedProviderRequestID(ctx)
	detached := ProtocolDetachedPolling(adapter, input.Mode)

	if taskID == "" {
		if result, pendingTaskID, done, err := e.startDeclarativeTask(ctx, input, adapter, request, detached, policy); done || err != nil {
			return result, err
		} else {
			taskID = pendingTaskID
		}
	} else if detached {
		policy.InitialDelay = 0
	}
	return e.pollDeclarativeTask(ctx, input, adapter, request, taskID, detached, policy)
}

func (e *Engine) startDeclarativeTask(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, detached bool, policy polling.Policy) (map[string]interface{}, string, bool, error) {
	spec, err := e.PrepareProtocolCreateRequest(ctx, input, adapter, &request)
	if err != nil {
		return nil, "", true, err
	}
	if input.Mode == "text" {
		result, err := e.FinishDeclarativeTextCreate(ctx, input, adapter, request, spec, policy)
		return result, "", true, err
	}
	body, streamedResult, err := e.ExecuteIdempotentProtocolCreate(ctx, input, spec, adapter.Metadata().IdempotentCreate)
	if err != nil {
		return nil, "", true, err
	}
	created, err := ParseProtocolCreateResult(ctx, adapter, request, body, streamedResult)
	if err != nil {
		return nil, "", true, err
	}
	taskID := created.TaskID
	if created.Status == protocol.StatusFailed || created.Status == protocol.StatusCancelled {
		return nil, "", true, e.recordAndBuildTerminalFailure(ctx, created.Status, created.Message, taskID)
	}
	if created.Status == protocol.StatusSucceeded {
		result, handled, finErr := e.tryFinishImmediateCreate(ctx, input, adapter, request, taskID, created.Result, policy)
		if handled {
			return result, "", true, finErr
		}
	}
	if taskID == "" {
		return nil, "", true, errors.New("声明式协议创建请求没有返回任务 ID")
	}
	if detached {
		stage := kernel.FirstNonEmpty(created.Stage, func() string {
			if created.Status == protocol.StatusSucceeded {
				return protocol.LateResultStage
			}
			return ""
		}())
		if err := e.recordDetachedTask(ctx, taskID); err != nil {
			return nil, "", true, fmt.Errorf("上游已接收任务，但保存任务 ID 失败：%w", err)
		}
		return nil, "", true, DetachedProtocolPending(taskID, stage, created.QueueAhead)
	}
	return nil, taskID, false, nil
}

func (e *Engine) tryFinishImmediateCreate(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, taskID string, result *protocol.Result, policy polling.Policy) (map[string]interface{}, bool, error) {
	canPoll := taskID != "" && strings.TrimSpace(adapter.Metadata().Poll) != ""
	if !protocol.ResultReady(input.Mode, result, adapter) && canPoll {
		return nil, false, nil
	}
	output, err := e.FinishProtocolAdapterResult(ctx, input, adapter, request, taskID, result, policy)
	if canPoll && errors.Is(err, ErrProtocolResultNotReady) {
		return nil, false, nil
	}
	return output, true, err
}

func (e *Engine) pollDeclarativeTask(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, taskID string, detached bool, policy polling.Policy) (map[string]interface{}, error) {
	var lateResult protocol.LateResultWait
	return polling.Run(ctx, taskID, policy, func(ctx context.Context) (polling.Outcome, error) {
		pollCtx := protocol.PollContext{BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: taskID}
		spec, err := adapter.BuildPoll(ctx, pollCtx)
		if err != nil {
			return polling.Outcome{}, err
		}
		body, err := e.ExecuteProtocolRequest(WithRequestKind(ctx, "poll"), input.Config, spec)
		if err != nil {
			return polling.Outcome{}, err
		}
		state, err := adapter.ParsePoll(ctx, pollCtx, body)
		if err != nil {
			return polling.Outcome{}, err
		}
		if state.TaskID != "" {
			taskID = state.TaskID
		}
		switch state.Status {
		case protocol.StatusSucceeded:
			if !protocol.ResultReady(input.Mode, state.Result, adapter) && lateResult.KeepWaiting(time.Now()) {
				return polling.Outcome{}, nil
			}
			result, finErr := e.FinishProtocolAdapterResult(ctx, input, adapter, request, taskID, state.Result, policy)
			if errors.Is(finErr, ErrProtocolResultNotReady) && lateResult.KeepWaiting(time.Now()) {
				return polling.Outcome{}, nil
			}
			return polling.Outcome{Done: finErr == nil, Result: result}, finErr
		case protocol.StatusFailed, protocol.StatusCancelled:
			return polling.Outcome{}, e.recordAndBuildTerminalFailure(ctx, state.Status, state.Message, taskID)
		}
		if detached {
			return polling.Outcome{}, DetachedProtocolPending(taskID, state.Stage, state.QueueAhead)
		}
		return polling.Outcome{}, nil
	})
}

// PrepareProtocolCreateRequest 注入幂等键、上传前置参考媒体并构造校验 create 请求规格。
func (e *Engine) PrepareProtocolCreateRequest(ctx context.Context, input Input, adapter protocol.Adapter, request *protocol.GenerationRequest) (protocol.RequestSpec, error) {
	key := e.submissionKey(ctx)
	if key == "" {
		key = uuid.NewString()
	}
	if request.Extra == nil {
		request.Extra = map[string]any{}
	}
	request.Extra["idempotencyKey"] = key
	if err := e.UploadProtocolMedia(ctx, input, adapter, request); err != nil {
		return protocol.RequestSpec{}, err
	}
	spec, err := adapter.BuildCreate(ctx, protocol.RequestContext{BaseURL: input.Config.BaseURL, Request: *request})
	if err != nil {
		return protocol.RequestSpec{}, err
	}
	if err := ValidateMediaTransportRequest(spec, input); err != nil {
		return protocol.RequestSpec{}, err
	}
	return spec, nil
}

// UploadProtocolMedia 按适配器声明的 upload 步骤前置上传参考媒体。
func (e *Engine) UploadProtocolMedia(ctx context.Context, input Input, adapter protocol.Adapter, request *protocol.GenerationRequest) error {
	uploader, ok := adapter.(protocol.MediaUploadAdapter)
	if !ok || len(uploader.UploadKinds()) == 0 {
		return nil
	}
	allowed := map[string]bool{}
	for _, kind := range uploader.UploadKinds() {
		allowed[kind] = true
	}
	uploaded := map[string]string{}
	assign := func(items []protocol.MediaReference) error {
		for index := range items {
			item := &items[index]
			value := kernel.FirstNonEmpty(item.URL, item.DataURL)
			if !allowed[item.Kind] || value == "" {
				continue
			}
			cacheKey := item.Kind + "\x00" + value
			id, done := uploaded[cacheKey]
			if !done {
				spec, err := uploader.BuildUpload(ctx, protocol.RequestContext{BaseURL: input.Config.BaseURL, Request: *request}, *item)
				if err != nil {
					return err
				}
				body, err := e.ExecuteProtocolRequest(WithRequestKind(ctx, "upload"), input.Config, spec)
				if err != nil {
					return fmt.Errorf("上传参考素材失败：%w", err)
				}
				if id, err = uploader.ParseUpload(ctx, body); err != nil {
					return err
				}
				uploaded[cacheKey] = id
			}
			item.Metadata = cloneWithUploadID(item.Metadata, id)
		}
		return nil
	}
	for _, items := range [][]protocol.MediaReference{request.Images, request.Videos, request.Audios, request.Inputs} {
		if err := assign(items); err != nil {
			return err
		}
	}
	return nil
}

func cloneWithUploadID(existing map[string]any, id string) map[string]any {
	metadata := make(map[string]any, len(existing)+1)
	for name, field := range existing {
		metadata[name] = field
	}
	metadata[protocol.MediaUploadIDKey] = id
	return metadata
}

// ExecuteIdempotentProtocolCreate 仅在协议声明幂等创建时对暂时性网络/5xx/429 有限重试。
func (e *Engine) ExecuteIdempotentProtocolCreate(ctx context.Context, input Input, spec protocol.RequestSpec, idempotent bool) ([]byte, *protocol.Result, error) {
	attempts := 1
	if idempotent {
		attempts = IdempotentCreateMaxAttempts
	}
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		body, streamed, err := e.executeProtocolCreate(WithRequestKind(ctx, "create"), input, spec)
		if err == nil || attempt == attempts || !retryableIdempotentCreate(err) {
			return body, streamed, err
		}
		lastErr = err
		if waitErr := polling.SleepContext(ctx, max(time.Duration(attempt)*10*time.Second, retryAfterDuration(err))); waitErr != nil {
			return nil, nil, errors.Join(lastErr, waitErr)
		}
	}
	return nil, nil, lastErr
}

func (e *Engine) executeProtocolCreate(ctx context.Context, input Input, spec protocol.RequestSpec) ([]byte, *protocol.Result, error) {
	if e != nil && e.deps.Host != nil {
		return e.deps.Host.ExecuteProtocolTextCreate(ctx, input, spec)
	}
	data, err := e.ExecuteProtocolRequest(ctx, input.Config, spec)
	return data, nil, err
}

func retryableIdempotentCreate(err error) bool {
	var httpErr HTTPError
	if errors.As(err, &httpErr) {
		return httpErr.StatusCode == http.StatusTooManyRequests || httpErr.StatusCode >= http.StatusInternalServerError
	}
	return polling.IsTransientTransport(err)
}

func retryAfterDuration(err error) time.Duration {
	var httpErr HTTPError
	if errors.As(err, &httpErr) && httpErr.RetryAfter > 0 {
		return httpErr.RetryAfter
	}
	return 0
}

// FinishDeclarativeTextCreate 执行声明式文本创建并归一输出。
func (e *Engine) FinishDeclarativeTextCreate(ctx context.Context, input Input, adapter protocol.Adapter, request protocol.GenerationRequest, spec protocol.RequestSpec, policy polling.Policy) (map[string]interface{}, error) {
	data, streamedResult, err := e.executeProtocolCreate(ctx, input, spec)
	if err != nil {
		return nil, err
	}
	if streamedResult != nil {
		return e.FinishProtocolResult(ctx, input.Config, input.Mode, "", streamedResult, policy)
	}
	created, err := parseAdapterCreate(ctx, adapter, request, data)
	if err != nil {
		return nil, err
	}
	taskID := created.TaskID
	if taskID == "" {
		if extracted, extractErr := ExtractProviderTaskID(data); extractErr != nil {
			return nil, extractErr
		} else {
			taskID = extracted
		}
	}
	if created.Status == protocol.StatusFailed || created.Status == protocol.StatusCancelled {
		return nil, e.recordAndBuildTerminalFailure(ctx, created.Status, created.Message, taskID)
	}
	if created.Status == protocol.StatusSucceeded || (created.Result != nil && strings.TrimSpace(created.Result.Text) != "") {
		return e.FinishProtocolResult(ctx, input.Config, input.Mode, taskID, created.Result, policy)
	}
	if taskID == "" {
		return nil, errors.New("声明式协议创建请求没有返回任务 ID")
	}
	return nil, DetachedProtocolPending(taskID, created.Stage, created.QueueAhead)
}

func parseAdapterCreate(ctx context.Context, adapter protocol.Adapter, request protocol.GenerationRequest, data []byte) (protocol.CreateResult, error) {
	if parser, ok := adapter.(protocol.RequestAwareCreateParser); ok {
		return parser.ParseCreateWithRequest(ctx, request, data)
	}
	return adapter.ParseCreate(ctx, data)
}

// ParseProtocolCreateResult 解析协议 create 响应（或流式解析后的结果）。
func ParseProtocolCreateResult(ctx context.Context, adapter protocol.Adapter, request protocol.GenerationRequest, body []byte, streamedResult *protocol.Result) (protocol.CreateResult, error) {
	var created protocol.CreateResult
	var err error
	if streamedResult != nil {
		created = protocol.CreateResult{Status: protocol.StatusSucceeded, Result: streamedResult}
	} else {
		created, err = parseAdapterCreate(ctx, adapter, request, body)
	}
	if err != nil {
		return created, err
	}
	if created.TaskID == "" {
		created.TaskID, err = ExtractProviderTaskID(body)
	}
	return created, err
}

// ExtractProviderTaskID 从异构 create 响应体中提取上游任务 ID。
func ExtractProviderTaskID(body []byte) (string, error) {
	var payload map[string]interface{}
	if json.Unmarshal(body, &payload) != nil {
		return "", nil
	}
	id, err := FirstJSONString(payload, "id", "task_id", "taskId", "request_id", "name")
	if id != "" {
		return id, nil
	}
	if data, ok := payload["data"].(map[string]interface{}); ok {
		nested, nestedErr := FirstJSONString(data, "id", "task_id", "taskId", "request_id")
		if nested != "" {
			return nested, nil
		}
		if nestedErr != nil {
			return "", nestedErr
		}
	}
	return "", err
}

// QueryProtocolVideoTask 只读取一次已存在的声明式上游任务（用于故障恢复）。
func (e *Engine) QueryProtocolVideoTask(ctx context.Context, input Input, adapter protocol.Adapter, taskID string) (map[string]interface{}, string, error) {
	request := ProtocolRequestFromInput(input)
	pollContext := protocol.PollContext{BaseURL: input.Config.BaseURL, Model: request.Model, Request: request, TaskID: taskID}
	spec, err := adapter.BuildPoll(ctx, pollContext)
	if err != nil {
		return nil, "", err
	}
	body, err := e.ExecuteProtocolRequest(WithRequestKind(ctx, "poll"), input.Config, spec)
	if err != nil {
		return nil, "", err
	}
	state, err := adapter.ParsePoll(ctx, pollContext, body)
	if err != nil {
		return nil, "", err
	}
	providerStatus := string(state.Status)
	switch state.Status {
	case protocol.StatusSucceeded:
		result, finErr := e.FinishProtocolAdapterResult(ctx, input, adapter, request, taskID, state.Result, e.DeclarativePollPolicy(ctx, "video", 0))
		return result, providerStatus, finErr
	case protocol.StatusFailed, protocol.StatusCancelled:
		return nil, providerStatus, e.recordAndBuildTerminalFailure(ctx, state.Status, state.Message, taskID)
	case protocol.StatusPending, protocol.StatusProcessing:
		return nil, providerStatus, nil
	default:
		return nil, providerStatus, fmt.Errorf("声明式协议任务 %s 返回未知状态：%s", taskID, providerStatus)
	}
}

// ExecuteProtocolRequest 执行不带流式消费的声明式 HTTP 请求。
func (e *Engine) ExecuteProtocolRequest(ctx context.Context, config Config, spec protocol.RequestSpec) ([]byte, error) {
	data, _, err := e.ExecuteProtocolBinaryRequest(ctx, config, spec)
	return data, err
}

// ExecuteProtocolBinaryRequest 执行返回字节与 MIME 的声明式 HTTP 请求。
func (e *Engine) ExecuteProtocolBinaryRequest(ctx context.Context, config Config, spec protocol.RequestSpec) ([]byte, string, error) {
	return e.ExecuteProtocolBinaryRequestWithConsumer(ctx, config, spec, nil)
}

// ExecuteProtocolBinaryRequestWithConsumer 构造、鉴权并通过宿主 Transport 执行出站声明式请求。
func (e *Engine) ExecuteProtocolBinaryRequestWithConsumer(ctx context.Context, config Config, spec protocol.RequestSpec, consume func(string, []byte)) ([]byte, string, error) {
	if err := spec.Validate(); err != nil {
		return nil, "", err
	}
	body, contentType, err := e.ProtocolRequestBody(ctx, config, spec)
	if err != nil {
		return nil, "", err
	}
	requestURL, err := ProtocolRequestURL(config.BaseURL, spec)
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, strings.ToUpper(strings.TrimSpace(spec.Method)), requestURL, body)
	if err != nil {
		return nil, "", err
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for name, value := range spec.Headers {
		req.Header.Set(name, value)
	}
	outbound.ApplyOutboundHeaders(req, config.Headers)
	if err := ApplyProtocolAuth(req, config, spec.Auth); err != nil {
		return nil, "", err
	}
	if consume != nil {
		req.Header.Set("Accept", "text/event-stream")
		if e != nil && e.deps.Transport != nil {
			return e.deps.Transport.DoWithConsumer(ctx, req, consume)
		}
	}
	return e.doBinary(ctx, req)
}

// ProtocolRequestBody 编码声明式请求体并按需下载媒体文件。
func (e *Engine) ProtocolRequestBody(ctx context.Context, config Config, spec protocol.RequestSpec) (io.Reader, string, error) {
	return protocol.EncodeRequestBody(ctx, spec, func(ctx context.Context, reference protocol.MediaReference) ([]byte, string, error) {
		return e.ProtocolMediaBytes(ctx, config, reference)
	})
}

func (e *Engine) resumedProviderRequestID(ctx context.Context) string {
	if id := ResumedProviderRequestIDFromContext(ctx); id != "" {
		return id
	}
	if e != nil && e.deps.Lifecycle != nil {
		return strings.TrimSpace(e.deps.Lifecycle.ResumedProviderRequestID(ctx))
	}
	return ""
}

func (e *Engine) submissionKey(ctx context.Context) string {
	if key := SubmissionKeyFromContext(ctx); key != "" {
		return key
	}
	if e != nil && e.deps.Lifecycle != nil {
		return strings.TrimSpace(e.deps.Lifecycle.SubmissionKey(ctx))
	}
	return ""
}

func (e *Engine) recordDetachedTask(ctx context.Context, providerTaskID string) error {
	if e == nil || e.deps.Lifecycle == nil {
		return nil
	}
	return e.deps.Lifecycle.RecordDetachedProviderTask(ctx, providerTaskID, time.Now().Add(DetachedProviderPollDelay))
}

func (e *Engine) recordAndBuildTerminalFailure(ctx context.Context, status protocol.Status, message, taskID string) error {
	message = strings.TrimSpace(message)
	if message == "" {
		message = "上游返回失败状态"
	}
	failure := TerminalError{TaskID: taskID, Status: status, Message: message}
	if e != nil && e.deps.Lifecycle != nil {
		e.deps.Lifecycle.RecordTerminalFailure(ctx, failure)
	}
	return failure
}
