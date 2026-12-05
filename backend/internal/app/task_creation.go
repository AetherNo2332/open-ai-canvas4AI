package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"gorm.io/gorm"
	"maps"
	"strings"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	taskmod "yingce/backend/internal/task"
)

// Internal admission constraints are not JSON fields. Callers cannot select a
// task ID or bypass the quoted-charge ceiling through the public tasks API.
type taskAdmission struct {
	ID           string
	MaxCharge    int64
	AgentRunID   string
	GenerationID string
	ApprovalID   string
	// Status 覆盖默认的 queued。Agent 建 run 的占位任务必须是 holding（不可被 worker 领取）；
	// 真实首步任务与所有常规任务都走默认值，不能通过这个字段绕过队列语义。
	Status model.TaskStatus
	// Stage 只在显式给出时覆盖"等待队列调度"，让占位任务在任务中心有一句真话。
	Stage string
}

// CreateTask 收敛任务进入系统前的 admission 流程：输入标准化、逻辑模型路由、
// 能力/额度校验和持久化。执行阶段由 worker 与 provider 相关模块负责。
// 这是常规模型生成任务的写入口：客户端只提交创作意图，模型、渠道、协议和计价信息必须由服务端目录重新解析，
// 以保证"可展示的模型"与"实际执行及扣费的模型"来自同一份有效配置。
func (s *Service) CreateTask(userID string, req CreateTaskRequest) (*model.Task, error) {
	if handled, task, err := s.tryIdempotentTaskCreation(userID, req); handled {
		return task, err
	}
	if req.admission == nil && (strings.HasPrefix(req.Operation, "cloud_agent") || req.Input["cloudAgent"] != nil) {
		return nil, BadAuthRequest("Agent 任务必须通过 Agent 接口创建")
	}
	if s.IsDraining() {
		return nil, &AppError{Status: 503, Code: 503, Message: "服务正在维护，暂不接受新的生成任务", Retryable: true}
	}
	prepared, err := taskmod.NewCreator(creationHost{service: s, req: req}).Preflight(userID, taskmod.PreflightRequest{
		ProjectID: req.ProjectID, Type: req.Type, Operation: req.Operation, Prompt: req.Prompt,
		Input: req.Input, WorkbenchKind: req.workbenchKind,
	})
	if err != nil {
		return nil, taskRuleError(err)
	}
	// 前端自管的文本持久化任务：直连模型生成、增量上报 text-deltas，不排入 worker 队列生成。
	if prepared.TextReplay {
		return s.createTextReplayTask(userID, req, prepared.Input)
	}
	prompt, normalizedInput, workbenchKind := prepared.Prompt, prepared.Input, prepared.WorkbenchKind
	task := model.Task{ID: newID(), UserID: userID, TraceID: req.TraceID, RequestID: req.RequestID, ProjectID: req.ProjectID, Type: strings.TrimSpace(req.Type), WorkbenchKind: workbenchKind, Status: model.TaskStatusQueued, Stage: "等待队列调度", Progress: 5, Prompt: prompt, Operation: req.Operation, Provider: req.Provider, Model: req.Model}
	if req.admission != nil {
		task.ID = req.admission.ID
		task.AgentRunID = req.admission.AgentRunID
		task.GenerationID = req.admission.GenerationID
		task.ApprovalID = req.admission.ApprovalID
		if req.admission.Status != "" {
			task.Status = req.admission.Status
		}
		if strings.TrimSpace(req.admission.Stage) != "" {
			task.Stage = req.admission.Stage
		}
	}
	if prepared.Routing != nil {
		task.LogicalModelID = prepared.Routing.LogicalModelID
		task.LogicalModelRevisionID = prepared.Routing.LogicalModelRevisionID
		task.RouteID = prepared.Routing.RouteID
		task.ChannelModelID = prepared.Routing.ChannelModelID
		task.RouteRun = prepared.Routing.Run
		task.Model = prepared.Routing.Code
		task.Provider = prepared.Routing.Provider
	}
	billingOrder, err := s.taskBillingOrder(userID, &task, normalizedInput)
	if err != nil {
		return nil, err
	}
	if req.admission != nil && billingOrder != nil {
		if billingOrder.AmountMicrocredits > req.admission.MaxCharge {
			return nil, BadAuthRequest("模型调用报价超过本轮 Agent 积分上限，尚未创建任务或扣费")
		}
		switch billingOrder.BillingMode {
		case "fixed_request", "per_second", "token":
			billingOrder.ChargeLimitSet = true
			billingOrder.ChargeLimitMicrocredits = billingOrder.AmountMicrocredits
			task.AuthorizedChargeMicrocredits = billingOrder.AmountMicrocredits
		default:
			return nil, BadAuthRequest("Agent 暂不支持当前模型计费方式")
		}
	}
	if req.creationPrepare != nil {
		ensureTaskInputClientOperationID(normalizedInput, req.ClientOperationID)
		encoded, encodeErr := json.Marshal(normalizedInput)
		if encodeErr != nil {
			return nil, encodeErr
		}
		task.InputJSON = string(encoded)
		req.creationPrepare.Order = billingOrder
		return &task, nil
	}
	policy, err := s.RuntimePolicy()
	if err != nil {
		return nil, err
	}
	return s.persistAdmittedTask(userID, req, &task, normalizedInput, billingOrder, policy)
}

