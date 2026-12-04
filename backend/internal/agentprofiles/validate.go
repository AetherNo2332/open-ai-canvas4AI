package agentprofiles

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	maxProfileIDRunes        = 80
	maxToolNameRunes         = 64
	maxStaticFragmentBytes   = 64 << 10
	fragmentDirPrefix        = "fragments"
	toggleScopeConversation  = "conversation"
	dockingFloating          = "floating"
	dockingFloatingAndDocked = "floating-and-docked"
)

var (
	profileIDPattern = regexp.MustCompile(`^[a-z0-9._-]{1,80}$`)
	toolNamePattern  = regexp.MustCompile(`^[a-z][a-z0-9]*(?:_[a-z0-9]+)*$`)

	allowedBusinessTypes = []string{"canvas", "drama", "platform"}
	allowedAuthorizers   = []string{"canvas_project", "drama_project", "platform_self"}
	allowedPermissions   = []string{"request_approval", "auto"}
	allowedMemoryPolicy  = []string{"", "off", "scope"}
	allowedInteractions  = []string{"", "ask_user"}
	allowedContextBuilds = []string{"canvas_catalog", "drama_episode", "scope_memory"}
	allowedFeatureConds  = []string{"storyboard", "webSearch", "visionFromModel", "shortplayFromCanvas"}
	allowedPanelSlots    = []string{
		"episode-target",
		"canvas-context",
		"canvas-undo",
		"storyboard-toggle",
	}
)

