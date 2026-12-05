package app

// 画布生成任务调度、输入水合与跨能力共享类型/辅助函数。

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
)

var sseFrameBoundaryPattern = regexp.MustCompile(`\r?\n\r?\n`)

type (
	canvasGenerationInput = generation.Input
	canvasTextOptions     = generation.TextOptions
	agentToolRequests     = generation.AgentToolRequests
	providerTextMessage   = generation.TextMessage
	providerConfig        = generation.Config
	providerMedia         = generation.Media
	imageResponse         = generation.ImageResponse
)

const providerHTTPTimeout = 5 * time.Minute

const videoPollTimeout = time.Hour

const maxProviderResponseBytes int64 = 64 << 20

func (s *Service) processCanvasGenerationTask(ctx context.Context, userID string, taskProjectID string, taskType string, fallbackPrompt string, rawInput string) (map[string]interface{}, error) {
	return s.generationEngine().Execute(ctx, generation.ExecuteRequest{
		UserID:         userID,
		ProjectID:      taskProjectID,
		TaskType:       taskType,
		FallbackPrompt: fallbackPrompt,
		RawInput:       rawInput,
	})
}

type providerMediaHydrationPolicy struct {
	forceBase64       bool
	explicitTransport string
	requireURL        bool
	preferURL         bool
	imageOnly         bool
	maxBytes          int64
}

func providerMediaHydrationPolicyFor(ctx context.Context, input canvasGenerationInput) providerMediaHydrationPolicy {
	policy := generation.MediaHydrationPolicyFor(ctx, input)
	return providerMediaHydrationPolicy{
		forceBase64:       policy.ForceBase64,
		explicitTransport: policy.ExplicitTransport,
		requireURL:        policy.RequireURL,
		preferURL:         policy.PreferURL,
		imageOnly:         policy.ImageOnly,
		maxBytes:          policy.MaxBytes,
	}
}

func providerPrefersMediaURLs(interfaceType string, input canvasGenerationInput) bool {
	return generation.ProviderPrefersMediaURLs(interfaceType, input)
}

func (s *Service) resolveProviderConfig(config providerConfig) (providerConfig, error) {
	headers, err := NormalizeOutboundHeaders(config.Headers)
	if err != nil {
		return providerConfig{}, err
	}
	config.Headers = headers
	if isRunningHubInterface(config.InterfaceType) && strings.TrimSpace(config.BaseURL) == "" {
		config.BaseURL = "https://www.runninghub.cn"
	}
	channelID := strings.TrimSpace(config.ChannelID)
	if channelID == "" {
		channelID = systemChannelIDFromBaseURL(config.BaseURL)
	}
	if channelID == "" {
		if _, err := ValidateOutboundURL(config.BaseURL); err != nil {
			return providerConfig{}, err
		}
		return config, nil
	}
	channel, err := s.SystemChannel(channelID)
	if err != nil {
		return providerConfig{}, errors.New("系统渠道不存在或已停用")
	}
	modelKey := strings.TrimPrefix(strings.TrimSpace(config.ChannelModelKey), "models/")
	requestedModel := strings.TrimPrefix(strings.TrimSpace(config.Model), "models/")
	if modelKey == "" {
		modelKey = requestedModel
	}
	if modelKey == "" {
		modelKey, err = s.defaultProviderChannelModelKey(channel)
		if err != nil {
			return providerConfig{}, err
		}
	}
	if _, err := ValidateOutboundURL(channel.BaseURL); err != nil {
		return providerConfig{}, err
	}
	config.ChannelID = channel.ID
	config.APIFormat = channel.APIFormat
	channelModel, modelErr := s.repo.ChannelModelByKey(channel.ID, modelKey)
	if modelErr != nil {
		// ModelsJSON 只是旧渠道表上的目录缓存。SKU 合并后它不能代表可执行模型，
		// 唯一授权来源必须是已启用的 channel_models 记录。
		return providerConfig{}, errors.New("当前系统渠道未授权该模型")
	}
	if channelModel.Protocol == "" {
		return providerConfig{}, errors.New("当前模型尚未配置请求协议")
	}
	if normalizeCapability(channelModel.Capability) == "text" {
		// Admission strips client capabilities; restore the authoritative text
		// contract for both queued tasks and Agent steps before resolving thinking.
		config.CapabilityConfig, err = normalizedChannelModelCapability(channelModel, s.protocolRegistry())
		if err != nil {
			return providerConfig{}, InvalidModelSelection("指定的模型能力配置无效，请联系管理员")
		}
	}
	providerModelKey, err := resolveProviderPriceTierModel(config, channelModel, modelKey, requestedModel)
	if err != nil {
		return providerConfig{}, err
	}
	config.InterfaceType = string(channelModel.Protocol)
	config.APIFormat = channelAPIFormatForProtocol(channel.APIFormat, channelModel.Protocol)
	config.BaseURL = channel.BaseURL
	config.APIKey = channel.APIKey
	config.SecretKey = channel.SecretKey
	config.Headers, err = ParseOutboundHeadersJSON(channel.HeadersJSON)
	if err != nil {
		return providerConfig{}, err
	}
	if err := s.applyProviderMediaTransport(&config, channel, channelModel); err != nil {
		return providerConfig{}, err
	}
	config.ChannelModelKey = modelKey
	config.ProviderModelKey = providerModelKey
	config.Model = firstNonEmpty(providerModelKey, channelModel.ProviderModelKey, modelKey)
	return config, nil
}

