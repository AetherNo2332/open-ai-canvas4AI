package generation

import (
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/outbound"
	"yingce/backend/internal/platform"
	"yingce/backend/internal/protocol"
)

// ReferenceMediaTransport 描述参考素材在渠道或模型侧的发送策略。
type ReferenceMediaTransport struct {
	Image string `json:"image,omitempty"`
	Audio string `json:"audio,omitempty"`
	Video string `json:"video,omitempty"`
}

// Input 是画布生成任务的统一输入合同。
type Input struct {
	Mode            string                 `json:"mode"`
	Prompt          string                 `json:"prompt"`
	Config          Config                 `json:"config"`
	ReferenceImages []Media                `json:"referenceImages"`
	ReferenceVideos []Media                `json:"referenceVideos"`
	ReferenceAudios []Media                `json:"referenceAudios"`
	TextHistory     []TextMessage          `json:"textHistory"`
	Mask            *Media                 `json:"mask"`
	Metadata        map[string]interface{} `json:"metadata"`
	AgentRequests   *AgentToolRequests     `json:"agentRequests"`
	TextOptions     TextOptions            `json:"textOptions"`
	ImageCapability *ImageCapabilityConfig `json:"-"`
	StreamText      bool                   `json:"-"`
	MaxOutputTokens int                    `json:"-"`
	// CapabilityMaxOutputTokens 是渠道模型能力声明的输出上限（0 = 未声明）。
	CapabilityMaxOutputTokens int                    `json:"-"`
	OnTextDelta               func(string)           `json:"-"`
	OnReasoningDelta          func(string)           `json:"-"`
	VideoCapability           *VideoCapabilityConfig `json:"-"`
}

type TextOptions struct {
	Stream          *bool  `json:"stream"`
	ThinkingLevel   string `json:"thinkingLevel,omitempty"`
	MaxOutputTokens int    `json:"maxOutputTokens,omitempty"`
	StrictTools     bool   `json:"strictTools,omitempty"`
}

type AgentToolRequests struct {
	Canonical      *CanonicalAgentRequest `json:"canonical,omitempty"`
	Responses      map[string]interface{} `json:"responses"`
	ChatCompletion map[string]interface{} `json:"chatCompletion"`
	Claude         map[string]interface{} `json:"claude"`
	Gemini         map[string]interface{} `json:"gemini"`
}

// CanonicalAgentRequest 是协议无关的画布 Agent 会话合同。
type CanonicalAgentRequest struct {
	Messages       []map[string]interface{} `json:"messages"`
	Tools          []map[string]interface{} `json:"tools"`
	ToolChoice     interface{}              `json:"toolChoice"`
	SystemPrompt   string                   `json:"systemPrompt"`
	PromptCacheKey string                   `json:"promptCacheKey,omitempty"`
	PassReasoning  bool                     `json:"-"`
}

type TextMessage struct {
	Role               string `json:"role"`
	Content            string `json:"content"`
	AgentContextSource string `json:"agentContextSource,omitempty"`
}

type Config struct {
	mediaTransport        ReferenceMediaTransport   // resolved from administrator settings; never deserialized from task input
	ChannelID             string                    `json:"channelId"`
	ChannelModelKey       string                    `json:"channelModelKey,omitempty"`
	PriceTierID           string                    `json:"priceTierId,omitempty"`
	ProviderModelKey      string                    `json:"providerModelKey,omitempty"`
	APIFormat             string                    `json:"apiFormat"`
	InterfaceType         string                    `json:"interfaceType"`
	BaseURL               string                    `json:"baseUrl"`
	APIKey                string                    `json:"apiKey"`
	SecretKey             string                    `json:"secretKey"`
	Headers               []outbound.OutboundHeader `json:"headers"`
	Model                 string                    `json:"model"`
	Size                  string                    `json:"size"`
	Quality               string                    `json:"quality"`
	ImageResolution       string                    `json:"imageResolution"`
	ImageParameters       map[string]any            `json:"imageParameters,omitempty"`
	TransparentBackground string                    `json:"transparentBackground"`
	Count                 string                    `json:"count"`
	VideoSeconds          string                    `json:"videoSeconds"`
	VQuality              string                    `json:"vquality"`
	VideoGenerateAudio    string                    `json:"videoGenerateAudio"`
	VideoWatermark        string                    `json:"videoWatermark"`
	ArkPrivateAssetUpload string                    `json:"videoArkPrivateAssetUpload"`
	AudioVoice            string                    `json:"audioVoice"`
	AudioFormat           string                    `json:"audioFormat"`
	AudioSpeed            string                    `json:"audioSpeed"`
	AudioInstructions     string                    `json:"audioInstructions"`
	AudioLanguage         string                    `json:"audioLanguage"`
	AudioDialect          string                    `json:"audioDialect"`
	SystemPrompt          string                    `json:"systemPrompt"`
	CapabilityConfig      *ModelCapabilityConfig    `json:"capabilityConfig"`
	WorkflowID            string                    `json:"workflowId"`
	WebappID              string                    `json:"webappId"`
	WorkflowJSON          map[string]interface{}    `json:"workflowJson"`
	WorkflowFields        []WorkflowField           `json:"workflowFields"`
	RunningHubUseWallet   bool                      `json:"runningHubUseWallet"`
	RunningHubWalletKey   string                    `json:"runningHubWalletApiKey"`
	RunningHubUploadKey   string                    `json:"runningHubUploadApiKey"`
}

