package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"yingce/backend/internal/canvas/capability"
	"yingce/backend/internal/model"
)

func TestCloudAgentMixedCanvasReadsUnsupportedNodesWithoutGrantingCapabilities(t *testing.T) {
	nodes := []map[string]any{{"id": "text", "type": "text", "metadata": map[string]any{"content": "readable"}}}
	for _, kind := range []string{"ai-art-critique", "future-plugin"} {
		nodes = append(nodes, map[string]any{"id": kind, "type": kind, "title": "插件节点", "position": map[string]any{"x": 10.0, "y": 20.0}, "metadata": map[string]any{"content": "PRIVATE_SENTINEL", "apiKey": "PRIVATE_SENTINEL"}})
		if _, supported := cloudAgentNodeCapabilityForType(kind); supported {
			t.Fatalf("unsupported type gained write capability: %s", kind)
		}
		if err := validateCreationOps([]CreationCanvasOp{{Type: "add_node", ID: "new", NodeType: kind}}); err == nil {
			t.Fatalf("unsupported creation accepted: %s", kind)
		}
		if _, _, err := cloudAgentReferenceDescriptor(nodes[len(nodes)-1]); err == nil {
			t.Fatalf("unsupported media reference accepted: %s", kind)
		}
		if err := validateCloudAgentConnection(nodes, kind, "text"); err == nil {
			t.Fatalf("unsupported connection accepted: %s", kind)
		}
	}
	// Config and drawing are now builtin adapters; their arbitrary metadata is
	// still excluded from both catalog and precise read projections.
	for _, kind := range []string{"config", "drawing"} {
		nodes = append(nodes, map[string]any{"id": kind, "type": kind, "metadata": map[string]any{"apiKey": "PRIVATE_SENTINEL"}})
		if descriptor, supported := cloudAgentNodeCapabilityForType(kind); !supported || !descriptor.CanUpdate {
			t.Fatalf("builtin adapter is missing create/update capability: %s", kind)
		}
		if err := validateCreationOps([]CreationCanvasOp{{Type: "add_node", ID: "new", NodeType: kind}}); err != nil {
			t.Fatalf("builtin creation rejected: %s: %v", kind, err)
		}
	}
	doc := map[string]any{"nodes": nodes, "connections": []map[string]any{{"id": "edge", "fromNodeId": "drawing", "toNodeId": "text"}}}
	raw, _ := json.Marshal(doc)
	summary, err := cloudAgentCanvasSummary(&model.CanvasProject{PayloadJSON: string(raw)})
	if err != nil || strings.Contains(summary, "PRIVATE_SENTINEL") || !strings.Contains(summary, `"agentSupported":false`) {
		t.Fatalf("mixed summary failed or leaked metadata: %v", err)
	}
	for _, ids := range [][]string{nil, {"drawing", "config"}} {
		view, err := cloudAgentCanvasState(nil, "user", "agent-canvas", doc, 0, ids, 0)
		if err != nil {
			t.Fatal(err)
		}
		result := view.(map[string]any)
		encoded, _ := json.Marshal(result)
		if strings.Contains(string(encoded), "PRIVATE_SENTINEL") || result["snapshotHash"] != cloudAgentCanvasHash(doc) || len(result["connections"].([]any)) != 1 {
			t.Fatal("unsafe projection or lost snapshot/connection")
		}
		want := len(nodes)
		if ids != nil {
			want = len(ids)
		}
		if len(result["nodes"].([]any)) != want {
			t.Fatal("nodes silently omitted")
		}
	}
}

