package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// agentHiddenPatchKeys 与 capability.AgentFieldExclusions 对齐：这些键曾经同时
// 出现在工具 schema、节点能力卡、字段文件和 new 回执里，现已从 Agent 面整体退役。
var agentHiddenPatchKeys = []string{
	"x", "y", "width", "height", "manualSize", "locked", "fontSize",
	"model", "size", "imageBatchExpanded", "richText",
}

func TestAgentSurfaceExclusionsStayOutOfToolContract(t *testing.T) {
	req := agentTestRequest()
	req.PermissionMode = "auto"
	req.ContextScope = []string{"canvas"}
	req.Budget.MaxGenerationTasks = 1
	tools := cloudAgentTools(req)
	raw, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	var patch, opProperties map[string]any
	for _, tool := range decoded {
		function, _ := tool["function"].(map[string]any)
		if function["name"] != "canvas_apply_ops" {
			continue
		}
		parameters, _ := function["parameters"].(map[string]any)
		ops, _ := parameters["properties"].(map[string]any)["ops"].(map[string]any)
		items, _ := ops["items"].(map[string]any)
		opProperties, _ = items["properties"].(map[string]any)
		patch, _ = opProperties["patch"].(map[string]any)["properties"].(map[string]any)
	}
	if patch == nil {
		t.Fatal("canvas_apply_ops.patch.properties 缺失")
	}
	for _, key := range agentHiddenPatchKeys {
		if _, exists := patch[key]; exists {
			t.Errorf("工具 schema 仍暴露退役字段 %s", key)
		}
	}
	// 第二条坐标通路：ops 顶层的 x/y 曾直接写节点位置，已从合同删除。
	for _, key := range []string{"x", "y"} {
		if _, exists := opProperties[key]; exists {
			t.Errorf("canvas_apply_ops 的 ops 顶层仍暴露坐标 %s", key)
		}
	}

	nodes, _ := cloudAgentNodeTypes()["nodes"].([]map[string]any)
	if len(nodes) == 0 {
		t.Fatal("canvas_list_node_types 没有节点条目")
	}
	for _, item := range nodes {
		if _, exists := item["defaultSize"]; exists {
			t.Errorf("节点类型 %v 仍回显 defaultSize", item["type"])
		}
		fields, _ := item["updateFields"].(map[string]any)
		for _, key := range agentHiddenPatchKeys {
			if _, exists := fields[key]; exists {
				t.Errorf("节点类型 %v 的 updateFields 仍暴露 %s", item["type"], key)
			}
		}
	}

	harnessDir := filepath.Dir(agentToolSchemaArtifactPath(t))
	for _, name := range []string{"TOOL_SCHEMA.json", "SYSTEM_POLICY.md", "TOOL_DESCRIPTIONS.md"} {
		body, err := os.ReadFile(filepath.Join(harnessDir, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, banned := range []string{
			"patch.x/y",
			"update_node 的 `x`/`y`",
			"add_node 只填 nodeType、title/content/x/y",
			"单个节点用 update_node 的 x/y",
		} {
			if strings.Contains(string(body), banned) {
				t.Errorf("%s 仍含坐标写教令 %q", name, banned)
			}
		}
	}
}

func TestAgentSurfaceFieldIndexHidesVisualFields(t *testing.T) {
	descriptor, ok := canvasCapabilityRegistry.AgentResolve("image")
	if !ok {
		t.Fatal("image 未注册为 Agent 可见类型")
	}
	node := map[string]any{
		"id": "image-1", "type": "image", "title": "首帧",
		"position": map[string]any{"x": 10.0, "y": 20.0},
		"width":    720.0, "height": 405.0,
		"metadata": map[string]any{
			"manualSize": true, "fontSize": 14.0, "locked": true,
			"model": "seedream", "size": "1:1",
			"composerContent": "提示词", "prompt": "提示词",
		},
	}
	entry := canvasShellNode{ID: "image-1", Node: node, Descriptor: descriptor, Known: true}
	for _, file := range canvasShellFieldIndex(entry) {
		switch file.Name {
		case "x.num", "y.num", "width.num", "height.num", "manualSize.bool", "fontSize.num", "locked.bool", "model.txt", "size.txt":
			t.Errorf("字段文件索引仍暴露 %s", file.Name)
		}
	}
	if _, ok := descriptor.PatchFields["generationSpec"]; !ok {
		t.Fatal("generationSpec 声明路径被误伤")
	}
	for _, key := range descriptor.DetailFields {
		if key == "composerContent" || key == "prompt" || key == "fontSize" || key == "locked" {
			t.Errorf("image 的 DetailFields 仍残留退役字段 %s", key)
		}
	}
}

func TestAgentSurfaceKeepsServerGeometry(t *testing.T) {
	// Agent 视图收窄不能改动原始声明：前端保存、服务端落位和读账本仍需要几何。
	descriptor, ok := canvasCapabilityRegistry.Resolve("image")
	if !ok {
		t.Fatal("image 未注册")
	}
	if descriptor.DefaultWidth <= 0 || descriptor.DefaultHeight <= 0 {
		t.Fatal("服务端落位尺寸被误删")
	}
	for _, key := range []string{"x", "y", "width", "height", "manualSize", "locked", "fontSize", "model", "size"} {
		if _, exists := descriptor.PatchFields[key]; !exists {
			t.Errorf("原始 PatchFields 丢失 %s", key)
		}
	}
}
