package app

import (
	"encoding/json"
	"strings"
	"testing"

	"yingce/backend/internal/canvas/layout"
	"yingce/backend/internal/model"
)

// layoutFixture 造一张用于落位测试的画布：文本 / 图片 / 视频三类节点挤在同一个角落。
func layoutFixture(t *testing.T, nodes []map[string]any) (*Service, map[string]any) {
	t.Helper()
	s, db, _, _ := creationTestService(t)
	doc := map[string]any{"nodes": nodes, "connections": []any{}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.CanvasProject{ID: "layout-canvas", UserID: "user", PayloadJSON: string(raw)}).Error; err != nil {
		t.Fatal(err)
	}
	return s, doc
}

func layoutNode(id, nodeType string, x, y float64, metadata ...map[string]any) map[string]any {
	meta := map[string]any{"content": "内容-" + id}
	if len(metadata) > 0 {
		for key, value := range metadata[0] {
			meta[key] = value
		}
	}
	return map[string]any{
		"id": id, "type": nodeType, "title": "节点-" + id,
		"position": map[string]any{"x": x, "y": y},
		"width":    300.0, "height": 200.0,
		"metadata": meta,
	}
}

// canvas_arrange_nodes 按 4AI 口径整名移除：目录、运行时 schema、令牌注入表都不留痕迹。
// 节点整理由用户在画布上完成；模型不传坐标，服务端只负责新增节点落位。
func TestCloudAgentArrangeNodesRetired(t *testing.T) {
	tools, raw := platformToolSchema(t)
	if cloudAgentPlatformToolNames()["canvas_arrange_nodes"] {
		t.Fatal("canvas_arrange_nodes 仍在平台工具全集")
	}
	if _, exists := cloudAgentServerTokenArgKeys["canvas_arrange_nodes"]; exists {
		t.Fatal("canvas_arrange_nodes 仍在服务端令牌注入表")
	}
	for _, tool := range tools {
		function, _ := tool["function"].(map[string]any)
		if name, _ := function["name"].(string); name == "canvas_arrange_nodes" {
			t.Fatal("canvas_arrange_nodes 仍在生产工具 schema")
		}
	}
	if strings.Contains(string(raw), `"canvas_arrange_nodes"`) {
		t.Fatal("生产工具 schema 仍出现 canvas_arrange_nodes")
	}
}

// 已恢复（本轮移植）：TestCloudAgentAddedNodeWithoutCoordinatesLandsOrdered。
// 它断言"add_node 不带坐标时由服务端按泳道自动落位"，与 agentCanvasOp.X/Y 的指针语义
// 一起回到树里（不传坐标 ≠ 坐标 0）。Task 8 关闭 Agent 连线后，落位不再按同批连线推断
// 相对位置：模型要固定关系就显式给坐标，或声明引用字段由服务端派生连接。
func TestCloudAgentAddedNodeWithoutCoordinatesLandsOrdered(t *testing.T) {
	nodes := []map[string]any{
		layoutNode("text-1", "text", 0, 0),
		layoutNode("image-1", "image", 0, 400),
	}
	_, doc := layoutFixture(t, nodes)

	// 不带坐标：服务端按泳道落位，不能落在 (0,0) 与已有节点重叠。
	ops := []agentCanvasOp{
		{Type: "add_node", ID: "text-new", NodeType: "text", Title: stringPtr("新增文本")},
	}
	if _, err := applyCloudAgentCanvasPlan(doc, ops); err != nil {
		t.Fatal(err)
	}
	added := nodeByID(t, doc, "text-new")
	position := positionOf(t, added)
	if position.X == 0 && position.Y == 0 {
		t.Fatalf("新增节点落在原点：%+v", position)
	}
	if position.X == 0 && position.Y == 400 {
		t.Fatalf("新增节点与已有图片重叠：%+v", position)
	}

	// 显式坐标优先。
	x, y := 1234.0, 5678.0
	ops = []agentCanvasOp{{Type: "add_node", ID: "text-fixed", NodeType: "text", X: &x, Y: &y}}
	if _, err := applyCloudAgentCanvasPlan(doc, ops); err != nil {
		t.Fatal(err)
	}
	if got := positionOf(t, nodeByID(t, doc, "text-fixed")); got != (layout.Position{X: 1234, Y: 5678}) {
		t.Fatalf("显式坐标未被采用：%+v", got)
	}
}

func TestCloudAgentUpdateNodePositionPatch(t *testing.T) {
	nodes := []map[string]any{layoutNode("text-1", "text", 0, 0)}
	_, doc := layoutFixture(t, nodes)

	// 坐标已整体退出 Agent 写面：patch.x/y 不再落库，由服务端落位或用户手工调整。
	ops := []agentCanvasOp{{Type: "update_node", ID: "text-1", Patch: map[string]any{"x": 480.0, "y": 260.0}}}
	if _, err := applyCloudAgentCanvasPlan(doc, ops); err == nil {
		t.Fatal("Agent patch 不应再写入坐标")
	}
	if got := positionOf(t, nodeByID(t, doc, "text-1")); got != (layout.Position{X: 0, Y: 0}) {
		t.Fatalf("退役字段改变了节点位置：%+v", got)
	}

	ops = []agentCanvasOp{{Type: "update_node", ID: "text-1", Patch: map[string]any{"x": 1e9}}}
	if _, err := applyCloudAgentCanvasPlan(doc, ops); err == nil {
		t.Fatal("越界坐标应被拒绝")
	}
}

func nodeByID(t *testing.T, doc map[string]any, id string) map[string]any {
	t.Helper()
	for _, node := range creationMaps(doc["nodes"]) {
		if stringValue(node["id"]) == id {
			return node
		}
	}
	t.Fatalf("节点 %s 不存在", id)
	return nil
}

func positionOf(t *testing.T, node map[string]any) layout.Position {
	t.Helper()
	position, _ := node["position"].(map[string]any)
	x, _ := cloudAgentSafeNumber(position["x"])
	y, _ := cloudAgentSafeNumber(position["y"])
	xf, _ := x.(float64)
	yf, _ := y.(float64)
	return layout.Position{X: xf, Y: yf}
}

// mustRuntimePolicy 是从我们这边沿用下来的测试助手（原先定义在 cloud_agent_projection_test.go，
// 该文件随自研投影/正文治理一起本轮未移植），这里保留最小实现，供画布投影用例读取运行时策略。
func mustRuntimePolicy(t *testing.T, s *Service) RuntimePolicySetting {
	t.Helper()
	policy, err := s.RuntimePolicy()
	if err != nil {
		t.Fatal(err)
	}
	return policy
}
