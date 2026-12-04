package app

import (
	"slices"
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

// P3 接线守卫：Profile 是业务配置的唯一来源，必须与注册的 Definition 保持一致。
func TestBusinessProfilesMatchRegisteredDefinitions(t *testing.T) {
	registry := defaultAgentProfiles()
	if registry == nil {
		t.Fatal("business profiles failed to load")
	}
	s, _, _, _ := creationTestService(t)
	count := 0
	for _, compiled := range registry.All() {
		profile := compiled.Profile
		definition, err := s.ResolveAgentDefinition(profile.BusinessType, profile.ID)
		if err != nil {
			t.Fatalf("profile %s has no registered definition: %v", profile.ID, err)
		}
		if definition.BusinessType != profile.BusinessType || definition.ReadOnly != profile.Tools.ReadOnly {
			t.Fatalf("profile %s identity drifted: definition=%+v profile=%+v", profile.ID, definition, profile)
		}
		if !slices.Equal(slices.Sorted(slices.Values(definition.BusinessTools)), slices.Sorted(slices.Values(profile.Tools.BusinessTools))) {
			t.Fatalf("profile %s business tools drifted:\ndefinition=%v\nprofile=%v", profile.ID, definition.BusinessTools, profile.Tools.BusinessTools)
		}
		count++
	}
	if count != 3 {
		t.Fatalf("expected three business profiles, got %d", count)
	}
}

func TestCapabilitiesPanelComesFromBusinessProfile(t *testing.T) {
	s, db, _, _ := creationTestService(t)
	if err := db.Create(&model.CanvasProject{ID: "profile-canvas", UserID: "user", PayloadJSON: `{"nodes":[]}`}).Error; err != nil {
		t.Fatal(err)
	}
	view, err := s.AgentCapabilities("user", AgentBusinessScope{Type: "canvas", ID: "profile-canvas"}, "canvas.default")
	if err != nil {
		t.Fatal(err)
	}
	if view.Version != 4 || view.Panel.Title != "画布助手" || view.Panel.Docking != "floating-and-docked" ||
		!slices.Contains(view.Panel.Slots, "storyboard-toggle") || !slices.Contains(view.Panel.ContextScopes, "canvas") {
		t.Fatalf("profile panel was not projected: %+v", view.Panel)
	}
	if slices.ContainsFunc(view.Panel.Slots, func(slot string) bool { return strings.HasPrefix(slot, "subagent-") }) {
		t.Fatalf("profile panel leaked a subagent slot: %+v", view.Panel.Slots)
	}
	if view.Features.Subagents.Supported || !view.Features.Storyboard.Supported {
		t.Fatalf("profile features were not projected: %+v", view.Features)
	}
	if view.Budgets.Credits.DefaultMax != 200 || view.Budgets.DefaultPermissionMode != "auto" || view.Budgets.Generation.MaxTasksDefault != 4 {
		t.Fatalf("profile budgets were not projected: %+v", view.Budgets)
	}
}

// P3 兼容窗口：Profile 提示片段只在显式开启后接管系统提示 ID/哈希。
func TestProfilePromptActivationIsFlagGated(t *testing.T) {
	request := agentTestRequest()
	_, policy, err := compileCloudAgentPolicies(request, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if policy.SystemPolicyID != "cloud-agent-system" {
		t.Fatalf("default policy id = %q, want cloud-agent-system", policy.SystemPolicyID)
	}
	t.Setenv("CANVAS_AGENT_PROFILE_PROMPTS", "1")
	_, activated, err := compileCloudAgentPolicies(request, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if activated.SystemPolicyID != "canvas.default" {
		t.Fatalf("activated policy id = %q, want canvas.default", activated.SystemPolicyID)
	}
	if activated.MediaPolicyID == "" {
		t.Fatal("profile prompt mode must keep media policy identity for runtime validation")
	}
	if err := validateCloudAgentPolicySnapshot(activated); err != nil {
		t.Fatalf("profile policy snapshot was rejected by runtime validation: %v", err)
	}
}
