package app

import (
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// agentMediaBatchFixture 在媒体测试画布上加两个视频占位节点，各自连一张已就绪的参考图。
func agentMediaBatchFixture(t *testing.T, extraNodes ...map[string]any) (*Service, *gorm.DB) {
	t.Helper()
	s, db, _ := agentMediaFixture(t)
	// 执行器由测试逐步推进，避免后台 goroutine 与断言抢同一份检查点。
	s.mediaBatchMu.Lock()
	s.mediaBatchClosed = true
	s.mediaBatchMu.Unlock()
	_, _, doc, err := s.repo.CanvasDocumentMap("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	video, _ := cloudAgentNodeCapabilityForType("video")
	nodes := creationMaps(doc["nodes"])
	nodes = append(nodes,
		map[string]any{"id": "v1", "type": "video", "title": "S01 视频", "position": map[string]any{"x": 900, "y": 10}, "width": 400, "height": 225, "metadata": video.Metadata("英雄在雨夜转身")},
		map[string]any{"id": "v2", "type": "video", "title": "S02 视频", "position": map[string]any{"x": 900, "y": 300}, "width": 400, "height": 225, "metadata": video.Metadata("叮当猫飞过屋顶")},
	)
	nodes = append(nodes, extraNodes...)
	for _, pair := range [][2]string{{"v1", "hero"}, {"v2", "cat"}} {
		for _, node := range nodes {
			if stringValue(node["id"]) == pair[0] {
				node["metadata"].(map[string]any)["referenceNodeIds"] = []string{pair[1]}
			}
		}
	}
	doc["nodes"] = nodes
	doc["connections"] = []any{
		map[string]any{"id": "e1", "fromNodeId": "hero", "toNodeId": "v1"},
		map[string]any{"id": "e2", "fromNodeId": "cat", "toNodeId": "v2"},
	}
	canvas, err := s.repo.CanvasProjectForUser("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.repo.UpsertCanvasDocument(canvas, doc); err != nil {
		t.Fatal(err)
	}
	return s, db
}

func agentMediaBatchRun(t *testing.T, s *Service, args map[string]any, maxGenerations int) (*model.CloudAgentExecution, cloudAgentRuntime) {
	t.Helper()
	req := agentTestRequest()
	req.PermissionMode = "auto"
	req.Budget.MaxGenerationTasks = maxGenerations
	req.Budget.MaxVideoSeconds = 60
	root, err := s.CreateCloudAgentRun("user", req, "")
	if err != nil {
		t.Fatal(err)
	}
	run, decoded := startPiAgentFirstStep(t, s, root.ID)
	state := *decoded
	agentMediaReadCanvas(t, s, &state)
	raw, _ := json.Marshal(args)
	var fixture cloudAgentMediaBatchArgs
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.SelectionID == "" && fixture.ChannelID != "" {
		selection := cloudAgentMediaArgs{ChannelID: fixture.ChannelID, ChannelModelKey: fixture.ChannelModelKey}
		if err := s.bindCloudAgentInternalSelection("user", &selection); err != nil {
			t.Fatal(err)
		}
		fixture.SelectionID = selection.SelectionID
	}
	raw, err = cloudAgentMediaBatchCallArguments(fixture)
	if err != nil {
		t.Fatal(err)
	}
	call := cloudAgentCall{ID: "batch-call"}
	call.Function.Name, call.Function.Arguments = "canvas_preflight", string(raw)
	state.ActiveTaskID = ""
	state.Step = 1
	state.Calls = []cloudAgentCall{call}
	state.PiToolBatchTaskID = state.LastStepTaskID
	state.Canonical.Messages = append(state.Canonical.Messages, map[string]any{"role": "assistant", "content": "", "tool_calls": state.Calls})
	if err = s.repo.MutateCloudAgent("user", run.ID, run.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		return cloudAgentSave(current, &state)
	}); err != nil {
		t.Fatal(err)
	}
	run, _ = s.repo.CloudAgent("user", run.ID)
	state, _ = cloudAgentDecode(run)
	return run, state
}

func agentMediaBatchArgs(items ...string) map[string]any {
	entries := []map[string]any{}
	for _, id := range items {
		entries = append(entries, map[string]any{"nodeId": id})
	}
	return map[string]any{"mode": "video", "channelId": "channel", "channelModelKey": "seedance-test", "durationSeconds": 12, "size": "9:16", "videoGenerateAudio": true, "concurrency": 2, "maxRetriesPerItem": 0, "items": entries}
}

func agentMediaBatchState(t *testing.T, s *Service, runID string) (*model.CloudAgentExecution, cloudAgentRuntime) {
	t.Helper()
	run, err := s.repo.CloudAgent("user", runID)
	if err != nil {
		t.Fatal(err)
	}
	state, err := cloudAgentDecode(run)
	if err != nil {
		t.Fatal(err)
	}
	return run, state
}

func agentCanvasNode(t *testing.T, s *Service, id string) map[string]any {
	t.Helper()
	_, _, doc, err := s.repo.CanvasDocumentMap("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	return agentBatchNodeByID(creationMaps(doc["nodes"]), id)
}

func TestCloudAgentPreflightReportsMissingPromptAndBlockedNodes(t *testing.T) {
	s, _ := agentMediaBatchFixture(t, map[string]any{"id": "empty", "type": "video", "title": "空提示词", "position": map[string]any{"x": 1400, "y": 300}, "metadata": map[string]any{"status": "idle"}})
	_, state := agentMediaBatchRun(t, s, agentMediaBatchArgs("v1"), 4)
	call := cloudAgentCall{ID: "preflight"}
	raw, _ := json.Marshal(map[string]any{"mode": "video", "items": []map[string]any{{"nodeId": "v1"}, {"nodeId": "empty"}}})
	call.Function.Name, call.Function.Arguments = "canvas_preflight", string(raw)
	result, err := cloudAgentHandleCanvasPreflight(s.repo, "user", &state, call, s)
	if err != nil {
		t.Fatal(err)
	}
	report := result.(map[string]any)
	if report["failed"] != 1 || report["ok"] != false {
		t.Fatalf("preflight should fail only the empty node: %#v", report)
	}
	if !strings.Contains(stringValue(report["summary"]), "1 失败") {
		t.Fatalf("summary should count failures: %v", report["summary"])
	}
}

func TestCloudAgentBuildBoardCreatesGroupedPlaceholdersAndBindings(t *testing.T) {
	s, _, _ := agentMediaFixture(t)
	rows := []any{
		map[string]any{"id": "r1", "durationSeconds": float64(4), "imageGenerationPrompt": "雪夜院门", "videoMotionPrompt": "门缓缓推开"},
		map[string]any{"id": "r2", "durationSeconds": float64(4), "plotDescription": "老者磨墨"},
		map[string]any{"id": "r3", "durationSeconds": float64(4), "imageGenerationPrompt": "书童打盹", "videoMotionPrompt": "灯火摇曳"},
	}
	doc := map[string]any{"nodes": []any{
		map[string]any{"id": "sb", "type": "script", "title": "古装测试", "position": map[string]any{"x": 0, "y": 0}, "width": 920, "height": 360, "metadata": map[string]any{"status": "idle", "workflowKind": "script", "storyboard": map[string]any{"rows": rows, "visibleColumns": []any{}, "referenceNodeIds": []any{}}}},
	}, "connections": []any{}}
	canvas, err := s.repo.CanvasProjectForUser("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.repo.UpsertCanvasDocument(canvas, doc); err != nil {
		t.Fatal(err)
	}
	_, _, current, _ := s.repo.CanvasDocumentMap("user", "agent-canvas")
	args := map[string]any{
		"snapshotHash": cloudAgentCanvasHash(current), "storyboardNodeId": "sb", "overview": "# 目标\n三镜头试片",
		"assets": []map[string]any{{"id": "a-old", "category": "character", "title": "老者", "prompt": "白发老者", "rowIds": []string{"r2"}}},
		"acts":   []map[string]any{{"label": "第一幕", "rowIds": []string{"r1", "r2"}}},
	}
	encoded, _ := json.Marshal(args)
	call := cloudAgentCall{ID: "board-call"}
	call.Function.Name, call.Function.Arguments = "canvas_build_board", string(encoded)
	policy, err := s.RuntimePolicy()
	if err != nil {
		t.Fatal(err)
	}
	result, err := applyCloudAgentBuildBoard(s.repo, "user", "agent-canvas", call, policy)
	if err != nil {
		t.Fatal(err)
	}
	counts := result.(map[string]any)["counts"].(map[string]int)
	if counts["keyframes"] != 3 || counts["videos"] != 3 || counts["assets"] != 1 || counts["overview"] != 1 {
		t.Fatalf("board did not create every placeholder: %#v", counts)
	}
	_, _, after, _ := s.repo.CanvasDocumentMap("user", "agent-canvas")
	nodes := creationMaps(after["nodes"])
	framed := 0
	for _, node := range nodes {
		if stringValue(node["parentId"]) != "" {
			framed++
		}
	}
	if framed < 5 {
		t.Fatalf("act and asset placeholders should live in frames, got %d children", framed)
	}
	storyboard := agentBatchNodeByID(nodes, "sb")
	table := storyboard["metadata"].(map[string]any)["storyboard"].(map[string]any)
	for _, row := range creationMaps(table["rows"]) {
		if stringValue(row["imageNodeId"]) == "" || stringValue(row["videoNodeId"]) == "" {
			t.Fatalf("row outputs not bound: %#v", row)
		}
	}
	// 第二次调用只补缺失内容，不重复建节点。
	args["snapshotHash"] = cloudAgentCanvasHash(after)
	encoded, _ = json.Marshal(args)
	call.Function.Arguments = string(encoded)
	again, err := applyCloudAgentBuildBoard(s.repo, "user", "agent-canvas", call, policy)
	if err != nil {
		t.Fatal(err)
	}
	if summary := stringValue(again.(map[string]any)["summary"]); !strings.Contains(summary, "没有新增") {
		t.Fatalf("rebuilding an existing board must be a no-op: %s", summary)
	}
}

func agentBatchNodeByID(nodes []map[string]any, id string) map[string]any {
	if index := cloudAgentNodeIndex(nodes, id); index >= 0 {
		return nodes[index]
	}
	return nil
}
func agentBatchToolMessage(state *cloudAgentRuntime, id string) (string, bool) {
	for _, message := range state.Canonical.Messages {
		if stringField(message, "role") == "tool" && stringField(message, "tool_call_id") == id {
			return stringField(message, "content"), true
		}
	}
	return "", false
}
