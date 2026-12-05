package app

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/generation/polling"
	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

func newGenerationEngine(svc *Service) *generation.Engine {
	host := &generationHost{svc: svc}
	return generation.NewEngine(generation.Deps{
		Media:      host,
		Progress:   host,
		Billing:    host,
		Channel:    host,
		Persist:    host,
		Transport:  host,
		Lifecycle:  host,
		Host:       host,
		RegistryFn: host.registrySnapshot,
	})
}

func (s *Service) generationEngine() *generation.Engine {
	if s == nil {
		return standaloneGenerationEngine()
	}
	if s.generation != nil {
		return s.generation
	}
	s.workerRuntimeMu.Lock()
	defer s.workerRuntimeMu.Unlock()
	if s.generation == nil {
		s.generation = newGenerationEngine(s)
	}
	return s.generation
}

var defaultStandaloneGenerationEngine = generation.NewEngine(generation.Deps{
	Transport: &generationHost{},
	Lifecycle: &generationHost{},
	Host:      &generationHost{},
})

func standaloneGenerationEngine() *generation.Engine {
	return defaultStandaloneGenerationEngine
}

func generationEngineForContext(ctx context.Context) *generation.Engine {
	if metadata, ok := ctx.Value(providerAnalyticsKey{}).(providerAnalyticsContext); ok && metadata.Service != nil {
		return metadata.Service.generationEngine()
	}
	return standaloneGenerationEngine()
}

type generationHost struct {
	svc *Service
}

func (h *generationHost) registrySnapshot() *protocol.Registry {
	if h.svc == nil {
		return nil
	}
	return h.svc.protocolRegistry()
}

func (h *generationHost) HydrateGenerationMedia(userID string, input *generation.Input, preferURL bool) error {
	if h.svc == nil || input == nil {
		return nil
	}
	return h.svc.hydrateGenerationMedia(userID, input, providerMediaHydrationPolicy{preferURL: preferURL})
}

func (h *generationHost) SyncProviderTaskProgress(taskID string, responseBody []byte) {
	if h.svc == nil || h.svc.repo == nil {
		return
	}
	progress, ok := generation.ProgressFromResponse(responseBody)
	if !ok {
		return
	}
	_ = h.svc.repo.UpdateTaskProviderProgress(taskID, progress)
}

func (h *generationHost) Log(userID, taskID, level, message, payload string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.log(userID, taskID, level, message, payload)
}

func (h *generationHost) MarkBillingUncertain(taskID, reason string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.taskBilling().MarkBillingUncertain(taskID, reason)
}

func (h *generationHost) Settle(taskID string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.taskBilling().SettleBilling(taskID, "")
}

func (h *generationHost) Refund(taskID, reason string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.taskBilling().RefundBilling(taskID, reason)
}

func (h *generationHost) RestoreRefunded(taskID, reason string) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.taskBilling().RestoreRefundedBilling(taskID, reason)
}

func (h *generationHost) AcquireChannelSlot(ctx context.Context, channelID string) (func(), error) {
	if h.svc == nil {
		return nil, nil
	}
	timeout := providerHTTPTimeout + time.Minute
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining > 0 {
			timeout = remaining + time.Minute
		}
	}
	slotID := channelID
	if slotID == "" {
		slotID = "custom"
	}
	release, _, err := h.svc.AcquireChannelSlot(ctx, channelID, slotID, timeout)
	return release, err
}

func (h *generationHost) RecordChannelResult(channelID string, success bool) {
	if h.svc == nil {
		return
	}
	_ = h.svc.RecordChannelResult(context.Background(), channelID, !success)
}

func (h *generationHost) PersistGeneratedMediaResult(_ context.Context, userID, _ string, result map[string]interface{}) (map[string]interface{}, error) {
	if h.svc == nil {
		return result, nil
	}
	return h.svc.persistGeneratedMediaResult(userID, result)
}

func (h *generationHost) Do(_ context.Context, req *http.Request) ([]byte, string, error) {
	return doBinary(req)
}

