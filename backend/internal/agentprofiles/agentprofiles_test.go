package agentprofiles

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestLoadDefaultProfiles(t *testing.T) {
	registry, err := LoadDefault()
	if err != nil {
		t.Fatalf("LoadDefault() failed: %v", err)
	}
	if got := len(registry.All()); got != 3 {
		t.Fatalf("loaded profile count = %d, want 3", got)
	}

	cases := []struct {
		businessType string
		wantID       string
		wantReadOnly bool
		wantSlots    int
	}{
		{businessType: "canvas", wantID: "canvas.default", wantReadOnly: false, wantSlots: 5},
		{businessType: "drama", wantID: "drama.analysis", wantReadOnly: true, wantSlots: 1},
		{businessType: "platform", wantID: "platform.default", wantReadOnly: true, wantSlots: 0},
	}
	for _, tc := range cases {
		compiled, ok := registry.Resolve(tc.businessType, "")
		if !ok {
			t.Fatalf("Resolve(%q, \"\") returned not found", tc.businessType)
		}
		if compiled.Profile.ID != tc.wantID {
			t.Fatalf("business %q default id = %q, want %q", tc.businessType, compiled.Profile.ID, tc.wantID)
		}
		if compiled.Profile.Tools.ReadOnly != tc.wantReadOnly {
			t.Fatalf("business %q readOnly = %v, want %v", tc.businessType, compiled.Profile.Tools.ReadOnly, tc.wantReadOnly)
		}
		if len(compiled.Profile.PanelCapabilities.Slots) != tc.wantSlots {
			t.Fatalf("business %q slots = %d, want %d", tc.businessType, len(compiled.Profile.PanelCapabilities.Slots), tc.wantSlots)
		}
		if len(compiled.Fragments) == 0 || compiled.ProfileHash == "" || compiled.FragmentsHash == "" {
			t.Fatalf("business %q missing compiled fragments or hashes", tc.businessType)
		}
	}

	if _, ok := registry.Resolve("canvas", "drama.analysis"); ok {
		t.Fatal("cross-business profile resolution must fail")
	}
}

func TestProfileHashStability(t *testing.T) {
	first, err := LoadDefault()
	if err != nil {
		t.Fatalf("first LoadDefault() failed: %v", err)
	}
	second, err := LoadDefault()
	if err != nil {
		t.Fatalf("second LoadDefault() failed: %v", err)
	}
	for _, businessType := range []string{"canvas", "drama", "platform"} {
		a, _ := first.Resolve(businessType, "")
		b, _ := second.Resolve(businessType, "")
		if a.ProfileHash != b.ProfileHash || a.FragmentsHash != b.FragmentsHash {
			t.Fatalf("business %q hash drifted between loads", businessType)
		}
	}

	baseYAML := validMinimalPlatformYAML()
	lfFS := fstest.MapFS{
		"profiles/platform.default.yaml": {Data: []byte(baseYAML)},
		"fragments/core-runtime.md":      {Data: []byte("# core\nline 2\n")},
	}
	crlfFS := fstest.MapFS{
		"profiles/platform.default.yaml": {Data: []byte(strings.ReplaceAll(baseYAML, "\n", "\r\n"))},
		"fragments/core-runtime.md":      {Data: []byte("# core\r\nline 2\r\n")},
	}
	rLF, err := LoadFromFS(lfFS)
	if err != nil {
		t.Fatalf("LoadFromFS(LF) failed: %v", err)
	}
	rCRLF, err := LoadFromFS(crlfFS)
	if err != nil {
		t.Fatalf("LoadFromFS(CRLF) failed: %v", err)
	}
	pLF, _ := rLF.Resolve("platform", "")
	pCRLF, _ := rCRLF.Resolve("platform", "")
	if pLF.ProfileHash != pCRLF.ProfileHash {
		t.Fatalf("newline normalization failed: LF=%s CRLF=%s", pLF.ProfileHash, pCRLF.ProfileHash)
	}

	changedFS := fstest.MapFS{
		"profiles/platform.default.yaml": {Data: []byte(baseYAML)},
		"fragments/core-runtime.md":      {Data: []byte("# core\nline 2 modified\n")},
	}
	rChanged, err := LoadFromFS(changedFS)
	if err != nil {
		t.Fatalf("LoadFromFS(changed) failed: %v", err)
	}
	pChanged, _ := rChanged.Resolve("platform", "")
	if pChanged.ProfileHash == pLF.ProfileHash {
		t.Fatal("fragment content change must change ProfileHash")
	}
}