// MediaTransport 返回管理端解析得到的参考素材发送策略（不参与任务 JSON 反序列化）。
func (c Config) MediaTransport() ReferenceMediaTransport {
	return c.mediaTransport
}

// SetMediaTransport 写入解析后的参考素材发送策略。
func (c *Config) SetMediaTransport(value ReferenceMediaTransport) {
	c.mediaTransport = value
}

type Media struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Type       string `json:"type"`
	DataURL    string `json:"dataUrl"`
	URL        string `json:"url"`
	StorageKey string `json:"storageKey"`
	Role       string `json:"role,omitempty"`
	SlotKey    string `json:"slotKey,omitempty"`
	MimeType   string `json:"mimeType"`
	Bytes      int64  `json:"bytes"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	DurationMs int64  `json:"durationMs"`
}

type MediaHydrationPolicy struct {
	ForceBase64       bool
	ExplicitTransport string
	RequireURL        bool
	PreferURL         bool
	ImageOnly         bool
	MaxBytes          int64
}

// ModelCapabilityConfig 是模型能力声明，不包含供应商字段名。
type ModelCapabilityConfig struct {
	MediaTransport *ReferenceMediaTransport `json:"mediaTransport,omitempty"`
	Version        int                      `json:"version"`
	Text           *TextCapabilityConfig    `json:"text,omitempty"`
	Image          *ImageCapabilityConfig   `json:"image,omitempty"`
	Video          *VideoCapabilityConfig   `json:"video,omitempty"`
}

type TextCapabilityConfig struct {
	ToolCallingSupported *bool               `json:"toolCallingSupported,omitempty"`
	VisionSupported      *bool               `json:"visionSupported,omitempty"`
	VisionMaxBatchImages int                 `json:"visionMaxBatchImages,omitempty"`
	VisionMaxBatchCost   int                 `json:"visionMaxBatchCost,omitempty"`
	StrictTools          *bool               `json:"strictTools,omitempty"`
	Streaming            *bool               `json:"streaming,omitempty"`
	ContextWindowTokens  int                 `json:"contextWindowTokens"`
	MaxOutputTokens      int                 `json:"maxOutputTokens"`
	References           TextReferenceConfig `json:"references"`
	Thinking             *TextThinkingConfig `json:"thinking,omitempty"`
}

type TextThinkingConfig struct {
	Preset    string                  `json:"preset,omitempty"`
	Mode      string                  `json:"mode"`
	Levels    []string                `json:"levels,omitempty"`
	Default   string                  `json:"default,omitempty"`
	Switch    ThinkingSwitchConfig    `json:"switch"`
	Intensity ThinkingIntensityConfig `json:"intensity"`
}

type ThinkingSwitchConfig struct {
	Kind    string `json:"kind"`
	OnValue string `json:"onValue,omitempty"`
}

type ThinkingIntensityConfig struct {
	Kind    string            `json:"kind"`
	Field   string            `json:"field,omitempty"`
	Values  map[string]string `json:"values,omitempty"`
	Budgets map[string]int    `json:"budgets,omitempty"`
}

type TextReferenceConfig struct {
	PromptMaxChars int   `json:"promptMaxChars"`
	MaxImages      int   `json:"maxImages"`
	MaxImageBytes  int64 `json:"maxImageBytes"`
	MaxVideos      int   `json:"maxVideos"`
	MaxVideoBytes  int64 `json:"maxVideoBytes"`
}

type ImageCapabilityConfig struct {
	Parameters            []protocol.ImageParameter `json:"parameters"`
	References            ImageReferenceConfig      `json:"references"`
	Size                  ImageSizeConfig           `json:"size"`
	Resolution            ImageResolutionConfig     `json:"resolution"`
	Quality               ImageQualityConfig        `json:"quality"`
	ResolutionUsesQuality bool                      `json:"resolutionUsesQuality,omitempty"`
	TransparentBackground VideoBooleanConfig        `json:"transparentBackground"`
	ResponseFormat        ParameterSupport          `json:"responseFormat"`
	OutputFormat          ParameterSupport          `json:"outputFormat"`
	MaxOutputs            int                       `json:"maxOutputs"`
}

type ImageReferenceConfig struct {
	PromptMaxChars int   `json:"promptMaxChars"`
	MaxImages      int   `json:"maxImages"`
	MaxImageBytes  int64 `json:"maxImageBytes"`
	MaskSupported  bool  `json:"maskSupported"`
}

type ImageSizeConfig struct {
	Parameter   string            `json:"parameter"`
	Values      []string          `json:"values"`
	Default     string            `json:"default"`
	AllowCustom bool              `json:"allowCustom"`
	Presets     []ImageSizePreset `json:"presets,omitempty"`
	DefaultTier string            `json:"defaultTier,omitempty"`
}

type ImageSizePreset struct {
	Tier   string `json:"tier"`
	Ratio  string `json:"ratio"`
	Size   string `json:"size"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

