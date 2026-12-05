package generation

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

// NormalizeReferenceMediaTransport 校验并归一化渠道/模型级的参考素材发送策略。
func NormalizeReferenceMediaTransport(input *ReferenceMediaTransport) (*ReferenceMediaTransport, error) {
	if input == nil {
		return nil, nil
	}
	value := *input
	for _, field := range []*string{&value.Image, &value.Audio, &value.Video} {
		*field = strings.ToLower(strings.TrimSpace(*field))
		switch *field {
		case "", "inherit", "protocol", "url", "base64":
		default:
			return nil, kernel.BadAuthRequest("参考素材发送方式只能是跟随上级、协议默认、URL 或 Base64")
		}
	}
	return &value, nil
}

// ResolveReferenceMediaTransport 按渠道基准与模型覆盖解析最终发送策略。
func ResolveReferenceMediaTransport(channel, override *ReferenceMediaTransport) ReferenceMediaTransport {
	resolve := func(parent, child string) string {
		if child == "" || child == "inherit" {
			child = parent
		}
		if child == "url" || child == "base64" {
			return child
		}
		return ""
	}
	if channel == nil {
		channel = &ReferenceMediaTransport{}
	}
	if override == nil {
		override = &ReferenceMediaTransport{}
	}
	return ReferenceMediaTransport{
		Image: resolve(channel.Image, override.Image),
		Audio: resolve(channel.Audio, override.Audio),
		Video: resolve(channel.Video, override.Video),
	}
}

// HasExplicitMediaTransport 判断输入是否显式覆盖了任意参考素材发送方式。
func HasExplicitMediaTransport(input Input) bool {
	transport := input.Config.MediaTransport()
	return (len(input.ReferenceImages) > 0 && transport.Image != "") ||
		(len(input.ReferenceVideos) > 0 && transport.Video != "") ||
		(len(input.ReferenceAudios) > 0 && transport.Audio != "")
}

// ValidateReferenceTransportProtocol 确认显式素材发送策略仅用于支持声明式合同的非文本协议。
func ValidateReferenceTransportProtocol(ctx context.Context, input Input) error {
	if !HasExplicitMediaTransport(input) || input.Mode == "text" {
		return nil
	}
	if _, ok := ProtocolAdapterForContext(ctx, input.Config.InterfaceType); !ok {
		return errors.New("当前协议未声明可配置的 JSON 素材合同，请将参考素材发送方式设为协议默认")
	}
	return nil
}

// ValidateMediaTransportRequest 确保需要 multipart/文件上传的接口不混用显式 JSON 传输覆盖。
func ValidateMediaTransportRequest(spec protocol.RequestSpec, input Input) error {
	if !HasExplicitMediaTransport(input) {
		return nil
	}
	if len(spec.Files) > 0 || !strings.Contains(strings.ToLower(spec.ContentType), "json") {
		return errors.New("当前协议需要文件或表单上传，请将参考素材发送方式设为协议默认")
	}
	return nil
}

// ReferenceMediaPolicy 按渠道配置与是否有遮罩调整水合策略。
func ReferenceMediaPolicy(policy MediaHydrationPolicy, mode string, hasMask bool) (MediaHydrationPolicy, error) {
	switch mode {
	case "url":
		if hasMask {
			return policy, errors.New("带遮罩的图片编辑需要文件素材，请将图片发送方式设为协议默认")
		}
		policy.RequireURL = true
		policy.PreferURL = true
		policy.ExplicitTransport = "url"
	case "base64":
		if policy.RequireURL {
			return policy, errors.New("当前协议要求公网素材 URL，不能使用 Base64；请改为 URL 或协议默认")
		}
		policy.PreferURL = false
		policy.ForceBase64 = true
		policy.ExplicitTransport = "base64"
	case "":
	default:
		return policy, errors.New("无效的参考素材发送方式")
	}
	return policy, nil
}

// MediaHydrationPolicyFor 根据协议接口与插件元信息计算参考素材水合策略。
func MediaHydrationPolicyFor(ctx context.Context, input Input) MediaHydrationPolicy {
	policy := MediaHydrationPolicy{PreferURL: ProviderPrefersMediaURLs(input.Config.InterfaceType, input)}
	switch strings.TrimSpace(input.Config.InterfaceType) {
	case string(model.ChannelInterfaceNewAPIVideo), string(model.ChannelInterfaceNewAPIChannel1), string(model.ChannelInterfaceNewAPIChannel2), string(model.ChannelInterfaceVolcengineArkVideo), string(model.ChannelInterfaceVolcengineArkAgentPlanVideo), string(model.ChannelInterfaceMiniMaxVideo):
		policy.RequireURL = true
		policy.PreferURL = true
	}
	if adapter, ok := ProtocolAdapterForContext(ctx, input.Config.InterfaceType); ok && adapter.Metadata().RequiresPublicMediaURLs {
		policy.RequireURL = true
		policy.PreferURL = true
	}
	if input.Mask != nil {
		policy.RequireURL = false
		policy.PreferURL = false
	}
	return policy
}