// creationHost 把 Service 的创建前置能力接到 task 的窄端口；adapter 捕获本次
// 请求，保证模型路由仍能看到 admission/creationPrepare 的上文。
type creationHost struct {
	service *Service
	req     CreateTaskRequest
}

func (h creationHost) RequireFeatures(userID, projectID, taskType, operation, workbenchKind string, input map[string]any) error {
	return h.service.requireTaskGenerationFeatures(userID, projectID, taskType, operation, workbenchKind, input)
}

func (h creationHost) PrepareEcommerceWorkbench(userID string, input map[string]any, prompt string) (string, error) {
	return h.service.prepareEcommerceWorkbenchTask(userID, input, prompt)
}

func (h creationHost) PrepareEcommerceModel(input map[string]any) error {
	return h.service.prepareEcommerceTaskModel(h.req, input)
}

func (h creationHost) PrepareVideoProcessing(userID string, input map[string]any) (*taskmod.VideoProcessing, error) {
	processing, err := h.service.prepareVideoProcessingTask(userID, input)
	if err != nil || processing == nil {
		return nil, err
	}
	return &taskmod.VideoProcessing{Prompt: processing.Prompt}, nil
}

func (h creationHost) ValidatePromptMentions(userID, taskType, prompt string, input map[string]any) error {
	return h.service.validateTaskPromptMentions(userID, taskType, prompt, input)
}

func (h creationHost) PrepareModelRoute(userID, taskType string, input map[string]any) (*taskmod.Routing, map[string]any, error) {
	routed, resolved, err := h.service.prepareTaskModelRoute(userID, h.req, taskType, input)
	if err != nil || routed == nil {
		return nil, resolved, err
	}
	return &taskmod.Routing{
		LogicalModelID: routed.LogicalModel.ID, LogicalModelRevisionID: routed.Revision.ID,
		RouteID: routed.Route.ID, ChannelModelID: routed.ChannelModel.ID,
		Code: routed.LogicalModel.Code, Provider: "managed", Run: 1,
	}, resolved, nil
}

func (h creationHost) IsTextReplay(input map[string]any) bool { return isTextReplayTaskRequest(input) }

func (h creationHost) ValidateVideoConfig(input map[string]any) error {
	if hasExecutableProviderVideoConfig(input) {
		return nil
	}
	if mode, _ := input["mode"].(string); mode != "video" {
		return errors.New("视频任务必须使用 video 模式")
	}
	return errors.New("视频任务缺少可执行的模型配置")
}

func (h creationHost) RequireCustomChannels(input map[string]any) error {
	return h.service.requireCustomChannelsForTaskInput(input)
}

func (h creationHost) ValidateCapability(input map[string]any) error {
	return h.service.ValidateTaskCapability(input)
}

func (h creationHost) ActiveTaskLimit() (int, error) {
	policy, err := h.service.RuntimePolicy()
	if err != nil {
		return 0, err
	}
	return policy.Task.ActiveTaskLimit, nil
}

func (h creationHost) ActiveTaskCount(userID string) (int64, error) {
	return h.service.repo.ActiveTaskCountForUser(userID)
}