type ImageQualityConfig struct {
	Supported bool     `json:"supported"`
	Values    []string `json:"values"`
	Default   string   `json:"default"`
}

type ImageResolutionConfig struct {
	Supported bool     `json:"supported"`
	Values    []string `json:"values"`
	Default   string   `json:"default"`
}

type ParameterSupport struct {
	Supported bool   `json:"supported"`
	Default   string `json:"default,omitempty"`
}

type VideoCapabilityConfig struct {
	References        VideoReferenceConfig   `json:"references"`
	Duration          VideoDurationConfig    `json:"duration"`
	DurationSupported *bool                  `json:"durationSupported,omitempty"`
	Ratios            []string               `json:"ratios"`
	DefaultRatio      string                 `json:"defaultRatio"`
	Resolutions       []string               `json:"resolutions"`
	DefaultResolution string                 `json:"defaultResolution"`
	FixedScreenSpec   *VideoScreenSpecConfig `json:"fixedScreenSpec,omitempty"`
	GenerateAudio     VideoBooleanConfig     `json:"generateAudio"`
	Watermark         VideoBooleanConfig     `json:"watermark"`
	Operations        []string               `json:"operations"`
	DefaultOperation  string                 `json:"defaultOperation"`
	Processing        *VideoProcessingConfig `json:"processing,omitempty"`
}

const (
	VideoProcessingFPSKeepSource           = "keep_source"
	VideoProcessingFPSUserSelect           = "user_select"
	DefaultVideoProcessingMaxSourceSeconds = 180
	VideoProcessingOperationEnhance        = "enhance"
	VolcengineMediaKitEnhanceVideoProtocol = "volcengine-mediakit-enhance-video"
	DefaultVideoPromptMaxChars             = 8000
)

type VideoProcessingConfig struct {
	FPSPolicy        string `json:"fpsPolicy"`
	FPSOptions       []int  `json:"fpsOptions,omitempty"`
	MaxSourceSeconds int    `json:"maxSourceSeconds,omitempty"`
}

type VideoScreenSpecConfig struct {
	Ratios            []string `json:"ratios"`
	DefaultRatio      string   `json:"defaultRatio"`
	Resolutions       []string `json:"resolutions"`
	DefaultResolution string   `json:"defaultResolution"`
}