func TestCloudAgentCanvasSummaryIsACatalogNotNodeBodies(t *testing.T) {
	body := strings.Repeat("镜", 4000)
	nodes := make([]map[string]any, 0, 200)
	for index := 0; index < 200; index++ {
		nodes = append(nodes, map[string]any{
			"id":    fmt.Sprintf("node-%d", index),
			"type":  "text",
			"title": fmt.Sprintf("镜头 %d %s", index, strings.Repeat("标题", 40)),
			"metadata": map[string]any{
				"content": body, "prompt": "PRIVATE_PROMPT", "apiKey": "PRIVATE_SENTINEL",
			},
		})
	}
	raw, err := json.Marshal(map[string]any{"nodes": nodes})
	if err != nil {
		t.Fatal(err)
	}
	summary, err := cloudAgentCanvasSummary(&model.CanvasProject{Title: "大画布", PayloadJSON: string(raw)})
	if err != nil {
		t.Fatalf("large canvas catalog rejected: %v", err)
	}
	if strings.Contains(summary, body[:40]) || strings.Contains(summary, "PRIVATE_PROMPT") || strings.Contains(summary, "PRIVATE_SENTINEL") || strings.Contains(summary, `"content"`) {
		t.Fatal("catalog leaked node bodies or metadata")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(summary), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed["kind"] != "node_catalog" || parsed["totalNodes"] != float64(200) {
		t.Fatalf("catalog identity = %+v", parsed)
	}
	included, _ := parsed["includedNodes"].(float64)
	omitted, _ := parsed["omittedNodes"].(float64)
	if included <= 0 || omitted <= 0 || int(included+omitted) != 200 || included > float64(cloudAgentCanvasSummaryMaxNodes) {
		t.Fatalf("expected a bounded catalog, included=%v omitted=%v", included, omitted)
	}
	if len(summary) > cloudAgentCanvasSummaryBudgetBytes+4096 {
		t.Fatalf("catalog still carries canvas-sized payload: %d", len(summary))
	}
}

func TestCloudAgentCanvasSummaryUsesSelectedNodeNeighborhood(t *testing.T) {
	doc := map[string]any{
		"nodes": []map[string]any{
			{"id": "focus", "type": "text", "title": "主体"},
			{"id": "neighbor", "type": "image", "title": "关联素材"},
			{"id": "unrelated", "type": "text", "title": "无关内容"},
		},
		"connections": []map[string]any{{"fromNodeId": "focus", "toNodeId": "neighbor"}},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := cloudAgentCanvasSummary(&model.CanvasProject{PayloadJSON: string(raw)}, "focus")
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(summary), &result); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(result["nodes"])
	if strings.Contains(string(encoded), "unrelated") || !strings.Contains(string(encoded), "focus") || !strings.Contains(string(encoded), "neighbor") {
		t.Fatalf("focused catalog did not include exactly the local graph neighborhood: %s", encoded)
	}
	selection := result["selection"].(map[string]any)
	if selection["includedNeighbors"] != float64(1) || selection["nextReadDepth"] != float64(1) {
		t.Fatalf("focused catalog metadata is incorrect: %+v", selection)
	}
	if _, err := cloudAgentCanvasSummary(&model.CanvasProject{PayloadJSON: string(raw)}, "deleted"); err == nil {
		t.Fatal("stale selected node was accepted")
	}
}

func TestCloudAgentToolsFollowCanvasCapabilityRegistry(t *testing.T) {
	req := agentTestRequest()
	req.PermissionMode = "auto"
	req.ContextScope = []string{"canvas"}
	req.Budget.MaxGenerationTasks = 1
	functions := map[string]map[string]any{}
	for _, tool := range cloudAgentTools(req) {
		function := tool["function"].(map[string]any)
		functions[function["name"].(string)] = function["parameters"].(map[string]any)
	}
	apply := functions["canvas_apply_ops"]
	if apply == nil {
		t.Fatal("canvas write tool is missing")
	}
	ops := apply["properties"].(map[string]any)["ops"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	if got := ops["nodeType"].(map[string]any)["enum"]; !reflect.DeepEqual(got, canvasCapabilityRegistry.AgentTypes()) {
		t.Fatalf("node types differ from Agent registry: %v", got)
	}
	patch := ops["patch"].(map[string]any)["properties"].(map[string]any)
	nodeTypes := cloudAgentNodeTypes()["nodes"].([]map[string]any)
	nodeTypeDefinitions := map[string]map[string]any{}
	for _, item := range nodeTypes {
		nodeTypeDefinitions[item["type"].(string)] = item
	}
	for _, descriptor := range canvasCapabilityRegistry.AgentList() {
		if !descriptor.CanUpdate && len(descriptor.PatchFields) != 0 {
			t.Fatalf("non-updateable capability %s declares dead patch fields", descriptor.Type)
		}
		for key, field := range descriptor.PatchFields {
			property, ok := patch[key].(map[string]any)
			if !ok || (field.Kind != "" && !agentSchemaDeclaresType(property, field.Kind)) {
				t.Fatalf("patch field %s (%s) missing from tool schema", key, descriptor.Type)
			}
			for _, choice := range field.AnyOf {
				if !agentSchemaDeclaresType(property, choice.Kind) {
					t.Fatalf("patch field %s (%s) lost alternative %s", key, descriptor.Type, choice.Kind)
				}
			}
			if field.Kind != "" && (field.Nullable || field.Resettable) && !agentSchemaDeclaresType(property, "null") {
				t.Fatalf("patch field %s (%s) lost explicit clearing", key, descriptor.Type)
			}
			definitions, _ := nodeTypeDefinitions[descriptor.Type]["updateFields"].(map[string]any)
			definition, _ := definitions[key].(map[string]any)
			if field.Label == "" || definition["label"] != field.Label {
				t.Fatalf("patch field %s (%s) has no stable user-facing label", key, descriptor.Type)
			}
		}
	}
	if got := functions["generate_media"]["properties"].(map[string]any)["mode"].(map[string]any)["enum"]; !reflect.DeepEqual(got, cloudAgentGenerationModeNames()) {
		t.Fatalf("generation modes differ from implemented adapters: %v", got)
	}
	if got := CloudAgentCapabilitySetInfo(); got.Hash != canvasCapabilityRegistry.Hash() || got.Version != capability.SetVersion || !reflect.DeepEqual(got.Nodes, canvasCapabilityRegistry.AgentTypes()) {
		t.Fatalf("capability endpoint info differs from Agent registry: %+v", got)
	}
	for _, hidden := range []string{"x", "y", "width", "height", "manualSize", "locked", "fontSize", "model", "size", "imageBatchExpanded", "richText"} {
		if _, exists := patch[hidden]; exists {
			t.Fatalf("Agent patch schema still exposes hidden field %s", hidden)
		}
	}
}

func TestCloudAgentImageWorkUsesSharedMultimodalAndGenerationTools(t *testing.T) {
	for _, tc := range []struct {
		name     string
		readOnly bool
		wantGen  bool
	}{
		{"auto", false, true},
		{"request_approval", false, true},
		{"read-only profile", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := tierAutoRequest()
			req.PermissionMode = "auto"
			req.readOnlyProfile = tc.readOnly
			names := cloudAgentToolNames(cloudAgentTools(req))
			if !containsToolName(names, "canvas_inspect_image") {
				t.Fatal("multimodal inspection missing")
			}
			if containsToolName(names, "generate_media") != tc.wantGen {
				t.Fatalf("shared image generation bypassed permissions: %v", names)
			}
		})
	}
}

func TestCloudAgentPolicyUsesNativeSkillsWithoutInliningSkillBody(t *testing.T) {
	skill := cloudAgentSkill{ID: "skill-1", Name: "任务技能", Description: "当用户要写短剧剧本时调用", Version: "v1", Hash: agentContentHash("skill"), Instruction: "PRIVATE_SKILL_BODY", Files: map[string]string{"references/a.md": "A"}}
	text, _, err := compileCloudAgentPolicies(agentTestRequest(), []cloudAgentSkill{skill}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, skill.Instruction) || strings.Contains(text, `"skillRuntimeMode"`) || strings.Contains(text, `"skills":[`) {
		t.Fatalf("compiled policy did not publish a safe on-demand skill manifest: %s", text)
	}
}

func TestCloudAgentPolicyLeavesOversizedSkillDescriptionToNativeIndex(t *testing.T) {
	long := strings.Repeat("描", 600)
	skill := cloudAgentSkill{ID: "skill-2", Name: "长描述技能", Description: long, Version: "v1", Hash: agentContentHash("skill2")}
	text, _, err := compileCloudAgentPolicies(agentTestRequest(), []cloudAgentSkill{skill}, "")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, long) || strings.Contains(text, strings.Repeat("描", 500)+"…") || strings.Contains(text, skill.Name) {
		t.Fatal("native skill descriptions must remain in the Skill index instead of the policy prefix")
	}
}

