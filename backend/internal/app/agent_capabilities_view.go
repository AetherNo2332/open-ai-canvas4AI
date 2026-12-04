package app

import (
	"math"
	"slices"
	"strings"
	"sync"

	"yingce/backend/internal/agentprofiles"
	"yingce/backend/internal/kernel"
)

var (
	agentProfilesOnce     sync.Once
	agentProfilesRegistry *agentprofiles.Registry
)

// defaultAgentProfiles 是 P3 起的唯一业务配置来源；加载失败时保留 nil，能力视图回退到
// 现有 Definition 映射，保证启动期不会因为配置包损坏而整体不可用。
func defaultAgentProfiles() *agentprofiles.Registry {
	agentProfilesOnce.Do(func() {
		registry, err := agentprofiles.LoadDefault()
		if err == nil {
			agentProfilesRegistry = registry
		}
	})
	return agentProfilesRegistry
}

type AgentModelRequirements struct {
	Text         bool `json:"text"`
	ToolCalling  bool `json:"toolCalling"`
	Vision       bool `json:"vision"`
	StreamOutput bool `json:"streamOutput"`
}

type AgentCapabilitiesView struct {
	Version                 int                        `json:"version"`
	Scope                   AgentBusinessScope         `json:"scope"`
	AgentDefinitionID       string                     `json:"agentDefinitionId"`
	AgentDefinitionVersion  int                        `json:"agentDefinitionVersion"`
	PermissionModes         []string                   `json:"permissionModes"`
	ContextScopes           []string                   `json:"contextScopes"`
	Skills                  bool                       `json:"skills"`
	AllowUserSkills         bool                       `json:"allowUserSkills"`
	WriteTools              bool                       `json:"writeTools"`
	BusinessTools           []string                   `json:"businessTools"`
	Tools                   []string                   `json:"tools"`
	DefaultSkills           AgentSkillDefaultsSummary  `json:"defaultSkills"`
	ModelRequirements       AgentModelRequirements     `json:"modelRequirements"`
	InteractionPolicy       string                     `json:"interactionPolicy,omitempty"`
	MemoryPolicy            string                     `json:"memoryPolicy"`
	Availability            AgentAvailability          `json:"availability"`
	CapabilitySetVersion    string                     `json:"capabilitySetVersion,omitempty"`
	CapabilitySetHash       string                     `json:"capabilitySetHash,omitempty"`
	NodeTypes               []string                   `json:"nodeTypes,omitempty"`
	ContextCompactionPolicy *AgentContextCompactionAPI `json:"contextCompaction,omitempty"`
	Panel                   AgentPanelCapabilitiesView `json:"panel"`
	Features                AgentFeaturesView          `json:"features"`
	Budgets                 AgentBudgetsView           `json:"budgets"`
	Consent                 AgentConsentView           `json:"consent"`
}

type AgentContextCompactionAPI struct {
	Enabled                  bool   `json:"enabled"`
	Strategy                 string `json:"strategy"`
	ThresholdBytes           int    `json:"thresholdBytes"`
	ThresholdHistoryMessages int    `json:"thresholdHistoryMessages"`
	RetainedRecentPairs      int    `json:"retainedRecentPairs"`
}

// v4 面板能力：服务端声明面板外观与槽位，前端只负责渲染，configs/* 退化为 v3 回退。
type AgentPanelControlsView struct {
	Model          bool `json:"model"`
	Reasoning      bool `json:"reasoning"`
	Skills         bool `json:"skills"`
	ContextUsage   bool `json:"contextUsage"`
	SendMode       bool `json:"sendMode"`
	PermissionMode bool `json:"permissionMode"`
}

type AgentPanelCapabilitiesView struct {
	Title         string                 `json:"title"`
	Placeholder   string                 `json:"placeholder"`
	Welcome       string                 `json:"welcome"`
	Docking       string                 `json:"docking"`
	Controls      AgentPanelControlsView `json:"controls"`
	Slots         []string               `json:"slots"`
	ContextScopes []string               `json:"contextScopes"`
}

type AgentSubagentFeatureView struct {
	Supported  bool   `json:"supported"`
	Available  bool   `json:"available"`
	AllowWrite bool   `json:"allowWrite"`
	Reason     string `json:"reason,omitempty"`
}

type AgentStoryboardFeatureView struct {
	Supported      bool   `json:"supported"`
	DefaultEnabled bool   `json:"defaultEnabled"`
	ToggleScope    string `json:"toggleScope"`
}

type AgentWebSearchFeatureView struct {
	Supported bool `json:"supported"`
	Available bool `json:"available"`
}

