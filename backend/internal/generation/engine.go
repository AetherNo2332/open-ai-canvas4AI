package generation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

// ExecuteRequest 描述单次画布/工作台生成任务的执行请求。
type ExecuteRequest struct {
	UserID         string
	ProjectID      string
	TaskType       string
	FallbackPrompt string
	RawInput       string
	ParsedInput    *Input
}

// Engine 是 generation 域的执行入口；由组合根构造并注入 Deps。
type Engine struct {
	deps Deps
}

// NewEngine 构造生成域引擎。
func NewEngine(deps Deps) *Engine {
	return &Engine{deps: deps}
}

// ProtocolRegistry 返回当前有效的协议注册表快照。
func (e *Engine) ProtocolRegistry() *protocol.Registry {
	if e == nil {
		return LoadOfficialFallbackRegistry()
	}
	if e.deps.RegistryFn != nil {
		if registry := e.deps.RegistryFn(); registry != nil {
			return registry
		}
	}
	if e.deps.Registry != nil {
		return e.deps.Registry
	}
	return LoadOfficialFallbackRegistry()
}

// ProtocolRegistryFor 返回优先读取 context 注入、否则回退到 Engine 默认注册表的视图。
func (e *Engine) ProtocolRegistryFor(ctx context.Context) *protocol.Registry {
	if registry, ok := ProtocolRegistryFromContext(ctx); ok {
		return registry
	}
	return e.ProtocolRegistry()
}

func (e *Engine) withRegistry(ctx context.Context) context.Context {
	if _, ok := ProtocolRegistryFromContext(ctx); ok {
		return ctx
	}
	return WithProtocolRegistry(ctx, e.ProtocolRegistry())
}

// Execute 执行一次完整的画布生成任务编排：
// 输入解码 -> 提示词/工具替换 -> 渠道解析 -> 能力与流式配置 -> 工作流或标准生成预检 -> 媒体水合 -> 模式执行。
func (e *Engine) Execute(ctx context.Context, req ExecuteRequest) (map[string]interface{}, error) {
	ctx = e.withRegistry(ctx)
	input, err := decodeExecuteInput(req)
	if err != nil {
		return nil, err
	}
	promptTemplateOp, err := e.prepareInputAndConfig(req, &input)
	if err != nil {
		return nil, err
	}
	applyTextExecutionCapabilities(&input)
	if e != nil && e.deps.Host != nil {
		cleanup, streamErr := e.deps.Host.ConfigureTextStreaming(ctx, req.TaskType, req.UserID, &input)
		if streamErr != nil {
			return nil, streamErr
		}
		if cleanup != nil {
			defer cleanup()
		}
		if isWorkflow(e.deps.Host, input.Config.InterfaceType) {
			return e.deps.Host.RunWorkflow(ctx, req.UserID, input)
		}
		if input.Mode == "image" && input.Metadata != nil {
			if err := e.deps.Host.ApplyStyleProfile(req.UserID, req.ProjectID, &input); err != nil {
				return nil, err
			}
		}
	}
	if err := e.ValidatePreFlight(ctx, input); err != nil {
		return nil, err
	}
	skipHydration := e.resumedProviderRequestID(ctx) != ""
	if e != nil && e.deps.Host != nil {
		if err := e.deps.Host.ValidateCapabilityAndAssets(ctx, req.UserID, &input, skipHydration); err != nil {
			return nil, err
		}
	}
	if !skipHydration {
		if err := e.prepareMedia(ctx, req.UserID, &input); err != nil {
			return nil, err
		}
	}
	return e.RunMode(ctx, req.UserID, input, promptTemplateOp)
}

// RunMode 按模式分派执行：优先在域内直跑声明式适配器，否则交由宿主执行遗留手写协议。
func (e *Engine) RunMode(ctx context.Context, userID string, input Input, promptTemplateOperation string) (map[string]interface{}, error) {
	ctx = e.withRegistry(ctx)
	if e != nil && e.deps.Host != nil && e.deps.Host.ShouldUseLegacyMode(ctx, input) {
		return e.deps.Host.RunLegacyMode(ctx, userID, input, promptTemplateOperation)
	}
	if adapter, ok := DeclarativeProtocolAdapterForContext(ctx, input.Config.InterfaceType); ok && (input.Mode == "image" || input.Mode == "video" || input.Mode == "audio" || input.Mode == "text") {
		result, err := e.RunProtocolAdapterTaskWithPolicy(ctx, input, adapter, e.DeclarativePollPolicy(ctx, input.Mode, AsyncPollTransientRetries()))
		if err == nil && input.Mode == "text" && e != nil && e.deps.Host != nil {
			err = e.deps.Host.PostProcessTextResult(userID, input, promptTemplateOperation, result)
		}
		return result, err
	}
	if input.Mode == "video" {
		if label, official := OfficialDeclarativeVideoInterface(input.Config.InterfaceType); official {
			return nil, fmt.Errorf("%s 视频插件未安装", label)
		}
	}
	if e != nil && e.deps.Host != nil {
		return e.deps.Host.RunLegacyMode(ctx, userID, input, promptTemplateOperation)
	}
	return nil, fmt.Errorf("未配置模式 %s 的兼容执行器（接口 %s）", input.Mode, input.Config.InterfaceType)
}