// ValidateProfile performs fail-closed validation on a single Profile and its fragments.
func ValidateProfile(profile Profile, root fs.FS) error {
	validators := []func() error{
		func() error { return validateIdentity(profile) },
		func() error { return validateTools(profile) },
		func() error { return validatePrompts(profile, root) },
		func() error { return validatePermissions(profile) },
		func() error { return validateBudgets(profile) },
		func() error { return validateSkills(profile) },
		func() error { return validateModelRequirements(profile) },
		func() error { return validatePanelCapabilities(profile) },
	}
	for _, check := range validators {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func validateIdentity(profile Profile) error {
	if profile.SchemaVersion != SchemaVersionV1 {
		return fmt.Errorf("profile %q: unsupported schemaVersion %q", profile.ID, profile.SchemaVersion)
	}
	if !profileIDPattern.MatchString(profile.ID) || len([]rune(profile.ID)) > maxProfileIDRunes {
		return fmt.Errorf("profile %q: invalid id", profile.ID)
	}
	if profile.Version <= 0 {
		return fmt.Errorf("profile %q: version must be >= 1", profile.ID)
	}
	if !slices.Contains(allowedBusinessTypes, profile.BusinessType) {
		return fmt.Errorf("profile %q: unsupported businessType %q", profile.ID, profile.BusinessType)
	}
	if !slices.Contains(allowedAuthorizers, profile.Authorizer) {
		return fmt.Errorf("profile %q: unsupported authorizer %q", profile.ID, profile.Authorizer)
	}
	return nil
}

func validateTools(profile Profile) error {
	if profile.Tools.BusinessTools == nil {
		return fmt.Errorf("profile %q: businessTools must be an explicit list", profile.ID)
	}
	seen := make(map[string]bool, len(profile.Tools.BusinessTools))
	for _, name := range profile.Tools.BusinessTools {
		if !toolNamePattern.MatchString(name) || len([]rune(name)) > maxToolNameRunes || strings.HasPrefix(name, "agent_tools_") {
			return fmt.Errorf("profile %q: invalid tool name %q", profile.ID, name)
		}
		if seen[name] {
			return fmt.Errorf("profile %q: duplicate business tool %q", profile.ID, name)
		}
		seen[name] = true
	}
	// TODO(P3): cross-check profile.Tools.ReadOnly against agentToolRegistry writeOnly tools
	// and verify each business tool belongs to profile.BusinessType once wired into internal/app.
	if err := validateToolFeatures(profile); err != nil {
		return err
	}
	return nil
}

func validateToolFeatures(profile Profile) error {
	features := profile.Tools.Features
	if profile.Tools.ReadOnly && features.Subagents.AllowWrite {
		return fmt.Errorf("profile %q: readOnly profile cannot allow subagent writes", profile.ID)
	}
	if features.Subagents.AllowWrite && !features.Subagents.Supported {
		return fmt.Errorf("profile %q: subagents.allowWrite requires subagents.supported", profile.ID)
	}
	if features.Storyboard.Supported && features.Storyboard.ToggleScope != toggleScopeConversation {
		return fmt.Errorf("profile %q: invalid storyboard toggleScope %q", profile.ID, features.Storyboard.ToggleScope)
	}
	return nil
}

func validatePrompts(profile Profile, root fs.FS) error {
	if strings.TrimSpace(profile.Prompts.CompilerVersion) == "" {
		return fmt.Errorf("profile %q: prompts.compilerVersion is required", profile.ID)
	}
	if len(profile.Prompts.SystemFragments) == 0 {
		return fmt.Errorf("profile %q: prompts.systemFragments must not be empty", profile.ID)
	}
	seenIDs := make(map[string]bool, len(profile.Prompts.SystemFragments))
	totalBytes := 0
	for _, frag := range profile.Prompts.SystemFragments {
		size, err := validateFragment(profile.ID, frag, seenIDs, root)
		if err != nil {
			return err
		}
		totalBytes += size
	}
	if totalBytes > maxStaticFragmentBytes {
		return fmt.Errorf("profile %q: static fragments exceed %d bytes (%d)", profile.ID, maxStaticFragmentBytes, totalBytes)
	}
	for _, builder := range profile.Prompts.DynamicContext.Builders {
		if !slices.Contains(allowedContextBuilds, builder) {
			return fmt.Errorf("profile %q: unsupported dynamicContext builder %q", profile.ID, builder)
		}
	}
	return nil
}

func validateFragment(profileID string, frag PromptFragmentRef, seenIDs map[string]bool, root fs.FS) (int, error) {
	if strings.TrimSpace(frag.ID) == "" || strings.TrimSpace(frag.Label) == "" {
		return 0, fmt.Errorf("profile %q: fragment id and label are required", profileID)
	}
	if seenIDs[frag.ID] {
		return 0, fmt.Errorf("profile %q: duplicate fragment id %q", profileID, frag.ID)
	}
	seenIDs[frag.ID] = true
	if err := validateFragmentCondition(profileID, frag.When); err != nil {
		return 0, err
	}
	clean, err := cleanFragmentPath(frag.Path)
	if err != nil {
		return 0, fmt.Errorf("profile %q: fragment %q: %w", profileID, frag.ID, err)
	}
	if root == nil {
		return 0, fmt.Errorf("profile %q: fragment filesystem is nil", profileID)
	}
	raw, err := fs.ReadFile(root, clean)
	if err != nil {
		return 0, fmt.Errorf("profile %q: read fragment %q: %w", profileID, frag.Path, err)
	}
	if !utf8.Valid(raw) || strings.TrimSpace(string(raw)) == "" {
		return 0, fmt.Errorf("profile %q: fragment %q must be non-empty UTF-8", profileID, frag.Path)
	}
	return len(raw), nil
}

func validateFragmentCondition(profileID string, cond *PromptFragmentCondition) error {
	if cond == nil {
		return nil
	}
	for _, mode := range cond.PermissionModeIn {
		if !slices.Contains(allowedPermissions, mode) {
			return fmt.Errorf("profile %q: invalid when.permissionModeIn %q", profileID, mode)
		}
	}
	for _, mode := range cond.PermissionModeNotIn {
		if !slices.Contains(allowedPermissions, mode) {
			return fmt.Errorf("profile %q: invalid when.permissionModeNotIn %q", profileID, mode)
		}
	}
	if cond.FeatureEnabled != "" && !slices.Contains(allowedFeatureConds, cond.FeatureEnabled) {
		return fmt.Errorf("profile %q: invalid when.featureEnabled %q", profileID, cond.FeatureEnabled)
	}
	return nil
}

func cleanFragmentPath(rel string) (string, error) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || strings.HasPrefix(trimmed, "/") || strings.Contains(trimmed, "\\") {
		return "", fmt.Errorf("invalid fragment path %q", rel)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("fragment path escapes root: %q", rel)
	}
	return path.Join(fragmentDirPrefix, cleaned), nil
}

func validatePermissions(profile Profile) error {
	modes := profile.Permissions.Modes
	if len(modes) == 0 {
		return fmt.Errorf("profile %q: permissions.modes must not be empty", profile.ID)
	}
	seen := make(map[string]bool, len(modes))
	for _, mode := range modes {
		if !slices.Contains(allowedPermissions, mode) || seen[mode] {
			return fmt.Errorf("profile %q: invalid or duplicate permission mode %q", profile.ID, mode)
		}
		seen[mode] = true
	}
	if !slices.Contains(modes, profile.Permissions.DefaultMode) {
		return fmt.Errorf("profile %q: defaultMode %q not in modes", profile.ID, profile.Permissions.DefaultMode)
	}
	// 只读 profile 只有 request_approval 一个对外模式；只读性由 Tools.ReadOnly 的内部态承载。
	if profile.Tools.ReadOnly && (len(modes) != 1 || modes[0] != "request_approval") {
		return fmt.Errorf("profile %q: readOnly profile must only allow request_approval mode", profile.ID)
	}
	if !slices.Contains(allowedMemoryPolicy, profile.Permissions.MemoryPolicy) {
		return fmt.Errorf("profile %q: invalid memoryPolicy %q", profile.ID, profile.Permissions.MemoryPolicy)
	}
	if !slices.Contains(allowedInteractions, profile.Permissions.InteractionPolicy) {
		return fmt.Errorf("profile %q: invalid interactionPolicy %q", profile.ID, profile.Permissions.InteractionPolicy)
	}
	return nil
}

func validateBudgets(profile Profile) error {
	c := profile.Budgets.Credits
	if c.Min <= 0 || c.DefaultMax < c.Min || c.Max < c.DefaultMax {
		return fmt.Errorf("profile %q: invalid credit budget bounds", profile.ID)
	}
	s := profile.Budgets.Steps
	if s.DefaultMax < 0 || s.Max < s.DefaultMax {
		return fmt.Errorf("profile %q: invalid step budget bounds", profile.ID)
	}
	g := profile.Budgets.Generation
	if g.MaxTasksDefault < 0 || g.MaxTasksCeiling < g.MaxTasksDefault ||
		g.MaxVideoSecondsDefault < 0 || g.MaxVideoSecondsCeiling < g.MaxVideoSecondsDefault {
		return fmt.Errorf("profile %q: invalid generation budget bounds", profile.ID)
	}
	if profile.Tools.ReadOnly && (g.MaxTasksDefault != 0 || g.MaxTasksCeiling != 0 || g.MaxVideoSecondsDefault != 0 || g.MaxVideoSecondsCeiling != 0) {
		return fmt.Errorf("profile %q: readOnly profile must have zero generation budgets", profile.ID)
	}
	return nil
}

func validateSkills(profile Profile) error {
	seen := make(map[string]bool, len(profile.Skills.DefaultScopes))
	for _, scope := range profile.Skills.DefaultScopes {
		if (scope != "global" && scope != profile.BusinessType) || seen[scope] {
			return fmt.Errorf("profile %q: invalid or duplicate defaultScope %q", profile.ID, scope)
		}
		seen[scope] = true
	}
	return nil
}

func validateModelRequirements(profile Profile) error {
	if !profile.ModelRequirements.Text {
		return fmt.Errorf("profile %q: modelRequirements.text must be true", profile.ID)
	}
	if profile.ModelRequirements.MinContextWindowTokens < 0 {
		return fmt.Errorf("profile %q: minContextWindowTokens must be >= 0", profile.ID)
	}
	return nil
}

func validatePanelCapabilities(profile Profile) error {
	panel := profile.PanelCapabilities
	if strings.TrimSpace(panel.Title) == "" || strings.TrimSpace(panel.Placeholder) == "" || strings.TrimSpace(panel.Welcome) == "" {
		return fmt.Errorf("profile %q: panelCapabilities title, placeholder and welcome are required", profile.ID)
	}
	if panel.Docking != dockingFloating && panel.Docking != dockingFloatingAndDocked {
		return fmt.Errorf("profile %q: invalid panelCapabilities.docking %q", profile.ID, panel.Docking)
	}
	seenSlots := make(map[string]bool, len(panel.Slots))
	for _, slot := range panel.Slots {
		if !slices.Contains(allowedPanelSlots, slot) || seenSlots[slot] {
			return fmt.Errorf("profile %q: invalid or duplicate panel slot %q", profile.ID, slot)
		}
		seenSlots[slot] = true
	}
	for _, scope := range panel.ContextScopes {
		if !slices.Contains(allowedBusinessTypes, scope) {
			return fmt.Errorf("profile %q: invalid panel contextScope %q", profile.ID, scope)
		}
	}
	return nil
}