func (h creationHost) RequireStorageCapacity(userID, taskType string) error {
	policy, err := h.service.RuntimePolicy()
	if err != nil {
		return err
	}
	if h.req.callerHoldsStorageMu {
		return h.service.requireStoredFileCapacityWhileLocked(userID, taskType, policy)
	}
	return h.service.requireStoredFileCapacityForTask(userID, taskType, policy)
}

func (h creationHost) EnsureProjectActive(userID, projectID string) error {
	return h.service.ensureTaskProjectActive(userID, projectID)
}
func (s *Service) requireTaskGenerationFeatures(userID, projectID, taskType, operation, workbenchKind string, input map[string]any) error {
	return taskRuleError(taskmod.RequireGenerationFeatures(admissionHost{service: s}, userID, projectID, taskType, operation, workbenchKind, input))
}

// admissionHost 把 Service 的电商归属与功能开关接到 task 的准入端口。
type admissionHost struct{ service *Service }

func (h admissionHost) EcommerceProjectOwned(userID, projectID, ecommerceID string) (bool, error) {
	return h.service.taskEcommerceProjectOwned(userID, projectID, ecommerceID)
}

func (h admissionHost) RequireFeature(name string) error { return h.service.RequireFeature(name) }

// taskRuleError 把 task 的业务拒绝映射回既有 AppError，HTTP 状态与 reason 不变。
func taskRuleError(err error) error {
	var life *taskmod.LifecycleError
	if errors.As(err, &life) {
		return &AppError{Status: life.Status, Code: life.Code, Reason: kernel.ErrorReason(life.Reason), Message: life.Message, Retryable: life.Retryable}
	}
	var invalid *taskmod.InvalidInputError
	if errors.As(err, &invalid) {
		return BadAuthRequest(invalid.Message)
	}
	return err
}

func (s *Service) validateTaskPromptMentions(userID, taskType, prompt string, input map[string]any) error {
	return taskmod.ValidatePromptMentions(mentionHost{service: s}, userID, taskType, prompt, input)
}

// mentionHost 把工具引用解析接到 task 的窄端口；准入只消费是否可解析。
type mentionHost struct{ service *Service }

func (h mentionHost) ResolveToolMentionTokens(userID, mode, prompt string) error {
	_, err := h.service.ResolveToolMentionTokens(userID, mode, prompt)
	return err
}

func (s *Service) taskEcommerceProjectOwned(userID, projectID, ecommerceID string) (bool, error) {
	ecommerce := false
	if ecommerceID != "" {
		if _, err := s.repo.EcommerceProject(userID, ecommerceID); err != nil {
			return false, NotFound("电商项目不存在")
		}
		ecommerce = true
	}
	if projectID = strings.TrimSpace(projectID); projectID != "" && projectID != ecommerceID {
		if _, err := s.repo.EcommerceProject(userID, projectID); err == nil {
			ecommerce = true
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return false, err
		}
	}
	return ecommerce, nil
}

// resolveTaskModelSelection 根据请求实际携带的模型选择决定路由方式。
// 显式系统渠道和用户自定义渠道请求不能被全局前台模型开关误判；
// 它们仍分别进入系统目录校验或自定义渠道的功能、能力与安全校验。
func (s *Service) resolveTaskModelSelection(userID string, input map[string]any, logicalModelID string, taskType string, operation string, frontendEnabled bool, prep ...*creationTaskPreparation) (*RoutedModel, map[string]any, error) {
	customChannelTask := taskInputUsesCustomChannel(input)
	if frontendEnabled && !taskInputUsesSystemChannel(input) && !customChannelTask {
		if logicalModelID == "" {
			return nil, input, InvalidModelSelection("前台模型模式下必须指定 logicalModelId")
		}
		// 系统渠道和前台模型都按用户分组过滤可用渠道；自定义渠道不受分组约束。
		access, err := s.userGroupAccess(userID)
		if err != nil {
			return nil, input, err
		}
		intent := ModelRequestIntentFromTaskInput(input, taskType, operation)
		routed, err := s.resolveTaskLogicalModel(access, logicalModelID, intent, prep...)
		if err != nil {
			return nil, input, err
		}
		if normalizeCapability(routed.Intent.Capability) == "image" && routed.Intent.Options != nil {
			input["capabilityOptions"] = maps.Clone(routed.Intent.Options)
		}
		recordPreparedRoutedModel(routed, prep...)
		return routed, applyRoutedProviderSelection(input, routed), nil
	}

	if logicalModelID != "" {
		return nil, input, ModelCatalogMismatch("模型目录已更新，请重新选择")
	}
	// 自定义渠道没有系统 channelId；它会在后续由自定义渠道功能开关、
	// 能力校验和 provider 配置校验共同处理，不能误报为“缺少系统渠道”。
	if !customChannelTask {
		access, err := s.userGroupAccess(userID)
		if err != nil {
			return nil, input, err
		}
		resolvedInput, err := s.resolveSystemChannelModelSelection(access, input, taskType, operation, prep...)
		if err != nil {
			return nil, input, err
		}
		return nil, resolvedInput, nil
	}
	return nil, input, nil
}

