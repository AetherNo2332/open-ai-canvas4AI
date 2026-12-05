package app

import (
	"fmt"
	"maps"
	"strings"

	taskmod "yingce/backend/internal/task"
)

func applyChannelCapabilityDefaults(config map[string]any, capability string, profile *ModelCapabilityConfig) {
	setDefault := func(key string, value any) {
		if existing, exists := config[key]; !exists || existing == nil || strings.TrimSpace(fmt.Sprint(existing)) == "" {
			// providerConfig uses string-valued controls, including booleans and counts.
			config[key] = fmt.Sprint(value)
		}
	}
	switch normalizeCapability(capability) {
	case "image":
		if profile == nil || profile.Image == nil {
			return
		}
		if profile.Image.Parameters != nil {
			for _, parameter := range profile.Image.Parameters {
				if parameter.IsEnabled() && parameter.Default != nil && isCapabilityOptionFor("image", parameter.Name) {
					setDefault(parameter.Name, parameter.Default)
				}
			}
			return
		}
		if profile.Image.Size.Parameter != "none" {
			setDefault("size", profile.Image.Size.Default)
		}
		if profile.Image.Resolution.Supported {
			setDefault("imageResolution", profile.Image.Resolution.Default)
		}
		if profile.Image.Quality.Supported {
			setDefault("quality", profile.Image.Quality.Default)
		}
		setDefault("transparentBackground", profile.Image.TransparentBackground.Default)
		setDefault("count", 1)
	case "video":
		if profile == nil || profile.Video == nil {
			return
		}
		if videoDurationSupported(profile.Video) {
			setDefault("videoSeconds", profile.Video.Duration.Default)
		}
		setDefault("size", profile.Video.DefaultRatio)
		setDefault("vquality", profile.Video.DefaultResolution)
		setDefault("videoGenerateAudio", profile.Video.GenerateAudio.Default)
		setDefault("videoWatermark", profile.Video.Watermark.Default)
	}
}

func capabilityOptionsFromConfig(capability string, config map[string]any, declared map[string]OptionConstraint) map[string]any {
	options := map[string]any{}
	if capability == "image" {
		if parameters, ok := config["imageParameters"].(map[string]any); ok {
			return maps.Clone(parameters)
		}
	}
	for key, value := range config {
		canonical := canonicalCapabilityOptionName(key)
		if !isCapabilityOptionFor(capability, canonical) || value == nil || strings.TrimSpace(fmt.Sprint(value)) == "" {
			continue
		}
		if declared != nil {
			if _, ok := declared[canonical]; !ok {
				continue
			}
		}
		options[canonical] = value
	}
	return options
}

func taskInputUsesCustomChannel(input map[string]any) bool {
	if hasWorkflowProviderInterface(input) {
		return false
	}
	config, ok := input["config"].(map[string]any)
	if !ok {
		return false
	}
	channelID, _ := config["channelId"].(string)
	baseURL, _ := config["baseUrl"].(string)
	apiKey, _ := config["apiKey"].(string)
	if strings.TrimSpace(channelID) != "" || systemChannelIDFromBaseURL(baseURL) != "" {
		return false
	}
	return strings.TrimSpace(baseURL) != "" && strings.TrimSpace(apiKey) != ""
}

func taskInputUsesSystemChannel(input map[string]any) bool {
	config, ok := input["config"].(map[string]any)
	if !ok {
		return false
	}
	channelID, _ := config["channelId"].(string)
	return strings.TrimSpace(channelID) != ""
}

func taskInputConfigInterfaceType(input map[string]any) string {
	config, ok := input["config"].(map[string]any)
	if !ok {
		return ""
	}
	return strings.TrimSpace(stringValue(config["interfaceType"]))
}

func hasWorkflowProviderInterface(input map[string]any) bool {
	if taskInputUsesSystemChannel(input) {
		return false
	}
	return isWorkflowProviderInterface(taskInputConfigInterfaceType(input))
}

func isUnsupportedCreationRouteRequest(req CreateTaskRequest) bool {
	if strings.EqualFold(strings.TrimSpace(req.RouteKind), TaskRouteWorkflow) {
		return true
	}
	return hasWorkflowProviderInterface(req.Input) || isTextReplayTaskRequest(req.Input)
}

type taskRouteSignals struct {
	logicalModelID    string
	systemChannel     bool
	customChannel     bool
	workflowInterface bool
}