func TestCloudAgentPolicyPublishesCapabilityRoutingGuide(t *testing.T) {
	text, _, err := compileCloudAgentPolicies(agentTestRequest(), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"节点能力速查",
		"由服务端能力注册表生成",
		"分镜脚本（script）",
		"多镜头",
		"逐镜审查",
		"后续维护",
		"单画面、一次性说明或快速试验优先轻量节点",
		"普通文本或 Markdown 不能伪装成结构化分镜",
		"不为形式强制使用任何节点",
	} {
		if !strings.Contains(text, expected) {
			t.Fatalf("compiled policy omitted capability routing guidance %q: %s", expected, text)
		}
	}
}

func TestCloudAgentGenerationAdapterRejectsUnimplementedMode(t *testing.T) {
	original := canvasCapabilityRegistry
	defer func() { canvasCapabilityRegistry = original }()
	descriptors := original.List()
	descriptors = append(descriptors, capability.Descriptor{
		Type: "table", Version: "1", Label: "多维表格", DefaultWidth: 640, DefaultHeight: 400,
		InputKind: "table_data", GenerationMode: "table-render",
	})
	registry, err := capability.NewRegistry(descriptors)
	if err != nil {
		t.Fatal(err)
	}
	canvasCapabilityRegistry = registry
	if descriptor, ok := cloudAgentNodeCapabilityForGenerationMode("table-render"); !ok || descriptor.Type != "table" {
		t.Fatal("hypothetical new mode did not resolve its canvas descriptor")
	}
	if cloudAgentGenerationModeSupported("table-render") || cloudAgentMediaOperation("table-render", nil) != "" {
		t.Fatal("unimplemented mode may create a billable task")
	}
	for _, mode := range cloudAgentGenerationModeNames() {
		if mode == "table-render" {
			t.Fatal("unimplemented billing mode appeared in the tool schema")
		}
	}
	if err := validateCloudAgentMediaReferences("table-render", nil); err == nil {
		t.Fatal("unimplemented mode accepted media references")
	}
	for _, mode := range cloudAgentGenerationModeNames() {
		if _, ok := cloudAgentNodeCapabilityForGenerationMode(mode); !ok || cloudAgentMediaOperation(mode, nil) == "" {
			t.Fatalf("exposed mode %s lacks a node or task adapter", mode)
		}
	}
}