// ProviderPrefersMediaURLs 返回接口是否优先读取公网媒体 URL 而非内联字节。
func ProviderPrefersMediaURLs(interfaceType string, input Input) bool {
	if input.Mask != nil {
		return false
	}
	switch strings.TrimSpace(interfaceType) {
	case string(model.ChannelInterfaceChatCompletion), string(model.ChannelInterfaceOpenAIResponse), string(model.ChannelInterfaceClaudeAPI),
		string(model.ChannelInterfaceGrokImage), string(model.ChannelInterfaceVolcengineArkImage), string(model.ChannelInterfaceVolcengineArkAgentPlanImage),
		string(model.ChannelInterfaceXAIVideo), string(model.ChannelInterfaceNovitaVideo),
		string(model.ChannelInterfaceMiniMaxVideo), string(model.ChannelInterfaceNewAPIVideo),
		string(model.ChannelInterfaceNewAPIChannel1), string(model.ChannelInterfaceNewAPIChannel2),
		string(model.ChannelInterfaceVolcengineArkVideo), string(model.ChannelInterfaceVolcengineArkAgentPlanVideo),
		string(model.ChannelInterfaceDoubaoStreamingTTS):
		return true
	}
	return IsGrokVideoConfig(input.Config) || IsSeedanceVideoConfig(input.Config) || IsArkPlanVideoConfig(input.Config)
}

// ProtocolRequestFromInput 将统一生成输入映射为声明式协议适配器请求合同。
func ProtocolRequestFromInput(input Input) protocol.GenerationRequest {
	request := protocol.GenerationRequest{
		ImageParameters: protocol.NormalizeImageParameterValues(input.Config.ImageParameters),
		Capability:      protocol.Capability(input.Mode),
		Model:           input.Config.Model,
		Prompt:          input.Prompt,
		Instructions:    strings.TrimSpace(input.Config.SystemPrompt),
		Images:          ProtocolImageReferences(input),
		Videos:          ProtocolMediaReferences(input.ReferenceVideos, "video"),
		Audios:          ProtocolMediaReferences(input.ReferenceAudios, "audio"),
		AspectRatio:     protocolAspectRatio(input),
		Resolution:      protocolResolution(input),
		Quality:         input.Config.Quality,
		GenerateAudio:   ParseBool(input.Config.VideoGenerateAudio, false),
		Watermark:       ParseBool(input.Config.VideoWatermark, false),
		Operation:       kernel.FirstNonEmpty(MetadataString(input.Metadata, "videoEditOperation"), MetadataString(input.Metadata, "videoOperation")),
		InterfaceType:   strings.TrimSpace(input.Config.InterfaceType),
		BaseURL:         strings.TrimSpace(input.Config.BaseURL),
		Extra: map[string]any{
			"videoSeconds":      input.Config.VideoSeconds,
			"audioVoice":        input.Config.AudioVoice,
			"audioFormat":       input.Config.AudioFormat,
			"audioSpeed":        input.Config.AudioSpeed,
			"audioInstructions": input.Config.AudioInstructions,
			"audioLanguage":     input.Config.AudioLanguage,
			"audioDialect":      input.Config.AudioDialect,
			"count":             input.Config.Count,
		},
	}
	appendProtocolMessages(&request, input.TextHistory)
	request.Inputs = append(request.Inputs, request.Images...)
	request.Inputs = append(request.Inputs, request.Videos...)
	request.Inputs = append(request.Inputs, request.Audios...)
	applyProtocolCountsAndOutput(&request, input)
	applyProtocolProviderOptions(&request, input)
	return request
}

func protocolAspectRatio(input Input) string {
	aspectRatio := input.Config.Size
	if input.Mode == "image" && strings.TrimSpace(input.Config.InterfaceType) == string(model.ChannelInterfaceOpenAIImage) {
		return NormalizePixelSize(aspectRatio)
	}
	return aspectRatio
}

func protocolResolution(input Input) string {
	resolution := strings.TrimSpace(input.Config.VQuality)
	if input.Mode == "image" {
		return strings.TrimSpace(input.Config.ImageResolution)
	}
	if input.Mode == "video" {
		if declared := VideoResolutionNameRequest(input.VideoCapability, resolution); declared != "" {
			return declared
		}
	}
	return resolution
}