func applyRoutedProviderSelection(input map[string]any, routed *RoutedModel) map[string]any {
	config, _ := input["config"].(map[string]any)
	nextConfig := make(map[string]any, len(config)+2)
	for key, value := range config {
		switch key {
		case "channelId", "channelModelKey", "priceTierId", "providerModelKey", "apiFormat", "interfaceType", "baseUrl", "apiKey", "secretKey", "headers", "model", "capabilityConfig":
			continue
		default:
			nextConfig[key] = value
		}
	}
	for key, value := range routed.Defaults {
		canonical := canonicalModelOptionName(routed.Intent.Capability, key)
		if !isProviderCapabilityOption(canonical) {
			continue
		}
		if existing, exists := nextConfig[canonical]; !exists || existing == nil || strings.TrimSpace(fmt.Sprint(existing)) == "" {
			nextConfig[canonical] = providerConfigOptionValue(value)
		}
	}
	// 路由匹配和真实请求必须使用同一组参数；逻辑能力参数覆盖空的页面配置，但不携带供应链字段。
	if options, ok := input["capabilityOptions"].(map[string]any); ok {
		for key, value := range options {
			canonical := canonicalModelOptionName(routed.Intent.Capability, key)
			if isProviderCapabilityOption(canonical) {
				nextConfig[canonical] = providerConfigOptionValue(value)
			}
		}
	}
	nextConfig["channelId"] = routed.ChannelModel.ChannelID
	nextConfig["model"] = routed.ChannelModel.ModelKey
	nextConfig["channelModelKey"] = routed.ChannelModel.ModelKey
	// 协议必须以服务端记录为唯一权威：受管逻辑模型流程的客户端只表达创作参数，不携带
	// interfaceType；缺失会让依赖协议的尺寸换算（比例 → 像素）静默跳过，把 16:9 这类比例
	// 原样发给只认 WIDTHxHEIGHT 的上游（OpenAI Images 直接拒绝）。
	nextConfig["interfaceType"] = string(routed.ChannelModel.Protocol)
	providerModelKey := routed.ChannelModel.ProviderModelKey
	if routed.PriceTier != nil {
		nextConfig["priceTierId"] = routed.PriceTier.ID
		providerModelKey = firstNonEmpty(routed.PriceTier.ProviderModelKey, providerModelKey)
	}
	nextConfig["providerModelKey"] = firstNonEmpty(providerModelKey, routed.ChannelModel.ModelKey)
	if routed.Intent.Capability == "image" && routed.CapabilitySpec.ImageParameters != nil {
		nextConfig["imageParameters"] = maps.Clone(routed.Intent.Options)
		for _, key := range []string{"size", "quality", "imageResolution", "transparentBackground", "count"} {
			delete(nextConfig, key)
			if value, exists := routed.Intent.Options[key]; exists {
				nextConfig[key] = providerConfigOptionValue(value)
			}
		}
	}
	input["config"] = nextConfig
	return input
}

func providerConfigOptionValue(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	default:
		return fmt.Sprint(value)
	}
}