func (h *generationHost) DoWithConsumer(_ context.Context, req *http.Request, onChunk func(string, []byte)) ([]byte, string, error) {
	return doBinaryWithConsumer(req, onChunk)
}

func (h *generationHost) DownloadExternal(ctx context.Context, config generation.Config, rawURL string) ([]byte, string, error) {
	return getProviderExternalBinary(ctx, config, rawURL)
}

func (h *generationHost) DownloadBinary(ctx context.Context, config generation.Config, path string) ([]byte, string, error) {
	return getBinary(ctx, config, path)
}

func (h *generationHost) ResumedProviderRequestID(ctx context.Context) string {
	return resumedProviderRequestID(ctx)
}

func (h *generationHost) SubmissionKey(ctx context.Context) string {
	key, _ := ctx.Value(providerSubmissionKeyContext{}).(string)
	return strings.TrimSpace(key)
}

func (h *generationHost) RecordDetachedProviderTask(ctx context.Context, providerTaskID string, _ time.Time) error {
	return recordProtocolProviderTask(ctx, providerTaskID)
}

func (h *generationHost) RecordTerminalFailure(ctx context.Context, failure generation.TerminalError) {
	recordProviderTaskTerminalFailure(ctx, failure)
}

func (h *generationHost) RecoverProtocolMedia(ctx context.Context, config generation.Config, mode string, references []protocol.MediaReference) (map[string]interface{}, bool, error) {
	return recoverProtocolMedia(ctx, config, mode, references)
}

func (h *generationHost) DefaultVideoPollPolicy() polling.Policy {
	return defaultVideoPollPolicy()
}

func (h *generationHost) PreparePrompt(userID string, input *generation.Input) (string, error) {
	if h.svc == nil || input == nil {
		return "", nil
	}
	promptTemplateOperation := metadataString(input.Metadata, "promptTemplateOperation")
	if input.Mode != "video" && promptTemplateOperation != "" {
		values := metadataStringValues(input.Metadata["promptTemplateVariables"])
		compiled, compileErr := h.svc.compilePrompt(userID, promptTemplateOperation, values)
		if compileErr != nil {
			return "", fmt.Errorf("编译用户提示词失败：%w", compileErr)
		}
		input.Prompt = compiled.Content
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return promptTemplateOperation, nil
	}
	resolved, err := h.svc.ResolveToolMentionTokens(userID, input.Mode, input.Prompt)
	if err != nil {
		return "", err
	}
	input.Prompt = resolved
	return promptTemplateOperation, nil
}

func (h *generationHost) ResolveConfig(config generation.Config) (generation.Config, error) {
	if h.svc == nil {
		return config, nil
	}
	return h.svc.resolveProviderConfig(config)
}

func (h *generationHost) IsWorkflowInterface(interfaceType string) bool {
	return isWorkflowProviderInterface(interfaceType)
}

func (h *generationHost) ConfigureTextStreaming(ctx context.Context, taskType string, userID string, input *generation.Input) (func(), error) {
	if h.svc == nil || input == nil {
		return nil, nil
	}
	if input.Mode != "text" || !strings.HasPrefix(taskType, "canvas_text") {
		return nil, nil
	}
	requestedStream := input.TextOptions.Stream == nil || *input.TextOptions.Stream
	supportsStream := input.Config.CapabilityConfig == nil || input.Config.CapabilityConfig.Text == nil || input.Config.CapabilityConfig.Text.Streaming == nil || *input.Config.CapabilityConfig.Text.Streaming
	input.StreamText = requestedStream && supportsStream
	if !input.StreamText {
		return nil, nil
	}
	textPublisher := newTaskTextStreamPublisher(h.svc, userID, taskExecutionID(ctx))
	var reasoningPublisher *taskTextStreamPublisher
	if input.AgentRequests != nil {
		textPublisher = newCloudAgentStreamPublisher(h.svc, userID, taskExecutionID(ctx), "assistant_delta")
		reasoningPublisher = newCloudAgentStreamPublisher(h.svc, userID, taskExecutionID(ctx), "reasoning_delta")
		input.OnReasoningDelta = reasoningPublisher.Publish
	}
	input.OnTextDelta = textPublisher.Publish
	return func() {
		if reasoningPublisher != nil {
			reasoningPublisher.Close()
		}
		textPublisher.Close()
	}, nil
}