type VideoReferenceConfig struct {
	PromptMaxChars   int   `json:"promptMaxChars"`
	MinImages        int   `json:"minImages"`
	MaxImages        int   `json:"maxImages"`
	MaxImageBytes    int64 `json:"maxImageBytes"`
	MaxVideos        int   `json:"maxVideos"`
	MaxVideoBytes    int64 `json:"maxVideoBytes"`
	MaxVideoDuration int   `json:"maxVideoDurationSeconds"`
	MaxAudios        int   `json:"maxAudios"`
	MaxAudioBytes    int64 `json:"maxAudioBytes"`
	MaxAudioDuration int   `json:"maxAudioDurationSeconds"`
}

type VideoDurationConfig struct {
	Selection string `json:"selection"`
	Min       int    `json:"min,omitempty"`
	Max       int    `json:"max,omitempty"`
	Step      int    `json:"step,omitempty"`
	Values    []int  `json:"values,omitempty"`
	Default   int    `json:"default"`
}

type VideoBooleanConfig struct {
	Supported bool `json:"supported"`
	Default   bool `json:"default"`
}

type ImageResponse struct {
	Data  []map[string]interface{} `json:"data"`
	Error *UpstreamError           `json:"error"`
	Code  *int                     `json:"code"`
	Msg   string                   `json:"msg"`
}

type UpstreamError struct {
	Message string `json:"message"`
}

// IsPublicMediaURL 判断是否为可直接访问的 http/https 公网地址。
func IsPublicMediaURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// IsArkPlanVideoConfig 判断是否为火山方舟 Agent Plan 视频配置。
func IsArkPlanVideoConfig(config Config) bool {
	if !strings.Contains(strings.ToLower(config.BaseURL), "/api/plan/v3") {
		return false
	}
	iface := strings.TrimSpace(config.InterfaceType)
	return iface != string(model.ChannelInterfaceVolcengineArkImage) && iface != string(model.ChannelInterfaceVolcengineArkAgentPlanImage)
}

// IsSeedanceVideoConfig 判断是否为 Seedance 视频配置。
func IsSeedanceVideoConfig(config Config) bool {
	modelName := strings.ToLower(config.Model)
	return strings.Contains(modelName, "seedance") || strings.Contains(modelName, "doubao-seedance") || IsArkPlanVideoConfig(config)
}

// IsGrokVideoConfig 判断是否为 Grok 视频配置。
func IsGrokVideoConfig(config Config) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(config.Model)), "grok")
}

// ImageParameterSupported 检查图片模型是否支持 response_format 或 output_format。
func ImageParameterSupported(profile *ImageCapabilityConfig, parameter string) bool {
	if profile == nil {
		return true
	}
	if parameter == "response_format" {
		return profile.ResponseFormat.Supported
	}
	return profile.OutputFormat.Supported
}

// ConfiguredImageResponseFormat 返回图片模型显式声明的 response_format。
func ConfiguredImageResponseFormat(profile *ImageCapabilityConfig) string {
	if !ImageParameterSupported(profile, "response_format") || profile == nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(profile.ResponseFormat.Default)) {
	case "b64_json", "url":
		return strings.ToLower(strings.TrimSpace(profile.ResponseFormat.Default))
	default:
		return ""
	}
}

// GrokImageResponseFormat 返回 Grok 图片模型的 response_format。
func GrokImageResponseFormat(profile *ImageCapabilityConfig) string {
	if profile == nil {
		return "b64_json"
	}
	if !profile.ResponseFormat.Supported {
		return "url"
	}
	return ConfiguredImageResponseFormat(profile)
}

// NormalizePixelSize 把常用比例预设转换为像素尺寸。
func NormalizePixelSize(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "auto" {
		return ""
	}
	switch value {
	case "1:1":
		return "1024x1024"
	case "3:2":
		return "1536x1024"
	case "2:3":
		return "1024x1536"
	case "4:3":
		return "1360x1024"
	case "3:4":
		return "1024x1360"
	case "16:9":
		return "1824x1024"
	case "9:16":
		return "1024x1824"
	case "21:9":
		return "2352x1008"
	}
	if strings.Contains(value, "x") {
		return value
	}
	return ""
}