type AgentFeaturesView struct {
	Subagents  AgentSubagentFeatureView   `json:"subagents"`
	Storyboard AgentStoryboardFeatureView `json:"storyboard"`
	WebSearch  AgentWebSearchFeatureView  `json:"webSearch"`
}

type AgentCreditsBudgetView struct {
	DefaultMax int `json:"defaultMax"`
	Min        int `json:"min"`
	Max        int `json:"max"`
}

type AgentStepsBudgetView struct {
	DefaultMax int `json:"defaultMax"`
	Max        int `json:"max"`
}

type AgentGenerationBudgetView struct {
	MaxTasksDefault        int `json:"maxTasksDefault"`
	MaxTasksCeiling        int `json:"maxTasksCeiling"`
	MaxVideoSecondsDefault int `json:"maxVideoSecondsDefault"`
	MaxVideoSecondsCeiling int `json:"maxVideoSecondsCeiling"`
}

type AgentBudgetsView struct {
	DefaultPermissionMode string                    `json:"defaultPermissionMode"`
	Credits               AgentCreditsBudgetView    `json:"credits"`
	Steps                 AgentStepsBudgetView      `json:"steps"`
	Generation            AgentGenerationBudgetView `json:"generation"`
}

// 授权是运行时状态，不放进 Profile；capabilities 只带首屏快照，写入走 /agent/scopes/.../features/...
type AgentSubagentConsentView struct {
	Enabled      bool   `json:"enabled"`
	WriteEnabled bool   `json:"writeEnabled"`
	Revision     int64  `json:"revision"`
	Endpoint     string `json:"endpoint"`
}

type AgentConsentView struct {
	Subagents *AgentSubagentConsentView `json:"subagents,omitempty"`
}

// AgentCapabilities resolves UI capabilities from the same registered
// definition and object authorizer used for admission. It never broadens the
// run's frozen tool directory.
func (s *Service) AgentCapabilities(userID string, scope AgentBusinessScope, definitionID string) (*AgentCapabilitiesView, error) {
	if userID == "" {
		return nil, kernel.Unauthorized("请先登录")
	}
	canonical, err := NormalizeAgentBusinessScope(userID, scope)
	if err != nil {
		return nil, err
	}
	definition, err := s.ResolveAgentDefinition(canonical.Type, definitionID)
	if err != nil {
		return nil, err
	}
	authRequest := CloudAgentRequest{Scope: &canonical, AgentDefinitionID: definition.ID, PermissionMode: "request_approval", readOnlyProfile: definition.ReadOnly}
	if canonical.Type == "canvas" {
		authRequest.CanvasID = canonical.ID
		authRequest.ContextScope = []string{"canvas"}
	}
	if _, err := s.authorizeAgentDefinition(definition, userID, authRequest); err != nil {
		return nil, err
	}
	compileRequest := authRequest
	if !definition.ReadOnly {
		compileRequest.PermissionMode = "auto"
	}
	capabilities, tools, err := compileAgentRunCapabilityDirectory(definition, compileRequest, false)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		function, _ := tool["function"].(map[string]any)
		if name, _ := function["name"].(string); name != "" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	defaultSkills := AgentSkillDefaultsSummary{Skills: []AgentSkillDefaultsSummaryItem{}}
	if len(definition.DefaultSkillScopes)+len(definition.SkillIDs) > 0 {
		summary, err := s.AgentSkillDefaultsForBusiness(userID, canonical.Type, definition.ID)
		if err != nil {
			return nil, err
		}
		defaultSkills = *summary
	}
	availability, err := s.AgentAvailability()
	if err != nil {
		return nil, err
	}
	permissionModes := []string{"request_approval", "auto"}
	if definition.ReadOnly {
		permissionModes = []string{"request_approval"}
	}
	view := &AgentCapabilitiesView{
		Version: 4, Scope: PublicAgentBusinessScope(canonical),
		AgentDefinitionID: definition.ID, AgentDefinitionVersion: definition.Version,
		PermissionModes: permissionModes, ContextScopes: []string{canonical.Type},
		Skills:          definition.AllowUserSkills || len(definition.DefaultSkillScopes) > 0 || len(definition.SkillIDs) > 0,
		AllowUserSkills: definition.AllowUserSkills,
		WriteTools:      len(capabilities.WriteTools) > 0, BusinessTools: slices.Clone(definition.BusinessTools),
		Tools: names, DefaultSkills: defaultSkills,
		ModelRequirements: AgentModelRequirements{Text: true, ToolCalling: true, StreamOutput: true},
		InteractionPolicy: definition.InteractionPolicy, MemoryPolicy: definition.MemoryPolicy,
		Availability: availability,
	}
	if canonical.Type == "canvas" {
		set := CloudAgentCapabilitySetInfo()
		view.CapabilitySetVersion, view.CapabilitySetHash, view.NodeTypes = set.Version, set.Hash, set.Nodes
		view.ModelRequirements.Vision = true
	}
	view.Panel, view.Features, view.Budgets = agentPanelSurface(s, definition, canonical, permissionModes)
	return view, nil
}