func TestValidationFailures(t *testing.T) {
	base := validMinimalPlatformYAML()
	cases := []struct {
		name    string
		files   fstest.MapFS
		wantErr string
	}{
		{
			name: "missing id",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "id: platform.default", "id: \"\"", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "invalid id",
		},
		{
			name: "zero version",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "version: 1", "version: 0", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "version must be >= 1",
		},
		{
			name: "unknown businessType",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "businessType: platform", "businessType: unknown", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "unsupported businessType",
		},
		{
			name: "duplicate isDefault for same business",
			files: fstest.MapFS{
				"profiles/a.yaml":           {Data: []byte(base)},
				"profiles/b.yaml":           {Data: []byte(strings.Replace(base, "id: platform.default", "id: platform.alt", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "duplicate default profiles",
		},
		{
			name: "invalid tool name",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "businessTools: []", "businessTools: [BadToolName]", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "invalid tool name",
		},
		{
			name: "empty fragment content",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(base)},
				"fragments/core-runtime.md": {Data: []byte("   \n\t ")},
			},
			wantErr: "non-empty UTF-8",
		},
		{
			name: "invalid panel docking",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "docking: floating", "docking: sidebar", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "invalid panelCapabilities.docking",
		},
		{
			name: "unknown panel slot",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "slots: []", "slots: [canvas-preview]", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "invalid or duplicate panel slot",
		},
		{
			name: "readOnly with write permission mode",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(strings.Replace(base, "modes: [request_approval]", "modes: [request_approval, auto]", 1))},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "readOnly profile must only allow request_approval mode",
		},
		{
			name: "unknown YAML field rejected strictly",
			files: fstest.MapFS{
				"profiles/p.yaml":           {Data: []byte(base + "\nconsent:\n  enabled: true\n")},
				"fragments/core-runtime.md": {Data: []byte("# core\n")},
			},
			wantErr: "parse profile YAML",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFromFS(tc.files)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("LoadFromFS() err = %v, want substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestReadOnlyWriteToolCrossCheckTODO(t *testing.T) {
	t.Skip("TODO(P3): cross-check readOnly against agentToolRegistry writeOnly tools once wired into internal/app")
}

func validMinimalPlatformYAML() string {
	return `schemaVersion: agent-profile/v1
id: platform.default
version: 1
businessType: platform
isDefault: true
authorizer: platform_self
tools:
  readOnly: true
  businessTools: []
  systemTools:
    planUpdate: true
    finishRun: true
    askUser: true
    skillRead: false
  features:
    visionFromModel: false
    webSearch: false
    shortplayFromCanvas: false
    storyboard:
      supported: false
      defaultEnabled: false
      toggleScope: ""
    subagents:
      supported: false
      allowWrite: false
prompts:
  compilerVersion: profile-compiler/v1
  systemFragments:
    - id: core
      label: 通用运行策略
      path: core-runtime.md
  dynamicContext:
    builders: []
    includeSharedPreferences: true
    includeExecutionSnapshot: true
permissions:
  modes: [request_approval]
  defaultMode: request_approval
  memoryPolicy: "off"
  interactionPolicy: ask_user
budgets:
  credits:
    defaultMax: 20
    min: 1
    max: 100
  steps:
    defaultMax: 12
    max: 24
  generation:
    maxTasksDefault: 0
    maxTasksCeiling: 0
    maxVideoSecondsDefault: 0
    maxVideoSecondsCeiling: 0
skills:
  allowUserSkills: false
  defaultScopes: []
  pinnedSkillIds: []
modelRequirements:
  text: true
  toolCalling: true
  vision: false
  streamOutput: true
  minContextWindowTokens: 0
panelCapabilities:
  title: 平台对话
  placeholder: 说明你想完成的工作…
  welcome: 这里提供当前账号已授权的平台对话能力。
  docking: floating
  controls:
    model: true
    reasoning: true
    skills: true
    contextUsage: true
    sendMode: true
    permissionMode: false
    budget: false
  slots: []
  contextScopes: []
`
}