func (s *Service) createTextReplayTask(userID string, req CreateTaskRequest, normalizedInput map[string]any) (*model.Task, error) {
	value, err := taskmod.CreateTextReplay(textReplayHost{service: s, req: req}, taskmod.TextReplayRequest{
		UserID: userID, TraceID: req.TraceID, RequestID: req.RequestID, ProjectID: req.ProjectID,
		Type: req.Type, Prompt: req.Prompt, Operation: req.Operation, Provider: req.Provider, Model: req.Model,
		ClientOperationID: req.ClientOperationID, Input: normalizedInput,
	})
	if err != nil {
		return nil, err
	}
	return taskForOutput(*value), nil
}

// textReplayHost 把 Service 的创建准备期、密钥保护、配额写入与日志接到 task 端口。
type textReplayHost struct {
	service *Service
	req     CreateTaskRequest
}

func (h textReplayHost) NewTaskID() string { return newID() }

func (h textReplayHost) HasCreationPrepare() bool { return h.req.creationPrepare != nil }

func (h textReplayHost) CompleteCreationPrepare(*model.Task) { h.req.creationPrepare.Order = nil }

func (h textReplayHost) ProtectSecrets(input map[string]any) error {
	return h.service.protectTaskSecrets(input)
}

func (h textReplayHost) CreateWithinQuota(value *model.Task) error {
	policy, err := h.service.RuntimePolicy()
	if err != nil {
		return err
	}
	return h.service.createTaskWithinStorageQuota(value, nil, policy, nil)
}

func (h textReplayHost) Log(userID, taskID, level, message, payload string) error {
	return h.service.log(userID, taskID, level, message, payload)
}

func validateTaskType(taskType string) error {
	return taskmod.ValidateType(taskType)
}

func normalizeTaskInput(input map[string]any) (map[string]any, error) {
	normalized, err := taskmod.NormalizeInput(input)
	var invalid *taskmod.InvalidInputError
	if errors.As(err, &invalid) {
		return nil, BadAuthRequest(invalid.Message)
	}
	return normalized, err
}

func workbenchKindFromTaskInput(input map[string]any, taskType string) string {
	return taskmod.WorkbenchKind(input, taskType)
}

func (s *Service) requireCustomChannelsForTaskInput(input map[string]any) error {
	if !taskInputUsesCustomChannel(input) {
		return nil
	}
	return s.RequireFeature(FeatureCustomChannels)
}