// agentPanelSurface 是 v4 的 P1 实现：先由现有 Definition/业务类型映射；P3 改由 Profile 生成。
// agentProfilePromptSource 是 Profile 片段的编译结果，供 P3 的提示词接线使用。
// 默认关闭（CANVAS_AGENT_PROFILE_PROMPTS=1 才生效），保证旧运行合同不变。
type agentProfilePromptSource struct {
	Text    string
	ID      string
	Version int
	Hash    string
}

func profilePromptSource(businessType string, req CloudAgentRequest) (agentProfilePromptSource, bool) {
	compiled, ok := defaultAgentProfiles().Resolve(businessType, req.AgentDefinitionID)
	if !ok {
		return agentProfilePromptSource{}, false
	}
	texts := make([]string, 0, len(compiled.Fragments))
	for _, fragment := range compiled.Fragments {
		if !profileFragmentApplies(fragment.Ref, req) {
			continue
		}
		texts = append(texts, fragment.Text)
	}
	if len(texts) == 0 {
		return agentProfilePromptSource{}, false
	}
	return agentProfilePromptSource{
		Text: strings.Join(texts, "\n\n"), ID: compiled.Profile.ID,
		Version: compiled.Profile.Version, Hash: compiled.ProfileHash,
	}, true
}

// profileFragmentApplies 把 Profile 片段条件映射到本轮冻结的请求事实。
func profileFragmentApplies(ref agentprofiles.PromptFragmentRef, req CloudAgentRequest) bool {
	when := ref.When
	if when == nil {
		return true
	}
	mode := req.PermissionMode
	if mode == "" {
		mode = "request_approval"
	}
	if len(when.PermissionModeIn) > 0 && !slices.Contains(when.PermissionModeIn, mode) {
		return false
	}
	if len(when.PermissionModeNotIn) > 0 && slices.Contains(when.PermissionModeNotIn, mode) {
		return false
	}
	switch when.FeatureEnabled {
	case "":
		return true
	case "vision":
		return req.VisionEnabled
	case "webSearch":
		return req.WebSearchEnabled
	case "storyboard":
		return !req.StoryboardDisabled
	default:
		return false
	}
}

func agentPanelSurface(s *Service, definition AgentDefinition, scope AgentBusinessScope, permissionModes []string) (AgentPanelCapabilitiesView, AgentFeaturesView, AgentBudgetsView) {
	if compiled, ok := defaultAgentProfiles().Resolve(scope.Type, definition.ID); ok {
		return agentPanelSurfaceFromProfile(s, compiled.Profile)
	}
	return agentPanelSurfaceFromDefinition(s, definition, scope, permissionModes)
}

// agentPanelSurfaceFromProfile 把 Profile 的 panel/features/budgets 投影成 wire 视图。
// 运行期授权（consent）不在这里，仍由调用方读取持久化状态。
func agentPanelSurfaceFromProfile(s *Service, profile agentprofiles.Profile) (AgentPanelCapabilitiesView, AgentFeaturesView, AgentBudgetsView) {
	spec := profile.PanelCapabilities
	panel := AgentPanelCapabilitiesView{
		Title: spec.Title, Placeholder: spec.Placeholder, Welcome: spec.Welcome, Docking: spec.Docking,
		Controls: AgentPanelControlsView{
			Model: spec.Controls.Model, Reasoning: spec.Controls.Reasoning, Skills: spec.Controls.Skills,
			ContextUsage: spec.Controls.ContextUsage, SendMode: spec.Controls.SendMode, PermissionMode: spec.Controls.PermissionMode,
		},
		Slots:         slices.Clone(spec.Slots),
		ContextScopes: slices.Clone(spec.ContextScopes),
	}
	features := AgentFeaturesView{
		Storyboard: AgentStoryboardFeatureView{
			Supported: profile.Tools.Features.Storyboard.Supported, DefaultEnabled: profile.Tools.Features.Storyboard.DefaultEnabled,
			ToggleScope: profile.Tools.Features.Storyboard.ToggleScope,
		},
	}
	features.WebSearch.Supported = profile.Tools.Features.WebSearch
	if profile.Tools.Features.WebSearch {
		if enabled, err := s.agentWebSearchEnabled(); err == nil && enabled {
			features.WebSearch.Available = true
		}
	}
	budgets := AgentBudgetsView{
		DefaultPermissionMode: profile.Permissions.DefaultMode,
		Credits: AgentCreditsBudgetView{
			DefaultMax: int(math.Round(profile.Budgets.Credits.DefaultMax)),
			Min:        int(math.Round(profile.Budgets.Credits.Min)),
			Max:        int(math.Round(profile.Budgets.Credits.Max)),
		},
		Steps: AgentStepsBudgetView{DefaultMax: profile.Budgets.Steps.DefaultMax, Max: profile.Budgets.Steps.Max},
		Generation: AgentGenerationBudgetView{
			MaxTasksDefault: profile.Budgets.Generation.MaxTasksDefault, MaxTasksCeiling: profile.Budgets.Generation.MaxTasksCeiling,
			MaxVideoSecondsDefault: profile.Budgets.Generation.MaxVideoSecondsDefault, MaxVideoSecondsCeiling: profile.Budgets.Generation.MaxVideoSecondsCeiling,
		},
	}
	if budgets.DefaultPermissionMode == "" {
		if profile.Tools.ReadOnly {
			budgets.DefaultPermissionMode = "request_approval"
		} else {
			budgets.DefaultPermissionMode = "auto"
		}
	}
	return panel, features, budgets
}