// resolveExplicitTaskRouteKind enforces explicit routeKind declarations for workflow
// tasks instead of inferring workflow mode implicitly from config.interfaceType.
func resolveExplicitTaskRouteKind(req CreateTaskRequest, input map[string]any) (string, error) {
	routeKind := strings.ToLower(strings.TrimSpace(req.RouteKind))
	signals := taskRouteSignals{
		logicalModelID:    strings.TrimSpace(req.LogicalModelID),
		systemChannel:     taskInputUsesSystemChannel(input),
		customChannel:     taskInputUsesCustomChannel(input),
		workflowInterface: isWorkflowProviderInterface(taskInputConfigInterfaceType(input)),
	}
	if routeKind == "" {
		if !signals.systemChannel && signals.workflowInterface {
			return "", InvalidModelSelection("工作流任务必须显式声明 routeKind=workflow")
		}
		return "", nil
	}
	return validateDeclaredTaskRouteKind(routeKind, signals)
}

func validateDeclaredTaskRouteKind(routeKind string, s taskRouteSignals) (string, error) {
	switch routeKind {
	case TaskRouteWorkflow:
		if s.logicalModelID != "" || s.systemChannel || !s.workflowInterface {
			return "", BadAuthRequest("工作流任务必须指定有效的工作流协议，且不能混用逻辑模型或系统渠道")
		}
		return TaskRouteWorkflow, nil
	case TaskRouteLogicalModel:
		if s.logicalModelID == "" || s.systemChannel || s.customChannel || s.workflowInterface {
			return "", InvalidModelSelection("逻辑模型路由声明与请求参数不匹配")
		}
		return TaskRouteLogicalModel, nil
	case TaskRouteSystemChannel:
		if s.logicalModelID != "" || !s.systemChannel {
			return "", InvalidModelSelection("系统渠道路由声明与请求参数不匹配")
		}
		return TaskRouteSystemChannel, nil
	case TaskRouteCustomChannel:
		if s.logicalModelID != "" || s.systemChannel || s.workflowInterface || !s.customChannel {
			return "", InvalidModelSelection("自定义渠道路由声明与请求参数不匹配")
		}
		return TaskRouteCustomChannel, nil
	default:
		return "", BadAuthRequest("不支持的任务路由类型：" + routeKind)
	}
}

func (s *Service) prepareTaskModelRoute(userID string, req CreateTaskRequest, taskType string, normalizedInput map[string]any) (*RoutedModel, map[string]any, error) {
	routeKind, err := resolveExplicitTaskRouteKind(req, normalizedInput)
	if err != nil {
		return nil, normalizedInput, err
	}
	if routeKind == TaskRouteWorkflow {
		if err := s.RequireWorkflowPluginForUser(userID, taskInputConfigInterfaceType(normalizedInput)); err != nil {
			return nil, normalizedInput, err
		}
		return nil, normalizedInput, nil
	}
	// 工作流是独立执行器；普通模型仍严格使用主线的目录、FeatureFrontendModels 与路由校验。
	frontendEnabled, err := s.FeatureEnabled(FeatureFrontendModels)
	if err != nil {
		return nil, normalizedInput, err
	}
	return s.resolveTaskModelSelection(userID, normalizedInput, strings.TrimSpace(req.LogicalModelID), taskType, req.Operation, frontendEnabled, req.creationPrepare)
}

func compactPersistedValue(value interface{}) interface{} {
	return taskmod.CompactPersistedValue(value)
}

func (s *Service) prepareEcommerceTaskModel(req CreateTaskRequest, normalizedInput map[string]any) error {
	if metadata, ok := normalizedInput["metadata"].(map[string]any); ok && stringValue(metadata["source"]) == "ecommerce-agent" {
		stage := stringValue(metadata["stage"])
		if stage == "planning" || stage == "creative-directions" || stage == "product-understanding" {
			setting, settingErr := s.EcommerceAgentSetting()
			if settingErr != nil {
				return settingErr
			}
			if stage == "planning" {
				if !ecommerceTaskUsesModel(setting.planningRef(), req.LogicalModelID, normalizedInput) {
					return InvalidModelSelection("电商 Agent 策划模型已由管理员更新，请刷新页面后重试")
				}
			} else if !ecommerceTaskUsesModel(setting.visionRef(), req.LogicalModelID, normalizedInput) {
				return InvalidModelSelection("电商 Agent 识图模型已由管理员更新，请刷新页面后重试")
			}
			// 工作台走通用任务队列，阶段思考意图同模型一样由后台配置决定，不能信任客户端覆盖。
			thinking := setting.VisionThinkingLevel
			if stage == "planning" {
				thinking = setting.ThinkingLevel
			}
			options, _ := normalizedInput["textOptions"].(map[string]any)
			if options == nil {
				options = map[string]any{}
			}
			options["thinkingLevel"] = defaultString(strings.TrimSpace(thinking), ThinkingIntentAuto)
			normalizedInput["textOptions"] = options
		}
	}
	return nil
}