// resolveSystemChannelModelSelection 是系统渠道任务的 admission 边界。
// 客户端只负责表达创作参数；模型协议、能力合同、价格档和上游模型标识必须从服务端记录重建，
// 避免出现“按一个规格校验/计费，却按另一个规格执行”的跨阶段漂移。
func (s *Service) resolveSystemChannelModelSelection(access *userGroupAccess, input map[string]any, taskType string, operation string, prep ...*creationTaskPreparation) (map[string]any, error) {
	config, ok := input["config"].(map[string]any)
	if !ok {
		return input, InvalidModelSelection("缺少模型配置")
	}

	channelID := strings.TrimSpace(stringValue(config["channelId"]))
	modelKey := strings.TrimPrefix(strings.TrimSpace(stringValue(config["model"])), "models/")

	if channelID == "" || modelKey == "" {
		return input, InvalidModelSelection("必须指定系统渠道和模型")
	}

	channel, err := s.repo.SystemChannel(channelID)
	if err != nil {
		return input, InvalidModelSelection("指定的渠道不存在")
	}
	if !channel.Enabled || channel.Scope != model.ChannelScopeSystem {
		return input, InvalidModelSelection("指定的渠道不可用")
	}
	if err := access.requireChannel(channelID); err != nil {
		return input, err
	}

	channelModel, err := s.repo.ChannelModelByKey(channelID, modelKey)
	if err != nil {
		return input, InvalidModelSelection("指定的模型不存在")
	}
	if !channelModel.Enabled {
		return input, InvalidModelSelection("指定的模型已停用")
	}
	if channelModel.Protocol == "" {
		return input, InvalidModelSelection("指定的模型未配置请求协议")
	}

	nextConfig := make(map[string]any, len(config)+6)
	for key, value := range config {
		switch key {
		case "channelId", "channelModelKey", "priceTierId", "providerModelKey", "apiFormat", "interfaceType", "baseUrl", "apiKey", "secretKey", "headers", "model", "capabilityConfig":
			continue
		default:
			nextConfig[key] = value
		}
	}
	// capabilityOptions 是路由、校验和计价共同使用的请求规格；存在时必须覆盖 config 中的同名字段，
	// 不能让两份客户端数据分别驱动计费与真实上游请求。
	if options, ok := input["capabilityOptions"].(map[string]any); ok {
		for key, value := range options {
			canonical := canonicalModelOptionName(channelModel.Capability, key)
			if isCapabilityOptionFor(channelModel.Capability, canonical) {
				nextConfig[canonical] = value
			}
		}
	}

	capabilityConfig, err := normalizedChannelModelCapability(channelModel, s.protocolRegistry())
	if err != nil {
		return input, InvalidModelSelection("指定的模型能力配置无效，请联系管理员")
	}
	if legacyImageResolutionProtocol(string(channelModel.Protocol)) && capabilityConfig != nil && capabilityConfig.Image != nil && capabilityConfig.Image.Resolution.Supported {
		legacyQuality := strings.ToLower(strings.TrimSpace(metadataString(nextConfig, "quality")))
		if legacyQuality != "" && legacyQuality != "<nil>" && legacyQuality != "auto" && legacyQuality != "any" && !containsCapabilityString(capabilityConfig.Image.Resolution.Values, legacyQuality) {
			return input, ModelCapabilityNotSupported("所选模型不支持当前图片分辨率：" + legacyQuality)
		}
	}
	legacyImageResolutionTier := normalizeLegacyImageResolutionRequest(string(channelModel.Protocol), capabilityConfig, nextConfig)
	if capabilityConfig != nil && capabilityConfig.Video != nil && capabilityConfig.Video.FixedScreenSpec != nil {
		videoInput := canvasGenerationInput{Config: providerConfig{
			Size: metadataString(nextConfig, "size"), VQuality: metadataString(nextConfig, "vquality"),
		}}
		applyAutoDLVideoScreenSpec(&videoInput, capabilityConfig.Video)
		nextConfig["size"], nextConfig["vquality"] = videoInput.Config.Size, videoInput.Config.VQuality
	}
	// 只有真实能力配置声明过的参数才能进入路由意图。客户端 config 可能保留
	// 旧模型的质量/分辨率值；若直接重新汇总，会把已关闭的参数误报为“不支持”。
	var capabilitySpec *CapabilitySpec
	if normalizeCapability(channelModel.Capability) != "audio" {
		spec, specErr := CapabilitySpecFromModelCapabilityConfig(capabilityConfig, channelModel.Capability)
		if specErr != nil {
			return input, InvalidModelSelection("指定的模型能力配置无效，请联系管理员")
		}
		capabilitySpec = &spec
	}
	applyChannelCapabilityDefaults(nextConfig, channelModel.Capability, capabilityConfig)
	if capabilityConfig != nil && capabilityConfig.Image != nil && capabilityConfig.Image.Parameters != nil {
		parameters := capabilityConfig.Image.Parameters
		values := declaredImageParameterValues(nextConfig, parameters)
		if explicit, ok := input["capabilityOptions"].(map[string]any); ok {
			values = explicit
		}
		if value, ok := values["size"]; ok && capabilitySpec != nil && capabilityImageSizePresetMatches(*capabilitySpec, value, values) {
			values = maps.Clone(values)
			if encoded := imageSizeValueForDeclaredPreset(capabilityConfig.Image, fmt.Sprint(value), stringValue(values["imageResolution"])); encoded != "" {
				values["size"] = encoded
			}
		}
		resolved, parameterErr := resolveImageParameterValues(parameters, values)
		if parameterErr != nil {
			return input, parameterErr
		}
		nextConfig["imageParameters"] = resolved
		for _, p := range parameters {
			if value, ok := resolved[p.Name]; ok && isCapabilityOptionFor("image", p.Name) {
				nextConfig[p.Name] = providerConfigOptionValue(value)
			}
		}
		for _, name := range []string{"size", "quality", "imageResolution", "transparentBackground"} {
			if _, ok := resolved[name]; !ok {
				delete(nextConfig, name)
			}
		}
	}
	input["config"] = nextConfig
	var declaredOptions map[string]OptionConstraint
	if capabilitySpec != nil {
		declaredOptions = capabilitySpec.Options
	}
	input["capabilityOptions"] = capabilityOptionsFromConfig(channelModel.Capability, nextConfig, declaredOptions)

	intent := ModelRequestIntentFromTaskInput(input, taskType, operation)
	if capabilitySpec != nil && normalizeCapability(intent.Capability) == "image" {
		intent = normalizeImageSizeIntent(*capabilitySpec, intent)
		input["capabilityOptions"] = maps.Clone(intent.Options)
		for key, value := range intent.Options {
			if isProviderCapabilityOption(key) {
				nextConfig[key] = providerConfigOptionValue(value)
			}
		}
	}
	if normalizeCapability(intent.Capability) != normalizeCapability(channelModel.Capability) {
		return input, ModelCapabilityNotSupported("所选模型与任务能力不匹配")
	}
	if normalizeCapability(channelModel.Capability) != "audio" {
		if capabilitySpec == nil {
			return input, InvalidModelSelection("指定的模型能力配置无效，请联系管理员")
		}
		if match := MatchCapability(*capabilitySpec, intent); !match.Matched {
			return input, modelCapabilityMismatchError(match)
		}
	}

	pricingIntent := intent
	if normalizeCapability(channelModel.Capability) == "image" && (capabilityConfig == nil || capabilityConfig.Image == nil || capabilityConfig.Image.Parameters == nil) {
		pricingOptions := make(map[string]any, len(intent.Options)+2)
		for k, v := range intent.Options {
			pricingOptions[k] = v
		}
		rawQuality := strings.ToLower(strings.TrimSpace(fmt.Sprint(nextConfig["quality"])))
		if legacyImageResolutionTier != "" {
			// Match pre-split price tiers without forwarding the legacy quality field upstream.
			pricingOptions["quality"] = strings.ToLower(legacyImageResolutionTier)
		} else if capabilityConfig == nil || capabilityConfig.Image == nil || !capabilityConfig.Image.Resolution.Supported {
			if rawQuality != "" && rawQuality != "<nil>" && rawQuality != "auto" && rawQuality != "any" {
				pricingOptions["quality"] = rawQuality
			} else if pricingOptions["quality"] == nil || pricingOptions["quality"] == "" || pricingOptions["quality"] == "auto" {
				pricingOptions["quality"] = "1k"
			}
		}
		if rawResolution := strings.ToLower(strings.TrimSpace(fmt.Sprint(nextConfig["imageResolution"]))); rawResolution != "" && rawResolution != "<nil>" && rawResolution != "auto" {
			pricingOptions["imageResolution"] = rawResolution
		}
		if rawSize := strings.ToLower(strings.TrimSpace(fmt.Sprint(nextConfig["size"]))); rawSize != "" && rawSize != "<nil>" && rawSize != "auto" {
			pricingOptions["size"] = rawSize
		}
		pricingIntent.Options = pricingOptions
	}

	var pricingSpecs []CapabilitySpec
	if capabilitySpec != nil {
		pricingSpecs = append(pricingSpecs, *capabilitySpec)
	}
	priceTier := channelModelPriceTierForIntent(*channelModel, pricingIntent, pricingSpecs...)
	if priceTier == nil {
		priceTier = channelModelPriceTierForIntent(*channelModel, intent, pricingSpecs...)
	}
	if priceTier == nil || !ValidatePriceTierPrice(priceTier, channelModel.Capability, channelModel.Protocol) {
		return input, ModelPriceNotConfigured("指定的模型未配置当前规格的有效价格")
	}

	nextConfig["channelId"] = channel.ID
	nextConfig["model"] = channelModel.ModelKey
	nextConfig["channelModelKey"] = channelModel.ModelKey
	nextConfig["priceTierId"] = priceTier.ID
	nextConfig["providerModelKey"] = firstNonEmpty(priceTier.ProviderModelKey, channelModel.ProviderModelKey, channelModel.ModelKey)
	nextConfig["interfaceType"], nextConfig["apiFormat"] = string(channelModel.Protocol), channelAPIFormatForProtocol(channel.APIFormat, channelModel.Protocol)
	recordPreparedSystemChannel(*channel, *channelModel, prep...)
	return input, nil
}

// applyChannelCapabilityDefaults 只采用管理员保存的能力默认值，且仅填补客户端未表达的参数。
// 这些值随后会写回 capabilityOptions，使能力校验、SKU 选择和 provider 执行看到同一份规格。