// agentPanelSurfaceFromDefinition 是 Profile 不可用时的回退映射（P1 行为）。
func agentPanelSurfaceFromDefinition(s *Service, definition AgentDefinition, scope AgentBusinessScope, permissionModes []string) (AgentPanelCapabilitiesView, AgentFeaturesView, AgentBudgetsView) {
	skillsAvailable := definition.AllowUserSkills || len(definition.DefaultSkillScopes) > 0 || len(definition.SkillIDs) > 0
	panel := AgentPanelCapabilitiesView{
		Docking: "floating",
		Controls: AgentPanelControlsView{
			Model: true, Reasoning: true, Skills: skillsAvailable, ContextUsage: true, SendMode: true,
			PermissionMode: len(permissionModes) > 1,
		},
		Slots:         []string{},
		ContextScopes: []string{},
	}
	features := AgentFeaturesView{
		Storyboard: AgentStoryboardFeatureView{ToggleScope: "conversation"},
	}
	budgets := AgentBudgetsView{
		Credits: AgentCreditsBudgetView{DefaultMax: 20, Min: 1, Max: 200},
		Steps:   AgentStepsBudgetView{DefaultMax: 12, Max: 24},
	}
	switch scope.Type {
	case "canvas":
		panel.Title, panel.Placeholder = "画布助手", "输入消息，用 @ 引用节点，用 / 引用技能"
		panel.Welcome, panel.Docking = "从一个想法开始，和助手一起完成画布创作。", "floating-and-docked"
		panel.Slots = []string{"canvas-context", "canvas-undo", "storyboard-toggle"}
		panel.ContextScopes = []string{"canvas"}
		features.Storyboard = AgentStoryboardFeatureView{Supported: true, DefaultEnabled: true, ToggleScope: "conversation"}
		features.WebSearch.Supported = true
		if enabled, err := s.agentWebSearchEnabled(); err == nil && enabled {
			features.WebSearch.Available = true
		}
		budgets.Credits = AgentCreditsBudgetView{DefaultMax: 200, Min: 1, Max: 2000}
		budgets.Steps = AgentStepsBudgetView{DefaultMax: 0, Max: 60}
		budgets.Generation = AgentGenerationBudgetView{MaxTasksDefault: 4, MaxTasksCeiling: 20, MaxVideoSecondsDefault: 60, MaxVideoSecondsCeiling: 300}
	case "drama":
		panel.Title, panel.Placeholder = "短剧 Agent", "讨论剧情、人物与镜头；正式拆分仍在工作台触发"
		panel.Welcome = "先讨论本集内容。每轮发送时会冻结当前剧集作为分析目标。"
		panel.Slots = []string{"episode-target"}
		budgets.Credits = AgentCreditsBudgetView{DefaultMax: 20, Min: 1, Max: 200}
	case AgentPlatformBusinessType:
		panel.Title, panel.Placeholder = "平台对话", "说明你想完成的工作…"
		panel.Welcome = "这里提供当前账号已授权的平台对话能力。"
	}
	if definition.ReadOnly {
		budgets.DefaultPermissionMode = "request_approval"
	} else {
		budgets.DefaultPermissionMode = "auto"
	}
	return panel, features, budgets
}