func channelAPIFormatForProtocol(channelDefault string, protocol model.ChannelInterfaceType) string {
	return generation.ChannelAPIFormatForProtocol(channelDefault, protocol)
}

func providerChannelModelKey(config providerConfig) string {
	return generation.ChannelModelKey(config)
}

func systemChannelIDFromBaseURL(baseURL string) string {
	value := strings.TrimSpace(baseURL)
	lowerValue := strings.ToLower(value)
	for _, marker := range []string{"/api/ai/system/", "/api/"} {
		index := strings.LastIndex(lowerValue, marker)
		if index < 0 {
			continue
		}
		id := strings.Trim(value[index+len(marker):], "/")
		if queryIndex := strings.IndexAny(id, "?#"); queryIndex >= 0 {
			id = id[:queryIndex]
		}
		if slash := strings.Index(id, "/"); slash >= 0 {
			continue
		}
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		switch strings.ToLower(id) {
		case "v1", "v1beta", "v2", "v3", "plan", "ai":
			continue
		default:
			return id
		}
	}
	return ""
}

func openAIImageInputURL(media providerMedia) (string, error) {
	value := strings.TrimSpace(media.DataURL)
	if strings.HasPrefix(value, "data:image/") {
		return value, nil
	}
	if strings.HasPrefix(value, "data:") {
		return "", errors.New("参考图片 MIME 类型无效，请重新读取或上传图片")
	}
	value = strings.TrimSpace(media.URL)
	if strings.HasPrefix(value, "data:image/") || isPublicMediaURL(value) {
		return value, nil
	}
	if strings.HasPrefix(value, "data:") {
		return "", errors.New("参考图片 MIME 类型无效，请重新读取或上传图片")
	}
	return "", errors.New("OpenAI 文本多模态参考图片需要公网 URL 或 base64 data URL")
}

func openAIVideoInputURL(media providerMedia) (string, error) {
	value := strings.TrimSpace(media.DataURL)
	if strings.HasPrefix(value, "data:video/") {
		return value, nil
	}
	if strings.HasPrefix(value, "data:") {
		return "", errors.New("参考视频 MIME 类型无效，请重新读取或上传视频")
	}
	value = strings.TrimSpace(media.URL)
	if strings.HasPrefix(value, "data:video/") || isPublicMediaURL(value) {
		return value, nil
	}
	if strings.HasPrefix(value, "data:") {
		return "", errors.New("参考视频 MIME 类型无效，请重新读取或上传视频")
	}
	return "", errors.New("文本多模态参考视频需要公网 URL 或 base64 data URL")
}

func firstNonEmptyString(values ...string) string {
	return kernel.FirstNonEmpty(values...)
}

func dataURL(mimeType string, data []byte) string {
	return generation.DataURL(mimeType, data)
}

func stringField(payload map[string]interface{}, key string) string {
	return generation.StringField(payload, key)
}

func withSystemPrompt(config providerConfig, prompt string) string {
	systemPrompt := strings.TrimSpace(config.SystemPrompt)
	if systemPrompt == "" {
		return prompt
	}
	return systemPrompt + "\n\n" + prompt
}

func metadataString(metadata map[string]interface{}, key string) string {
	return strings.TrimSpace(stringField(metadata, key))
}

func (s *Service) defaultProviderChannelModelKey(channel *model.ModelChannel) (string, error) {
	modelKey := ""
	channelModels, listErr := s.repo.ChannelModels(channel.ID, false)
	if listErr != nil {
		return "", listErr
	}
	if len(channelModels) > 0 {
		modelKey = channelModels[0].ModelKey
	} else {
		models := channelModelNames(*channel)
		if len(models) == 0 {
			return "", errors.New("系统渠道未配置可用模型")
		}
		modelKey = models[0]
	}
	return modelKey, nil
}

func (s *Service) applyProviderMediaTransport(config *providerConfig, channel *model.ModelChannel, channelModel *model.ChannelModel) error {
	channelTransport, err := s.channelMediaTransport(channel.ID)
	if err != nil {
		return err
	}
	modelCapability, err := DecodeModelCapabilityConfig(channelModel.CapabilityConfigJSON)
	if err != nil {
		return err
	}
	var modelTransport *ReferenceMediaTransport
	if modelCapability != nil {
		modelTransport = modelCapability.MediaTransport
	}
	modelTransport, err = normalizeReferenceMediaTransport(modelTransport)
	if err != nil {
		return err
	}
	config.SetMediaTransport(resolveReferenceMediaTransport(channelTransport, modelTransport))
	return nil
}