func TestCloudAgentProjectionRejectsMissingAdapterAndOpaqueMetadata(t *testing.T) {
	node := map[string]any{"id": "n1", "type": "text", "title": "镜头"}
	meta := map[string]any{"content": "公开正文", "storageKey": "resource:private", "url": "https://private.example/test", "status": "idle"}
	descriptor, _ := cloudAgentNodeCapabilityForType("text")
	projected, err := cloudAgentProjectNodeFields(node, meta, descriptor, descriptor.DetailFields, 16000, cloudAgentProjectionDetail, 0)
	if err != nil || projected["content"] != "公开正文" || projected["storageKey"] != nil || projected["url"] != nil {
		t.Fatalf("unsafe or incomplete projection: %v, %v", projected, err)
	}
	descriptor.ProjectionField = "storyboard"
	descriptor.ProjectionKind = "unregistered-projector"
	descriptor.DetailFields = []string{"storyboard"}
	meta["storyboard"] = map[string]any{"rows": []any{}}
	if _, err := cloudAgentProjectNodeFields(node, meta, descriptor, descriptor.DetailFields, 16000, cloudAgentProjectionDetail, 0); err == nil {
		t.Fatal("unregistered structured projector must fail closed")
	}
}

func TestCloudAgentCanvasStateDoesNotForwardUnknownObjectFields(t *testing.T) {
	doc := map[string]any{"nodes": []map[string]any{{
		"id": "safe", "type": "text", "title": "镜头",
		"position": map[string]any{"x": 10.0, "y": 20.0, "storageKey": "resource:secret"},
		"width":    200.0, "metadata": map[string]any{"status": map[string]any{"url": "https://secret.invalid"}, "content": "画面内容"},
	}}}
	view, err := cloudAgentCanvasState(nil, "user", "agent-canvas", doc, 0, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	item := view.(map[string]any)["nodes"].([]any)[0].(map[string]any)
	if _, leaked := item["position"]; leaked {
		t.Fatalf("position must not be projected to model context: %v", item)
	}
	if _, leaked := item["width"]; leaked {
		t.Fatalf("width must not be projected to model context: %v", item)
	}
	if item["status"] != nil || item["content"] != "画面内容" {
		t.Fatalf("unsafe object fields leaked into model context: %v", item)
	}
}

func TestCloudAgentDurablePolicySnapshotRejectsMissingOrUnsupportedContracts(t *testing.T) {
	_, snapshot, err := compileCloudAgentPolicies(agentTestRequest(), nil, "")
	if err != nil || validateCloudAgentPolicySnapshot(snapshot) != nil {
		t.Fatalf("valid policy snapshot rejected: %v", err)
	}
	tests := []struct {
		name   string
		mutate func(*cloudAgentPolicySnapshot)
	}{
		{"missing compiler", func(p *cloudAgentPolicySnapshot) { p.CompilerVersion = "" }},
		{"unsupported compiler", func(p *cloudAgentPolicySnapshot) { p.CompilerVersion = "future" }},
		{"missing system id", func(p *cloudAgentPolicySnapshot) { p.SystemPolicyID = "" }},
		{"missing system hash", func(p *cloudAgentPolicySnapshot) { p.SystemPolicyHash = "" }},
		{"missing media id", func(p *cloudAgentPolicySnapshot) { p.MediaPolicyID = "" }},
		{"missing media hash", func(p *cloudAgentPolicySnapshot) { p.MediaPolicyHash = "" }},
		{"missing capability version", func(p *cloudAgentPolicySnapshot) { p.CapabilitySetVersion = "" }},
		{"missing capability hash", func(p *cloudAgentPolicySnapshot) { p.CapabilitySetHash = "" }},
		{"invalid reasoning", func(p *cloudAgentPolicySnapshot) { p.ReasoningMode = "enabled" }},
		{"changed system contents", func(p *cloudAgentPolicySnapshot) { p.SystemPolicyHash = agentContentHash("different system") }},
		{"changed media contents", func(p *cloudAgentPolicySnapshot) { p.MediaPolicyHash = agentContentHash("different media") }},
		{"changed canvas contract", func(p *cloudAgentPolicySnapshot) { p.CapabilitySetHash = agentContentHash("different capabilities") }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			corrupt := snapshot
			test.mutate(&corrupt)
			if err := validateCloudAgentPolicySnapshot(corrupt); err == nil {
				t.Fatal("corrupted durable policy snapshot was accepted")
			}
		})
	}
}