// NormalizeVideoResolution 把视频清晰度归一化为带 p 后缀的格式。
func NormalizeVideoResolution(value string) string {
	value = strings.TrimSpace(value)
	switch {
	case value == "", value == "auto", value == "medium", value == "high":
		return "720p"
	case value == "low":
		return "480p"
	case strings.EqualFold(value, "4k"):
		return "2160p"
	case strings.EqualFold(value, "2k"):
		return "1440p"
	case strings.HasSuffix(value, "p"):
		return value
	default:
		return value + "p"
	}
}

// VideoResolutionNameRequest 将请求的视频清晰度与模型能力中的枚举项匹配。
func VideoResolutionNameRequest(profile *VideoCapabilityConfig, value string) string {
	requested := strings.ToLower(strings.TrimSpace(value))
	if requested == "" || requested == "auto" || requested == "default" || requested == "medium" || requested == "high" {
		return ""
	}
	if profile == nil || len(profile.Resolutions) == 0 {
		return ""
	}
	candidates := []string{requested, strings.ToLower(NormalizeVideoResolution(requested))}
	if requested == "4k" {
		candidates = append(candidates, "2160p")
	}
	if requested == "2160" || requested == "2160p" {
		candidates = append(candidates, "4k")
	}
	for _, supported := range profile.Resolutions {
		for _, candidate := range candidates {
			if strings.EqualFold(strings.TrimSpace(supported), candidate) {
				return strings.TrimSpace(supported)
			}
		}
	}
	return ""
}

// ParseBool 解析字符串布尔值。
func ParseBool(value string, fallback bool) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true":
		return true
	case "false":
		return false
	default:
		return fallback
	}
}

// StringField 读取异构 JSON map 中的可选字符串字段。
func StringField(payload map[string]interface{}, key string) string {
	if payload == nil {
		return ""
	}
	raw, exists := payload[key]
	if !exists || raw == nil {
		return ""
	}
	if text, ok := raw.(string); ok {
		return text
	}
	return ""
}

// MetadataString 读取 metadata map 中的可选字符串值并去首尾空格。
func MetadataString(metadata map[string]interface{}, key string) string {
	return strings.TrimSpace(StringField(metadata, key))
}

// DataURL 编码二进制载荷为 data URL。
func DataURL(mimeType string, data []byte) string {
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return "data:" + strings.Split(mimeType, ";")[0] + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// DecodeDataURL 解码 base64 data URL。
func DecodeDataURL(value string) (string, []byte, error) {
	header, encoded, ok := strings.Cut(value, ",")
	if !ok || !strings.HasPrefix(header, "data:") || !strings.HasSuffix(strings.ToLower(header), ";base64") {
		return "", nil, errors.New("data URL 格式无效")
	}
	mimeType := strings.TrimSuffix(strings.TrimPrefix(header, "data:"), ";base64")
	data, err := base64.StdEncoding.DecodeString(encoded)
	return mimeType, data, err
}

// NormalizedMediaMimeType 归一化媒体 MIME 类型。
func NormalizedMediaMimeType(declared string, data []byte) string {
	declared = strings.TrimSpace(strings.Split(declared, ";")[0])
	if declared != "" && declared != "application/octet-stream" {
		return declared
	}
	detected := strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0])
	return kernel.DefaultString(detected, "application/octet-stream")
}

// ChannelModelKey 返回归一化的渠道模型标识。
func ChannelModelKey(config Config) string {
	return strings.TrimPrefix(strings.TrimSpace(kernel.FirstNonEmpty(config.ChannelModelKey, config.Model)), "models/")
}

// FirstJSONString 从候选键读取首个非空字符串；优先跳过前序错类型字段以兼容平台异构响应。
func FirstJSONString(payload map[string]any, keys ...string) (string, error) {
	return platform.FirstJSONString(payload, keys...)
}

// ChannelAPIFormatForProtocol 根据模型协议推断请求鉴权/封装格式。
func ChannelAPIFormatForProtocol(channelDefault string, iface model.ChannelInterfaceType) string {
	switch iface {
	case model.ChannelInterfaceGeminiVeo, model.ChannelInterfaceGeminiImage:
		return "gemini"
	case model.ChannelInterfaceClaudeAPI:
		return "claude"
	case "":
		return strings.TrimSpace(channelDefault)
	default:
		return "openai"
	}
}