func appendProtocolMessages(request *protocol.GenerationRequest, history []TextMessage) {
	for _, message := range history {
		role := strings.ToLower(strings.TrimSpace(message.Role))
		if role != "user" && role != "assistant" && role != "system" {
			continue
		}
		if content := strings.TrimSpace(message.Content); content != "" {
			request.Messages = append(request.Messages, protocol.Message{Role: role, Content: content})
		}
	}
}

func applyProtocolCountsAndOutput(request *protocol.GenerationRequest, input Input) {
	if input.MaxOutputTokens > 0 {
		request.Extra["max_output_tokens"] = input.MaxOutputTokens
		request.Extra["max_tokens"] = input.MaxOutputTokens
	}
	if duration, err := strconv.Atoi(strings.TrimSpace(input.Config.VideoSeconds)); err == nil && duration > 0 {
		request.Duration = duration
	}
	if count, err := strconv.Atoi(strings.TrimSpace(input.Config.Count)); err == nil && count > 0 {
		request.ImageCount = count
	}
	request.Output = protocol.OutputOptions{
		Count: request.ImageCount, Duration: request.Duration, AspectRatio: request.AspectRatio,
		Resolution: request.Resolution, Quality: request.Quality, GenerateAudio: request.GenerateAudio,
		Watermark: request.Watermark, Format: input.Config.AudioFormat,
	}
}

func applyProtocolProviderOptions(request *protocol.GenerationRequest, input Input) {
	request.ProviderOptions = make(map[string]map[string]any)
	if configured, ok := input.Metadata["providerOptions"].(map[string]any); ok && input.Config.ImageParameters == nil {
		for namespace, raw := range configured {
			if options, ok := raw.(map[string]any); ok {
				request.ProviderOptions[strings.TrimSpace(namespace)] = options
			}
		}
	}
	if input.Mode != "image" {
		return
	}
	var responseFormat string
	switch input.Config.InterfaceType {
	case string(model.ChannelInterfaceGrokImage):
		responseFormat = GrokImageResponseFormat(input.ImageCapability)
	case string(model.ChannelInterfaceOpenAIImage):
		responseFormat = ConfiguredImageResponseFormat(input.ImageCapability)
	default:
		return
	}
	options := make(map[string]any)
	for name, value := range request.ProviderOptions[input.Config.InterfaceType] {
		options[name] = value
	}
	if responseFormat != "" {
		options["response_format"] = responseFormat
	} else {
		delete(options, "response_format")
	}
	if len(options) > 0 {
		request.ProviderOptions[input.Config.InterfaceType] = options
	} else {
		delete(request.ProviderOptions, input.Config.InterfaceType)
	}
}

// ProtocolImageReferences 构建图片参考素材列表（包含可选遮罩与视频首尾帧提示）。
func ProtocolImageReferences(input Input) []protocol.MediaReference {
	images := make([]protocol.MediaReference, 0, len(input.ReferenceImages))
	for index, value := range input.ReferenceImages {
		images = append(images, ProtocolMediaReference(value, "image", index))
	}
	var mask *protocol.MediaReference
	if input.Mask != nil {
		value := ProtocolMediaReference(*input.Mask, "image", len(images))
		mask = &value
	}
	return protocol.BuildImageReferences(input.Mode, images, mask, protocol.VideoFrameHints{
		Operation:    MetadataString(input.Metadata, "videoEditOperation"),
		StartFrameID: MetadataString(input.Metadata, "videoStartFrameNodeId"),
		EndFrameID:   MetadataString(input.Metadata, "videoEndFrameNodeId"),
	})
}

// ProtocolMediaReferences 归一化参考媒体切片。
func ProtocolMediaReferences(values []Media, kind string) []protocol.MediaReference {
	normalized := make([]protocol.MediaReference, 0, len(values))
	for index, value := range values {
		normalized = append(normalized, ProtocolMediaReference(value, kind, index))
	}
	return protocol.NormalizeMediaReferences(normalized, kind)
}

// ProtocolMediaReference 归一化单个参考媒体。
func ProtocolMediaReference(value Media, kind string, order int) protocol.MediaReference {
	return protocol.NormalizeMediaInput(protocol.MediaInput{
		ID:         value.ID,
		URL:        value.URL,
		DataURL:    value.DataURL,
		Role:       value.Role,
		MIMEType:   kernel.FirstNonEmpty(strings.TrimSpace(value.MimeType), strings.TrimSpace(value.Type)),
		Name:       value.Name,
		StorageKey: value.StorageKey,
		Bytes:      value.Bytes,
		Width:      value.Width,
		Height:     value.Height,
		DurationMs: value.DurationMs,
	}, kind, order)
}