func (h *generationHost) RunWorkflow(ctx context.Context, userID string, input generation.Input) (map[string]interface{}, error) {
	if h.svc == nil {
		return nil, fmt.Errorf("未配置工作流执行服务")
	}
	return h.svc.processWorkflowGenerationTask(ctx, userID, input)
}

func (h *generationHost) ApplyStyleProfile(userID string, projectID string, input *generation.Input) error {
	if h.svc == nil {
		return nil
	}
	return h.svc.applyGenerationStyleProfile(userID, projectID, input)
}

func (h *generationHost) ValidateCapabilityAndAssets(_ context.Context, userID string, input *generation.Input, _ bool) error {
	if h.svc == nil || input == nil {
		return nil
	}
	if input.Mode == "image" {
		if err := h.svc.validateResolvedImageCapability(input); err != nil {
			return err
		}
	}
	if input.Mode == "video" {
		if err := h.svc.validateResolvedVideoCapability(input); err != nil {
			return err
		}
	}
	return h.svc.validateArkPortraitReferences(userID, input)
}

func (h *generationHost) HydrateAndPrepareMedia(ctx context.Context, userID string, input *generation.Input, policy generation.MediaHydrationPolicy) error {
	if h.svc == nil {
		return nil
	}
	appPolicy := providerMediaHydrationPolicy{
		forceBase64:       policy.ForceBase64,
		explicitTransport: policy.ExplicitTransport,
		requireURL:        policy.RequireURL,
		preferURL:         policy.PreferURL,
		imageOnly:         policy.ImageOnly,
		maxBytes:          policy.MaxBytes,
	}
	if err := h.svc.hydrateGenerationMedia(userID, input, appPolicy); err != nil {
		return err
	}
	if err := h.svc.prepareArkPrivateAssetReferences(ctx, userID, input); err != nil {
		return err
	}
	if input.Mode == "video" && input.VideoCapability != nil {
		return validateVideoTask(input.VideoCapability, *input)
	}
	return nil
}

func (h *generationHost) ExecuteProtocolTextCreate(ctx context.Context, input generation.Input, spec protocol.RequestSpec) ([]byte, *protocol.Result, error) {
	return executeProtocolCreateRequest(ctx, input, spec)
}

func (h *generationHost) ShouldUseLegacyMode(_ context.Context, input generation.Input) bool {
	if input.Mode == "image" && input.Config.InterfaceType == string(model.ChannelInterfaceOpenAIImage) {
		return true
	}
	if input.Mode == "text" {
		if input.AgentRequests != nil {
			return true
		}
		if _, batchable := ecommercePlanningBatchable(input); batchable {
			return true
		}
	}
	return false
}

func (h *generationHost) RunLegacyMode(ctx context.Context, userID string, input generation.Input, promptTemplateOperation string) (map[string]interface{}, error) {
	switch input.Mode {
	case "image":
		return runImageTask(ctx, input)
	case "text":
		return h.svc.processTextGenerationTask(ctx, userID, input, promptTemplateOperation)
	case "video":
		return runVideoTask(ctx, input)
	case "audio":
		return runAudioTask(ctx, input)
	default:
		return nil, fmt.Errorf("不支持的生成模式：%s", input.Mode)
	}
}

func (h *generationHost) PostProcessTextResult(userID string, input generation.Input, promptTemplateOperation string, result map[string]interface{}) error {
	if h.svc != nil {
		if err := h.svc.validateEcommerceWorkbenchResult(userID, input, result); err != nil {
			return err
		}
	}
	if promptTemplateOperation != "" {
		return validatePromptTemplateResult(promptTemplateOperation, result)
	}
	return nil
}