func TestCloudAgentReasoningLevelsSurvivePolicySnapshot(t *testing.T) {
	for _, mode := range []string{"off", "auto", "deep", "minimal", "low", "medium", "high", "max"} {
		t.Run(mode, func(t *testing.T) {
			request := agentTestRequest()
			request.ReasoningMode = mode
			if err := validateCloudAgentRequest(&request); err != nil {
				t.Fatal(err)
			}
			_, snapshot, err := compileCloudAgentPolicies(request, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := validateCloudAgentPolicySnapshot(snapshot); err != nil {
				t.Fatal(err)
			}
			if snapshot.ReasoningMode != mode || cloudAgentThinkingLevel(snapshot.ReasoningMode, false) != mode {
				t.Fatalf("reasoning level changed after persistence: %q", snapshot.ReasoningMode)
			}
		})
	}
}

func TestCloudAgentHarnessChangeBlocksContinuation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CANVAS_AGENT_HARNESS_DIR", dir)
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(path, []byte("Project guidance v1"), 0600); err != nil {
		t.Fatal(err)
	}
	_, snapshot, err := compileCloudAgentPolicies(agentTestRequest(), nil, "")
	if err != nil || validateCloudAgentPolicySnapshot(snapshot) != nil {
		t.Fatalf("initial harness snapshot was rejected: %v", err)
	}
	if err := os.WriteFile(path, []byte("Project guidance v2"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateCloudAgentPolicySnapshot(snapshot); err == nil {
		t.Fatal("changed harness instructions must block continuation")
	}
}

func TestCloudAgentCanvasStateIncludesBoundedRelatedComponent(t *testing.T) {
	doc := map[string]any{
		"nodes": []map[string]any{
			{"id": "upstream", "type": "text", "title": "上游"},
			{"id": "focus", "type": "text", "title": "焦点"},
			{"id": "downstream", "type": "text", "title": "下游"},
			{"id": "unrelated", "type": "text", "title": "无关"},
		},
		"connections": []map[string]any{
			{"id": "e1", "fromNodeId": "upstream", "toNodeId": "focus"},
			{"id": "e2", "fromNodeId": "focus", "toNodeId": "downstream"},
		},
	}
	view, err := cloudAgentCanvasStateWithRelated(nil, "user", "canvas", doc, 0, []string{"focus"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	result := view.(map[string]any)
	selection := result["selection"].(map[string]any)
	if selection["relationMode"] != "all" || selection["truncated"] != false || selection["selectedNodes"] != 3.0 && selection["selectedNodes"] != 3 {
		t.Fatalf("unexpected related selection: %#v", selection)
	}
	ids := map[string]bool{}
	for _, raw := range result["nodes"].([]any) {
		ids[raw.(map[string]any)["id"].(string)] = true
	}
	if ids["focus"] == false || ids["upstream"] == false || ids["downstream"] == false || ids["unrelated"] {
		t.Fatalf("related component selected wrong nodes: %#v", ids)
	}
	if len(result["connections"].([]any)) != 2 {
		t.Fatalf("related component lost edges: %#v", result["connections"])
	}
}

func TestCloudAgentCanvasStateRelatedComponentIsBounded(t *testing.T) {
	nodes := make([]map[string]any, 0, cloudAgentRelatedNodeLimit+32)
	edges := make([]map[string]any, 0, cloudAgentRelatedNodeLimit+32)
	nodes = append(nodes, map[string]any{"id": "focus", "type": "text", "title": "焦点"})
	for index := 0; index < cloudAgentRelatedNodeLimit+32; index++ {
		id := fmt.Sprintf("child-%d", index)
		nodes = append(nodes, map[string]any{"id": id, "type": "text", "title": id})
		edges = append(edges, map[string]any{"id": fmt.Sprintf("edge-%d", index), "fromNodeId": "focus", "toNodeId": id})
	}
	view, err := cloudAgentCanvasStateWithRelated(nil, "user", "canvas", map[string]any{"nodes": nodes, "connections": edges}, 0, []string{"focus"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	result := view.(map[string]any)
	selection := result["selection"].(map[string]any)
	if selection["truncated"] != true || selection["selectedNodes"] != float64(cloudAgentRelatedNodeLimit) && selection["selectedNodes"] != cloudAgentRelatedNodeLimit {
		t.Fatalf("related component should be truncated at %d: %#v", cloudAgentRelatedNodeLimit, selection)
	}
	if len(result["nodes"].([]any)) != cloudAgentRelatedNodeLimit {
		t.Fatalf("related component returned too many nodes: %d", len(result["nodes"].([]any)))
	}
}