// ValidatePreFlight 校验声明式协议可用性、凭证、Gemini Agent 约束及参考传输方式。
func (e *Engine) ValidatePreFlight(ctx context.Context, input Input) error {
	ctx = e.withRegistry(ctx)
	if input.Config.APIFormat == "gemini" && input.Config.InterfaceType != string(model.ChannelInterfaceGeminiVeo) && input.Config.InterfaceType != string(model.ChannelInterfaceGeminiImage) {
		_, hasDeclarativeAgent := AgentProtocolAdapterForContext(ctx, input.Config.InterfaceType)
		if input.AgentRequests == nil || !hasDeclarativeAgent {
			return errors.New("后端任务队列暂不支持该 Gemini 调用格式，请选择已安装的 Gemini 协议插件")
		}
	}
	if strings.TrimSpace(input.Config.BaseURL) == "" || strings.TrimSpace(input.Config.APIKey) == "" || strings.TrimSpace(input.Config.Model) == "" {
		return errors.New("后端生成任务缺少 Base URL、API Key 或模型名")
	}
	if err := ValidateInterfaceWithRegistry(e.ProtocolRegistryFor(ctx), input.Mode, input.Config.InterfaceType); err != nil {
		return err
	}
	if adapter, ok := ProtocolAdapterForContext(ctx, input.Config.InterfaceType); ok && ProtocolAuthUsesSecretKey(adapter.Metadata().Auth) && strings.TrimSpace(input.Config.SecretKey) == "" {
		return fmt.Errorf("%s 协议缺少 Secret Key，请在渠道中配置后重试", adapter.Metadata().Name)
	}
	if e.resumedProviderRequestID(ctx) == "" {
		return ValidateReferenceTransportProtocol(ctx, input)
	}
	return nil
}

// IsWorkflowInterface 判断接口是否属于云端工作流平台。
func IsWorkflowInterface(interfaceType string) bool {
	switch strings.ToLower(strings.TrimSpace(interfaceType)) {
	case "runninghub-workflow-image", "runninghub-workflow-video", "runninghub-workflow-audio", "runninghub":
		return true
	default:
		return false
	}
}

func decodeExecuteInput(req ExecuteRequest) (Input, error) {
	var input Input
	if req.ParsedInput != nil {
		input = *req.ParsedInput
	} else {
		if err := json.Unmarshal([]byte(req.RawInput), &input); err != nil {
			return Input{}, fmt.Errorf("任务输入解析失败：%w", err)
		}
	}
	if strings.TrimSpace(input.Prompt) == "" {
		input.Prompt = req.FallbackPrompt
	}
	if input.Mode == "" && strings.HasPrefix(req.TaskType, "video_") {
		input.Mode = "video"
	}
	return input, nil
}

func (e *Engine) prepareInputAndConfig(req ExecuteRequest, input *Input) (string, error) {
	promptTemplateOp := ""
	if e != nil && e.deps.Host != nil {
		var err error
		promptTemplateOp, err = e.deps.Host.PreparePrompt(req.UserID, input)
		if err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return "", errors.New("prompt is required")
	}
	if e != nil && e.deps.Host != nil {
		resolved, err := e.deps.Host.ResolveConfig(input.Config)
		if err != nil {
			return "", err
		}
		input.Config = resolved
	}
	return promptTemplateOp, nil
}

func applyTextExecutionCapabilities(input *Input) {
	if input.Config.CapabilityConfig == nil || input.Config.CapabilityConfig.Text == nil {
		return
	}
	textCap := input.Config.CapabilityConfig.Text
	if input.Mode == "text" {
		input.MaxOutputTokens = textCap.MaxOutputTokens
	}
	input.CapabilityMaxOutputTokens = textCap.MaxOutputTokens
}

func (e *Engine) prepareMedia(ctx context.Context, userID string, input *Input) error {
	policy := MediaHydrationPolicyFor(ctx, *input)
	if e != nil && e.deps.Host != nil {
		return e.deps.Host.HydrateAndPrepareMedia(ctx, userID, input, policy)
	}
	if e != nil && e.deps.Media != nil {
		return e.deps.Media.HydrateGenerationMedia(userID, input, policy.PreferURL)
	}
	return nil
}

func isWorkflow(host ExecutionHost, interfaceType string) bool {
	if host != nil {
		return host.IsWorkflowInterface(interfaceType)
	}
	return IsWorkflowInterface(interfaceType)
}
