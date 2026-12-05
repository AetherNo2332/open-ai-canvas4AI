package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

func TestCanvasCompileExpandsNewRun(t *testing.T) {
	adapter := &canvasCommandAdapter{}
	for _, command := range []string{
		"new video --run 雨夜",
		"new video 雨夜 --run",
		"new --run video 雨夜",
	} {
		steps, err := adapter.Compile(command)
		if err != nil {
			t.Fatalf("%q: %v", command, err)
		}
		if len(steps) != 2 || steps[0].Name != "new" || steps[1].Name != "run" {
			t.Fatalf("%q expanded to %#v", command, steps)
		}
		if steps[1].Connector != "&&" || !steps[1].BindPrev || len(steps[1].Args) != 1 || steps[1].Args[0] != "@new" {
			t.Fatalf("%q run op is not bound to the new op: %#v", command, steps[1])
		}
	}
	// --run 是无值开关，不进标题。
	_, _, nodeType, title, _, err := canvasCommandNewArgs([]string{"video", "--run", "雨夜"})
	if err != nil || nodeType != "video" || title != "雨夜" {
		t.Fatalf("--run leaked into title: type=%q title=%q err=%v", nodeType, title, err)
	}
}

func TestCanvasNewRunApprovalBindsRealNodeID(t *testing.T) {
	s, db := canvasNewRunFixture(t)
	call := canvasNewRunCall(t, `new video --run 雨夜 --prompt 雨夜街角\n`)
	run, state := canvasNewRunStart(t, s, call, "request_approval", 2)

	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.CloudAgentRun("user", run.ID)
	if err != nil || waiting.Status != "waiting_approval" || waiting.Approval == nil {
		t.Fatalf("new --run should wait for one approval: status=%v err=%v", waiting.Status, err)
	}
	if len(waiting.Approval.Preview.Items) != 2 {
		t.Fatalf("new --run must produce two approval cards: %#v", waiting.Approval.Preview.Items)
	}
	newItem, runItem := waiting.Approval.Preview.Items[0], waiting.Approval.Preview.Items[1]
	if newItem.Operation != "new" || newItem.NodeID == "" {
		t.Fatalf("new card lost its node id: %#v", newItem)
	}
	if runItem.Summary != "提交生成式任务" || !strings.Contains(strings.Join(runItem.Details, "；"), "条目：1") {
		t.Fatalf("generate card lost count/model/quote details: %#v", runItem)
	}
	for _, item := range waiting.Approval.Preview.Items {
		if err := s.DecideCloudAgentOpApproval("user", run.ID, waiting.Approval.ID, item.OpID, "approve", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DecideCloudAgentApproval("user", run.ID, waiting.Approval.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	_, approved := agentMediaBatchState(t, s, run.ID)
	if _, err := s.PiToolAdvance("user", run.ID, "worker-a", approved.PiToolBatchTaskID, approved.Calls[0].ID); err != nil {
		t.Fatal(err)
	}
	_, executed := agentMediaBatchState(t, s, run.ID)
	if executed.MediaBatch == nil || len(executed.MediaBatch.Items) != 1 {
		t.Fatalf("new --run did not open a batch: %#v", executed.MediaBatch)
	}
	gotID := executed.MediaBatch.Items[0].NodeID
	if gotID != newItem.NodeID {
		t.Fatalf("approval nodeID %q != executed nodeID %q", newItem.NodeID, gotID)
	}
	if _, _, _, err := s.repo.CanvasDocumentMap("user", "agent-canvas"); err != nil {
		t.Fatal(err)
	}
	node := agentCanvasNode(t, s, gotID)
	if stringValue(node["type"]) != "video" || stringValue(node["title"]) != "雨夜" {
		t.Fatalf("new node not created as approved: %#v", node)
	}
	for step := 0; step < 2; step++ {
		if _, err := s.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
			t.Fatal(err)
		}
	}
	var tasks int64
	db.Model(&model.Task{}).Where("type = ?", "canvas_video").Count(&tasks)
	if tasks != 1 {
		t.Fatalf("new --run should submit exactly one task, got %d", tasks)
	}
	var task model.Task
	if err := db.First(&task, "type = ?", "canvas_video").Error; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(task.InputJSON, "雨夜街角") {
		t.Fatalf("task lost the new node prompt: %s", task.InputJSON)
	}
}

func TestCanvasRunAutoModeSubmitsWithoutApproval(t *testing.T) {
	s, db, hash := canvasRunFixture(t)
	call := canvasRunCall(t, "run ./submap-1/video-1/", hash)
	run, state := canvasRunStart(t, s, call, 2)
	req := state.Request
	req.PermissionMode = "auto"
	state.Request = req
	if err := s.repo.MutateCloudAgent("user", run.ID, run.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		return cloudAgentSave(current, &state)
	}); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	latest, decoded := agentMediaBatchState(t, s, run.ID)
	if latest.Status == "waiting_approval" || decoded.MediaBatch == nil {
		t.Fatalf("auto run should submit directly: status=%s batch=%#v", latest.Status, decoded.MediaBatch)
	}
	for step := 0; step < 2; step++ {
		if _, err := s.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
			t.Fatal(err)
		}
	}
	var tasks int64
	db.Model(&model.Task{}).Where("type = ?", "canvas_video").Count(&tasks)
	if tasks != 1 {
		t.Fatalf("auto run submitted %d tasks, want 1", tasks)
	}
}

func TestGenerateMediaBatchToolRetired(t *testing.T) {
	names := CloudAgentSupportedToolNames()
	for _, name := range names {
		if name == "generate_media_batch" {
			t.Fatal("generate_media_batch is still advertised")
		}
	}
	found := false
	for _, name := range names {
		if name == "media_batch_control" {
			found = true
		}
	}
	if !found {
		t.Fatal("media_batch_control must stay available for canary control")
	}
	if active, dropped := cloudAgentPresetDropRetiredTools([]string{"generate_media_batch", "canvas"}); len(active) != 1 || active[0] != "canvas" || len(dropped) != 1 {
		t.Fatalf("retired batch tool must be dropped silently: active=%v dropped=%v", active, dropped)
	}
}

func canvasNewRunFixture(t *testing.T) (*Service, *gorm.DB) {
	t.Helper()
	s, db, _ := agentMediaFixture(t)
	// new --run 没有创建期的模型参数，报价走画布项目的默认视频模型。
	if err := db.Create(&model.Project{ID: "new-run-project", UserID: "user", Name: "new-run", DefaultVideoModel: "channel::seedance-test"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.CanvasProject{}).Where("id = ?", "agent-canvas").Update("project_id", "new-run-project").Error; err != nil {
		t.Fatal(err)
	}
	s.mediaBatchMu.Lock()
	s.mediaBatchClosed = true
	s.mediaBatchMu.Unlock()
	return s, db
}

func canvasNewRunCall(t *testing.T, command string) cloudAgentCall {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"command": command})
	if err != nil {
		t.Fatal(err)
	}
	call := cloudAgentCall{ID: "new-run-call"}
	call.Function.Name, call.Function.Arguments = "canvas", string(raw)
	return call
}

func canvasNewRunStart(t *testing.T, s *Service, call cloudAgentCall, permission string, maxGenerations int) (*model.CloudAgentExecution, cloudAgentRuntime) {
	t.Helper()
	req := agentTestRequest()
	req.PermissionMode = permission
	req.Budget.MaxGenerationTasks = maxGenerations
	req.Budget.MaxVideoSeconds = 60
	root, err := s.CreateCloudAgentRun("user", req, "")
	if err != nil {
		t.Fatal(err)
	}
	run, decoded := startPiAgentFirstStep(t, s, root.ID)
	state := *decoded
	agentMediaReadCanvas(t, s, &state)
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

func TestCanvasRunCanaryWaitsForContinue(t *testing.T) {
	s, db, hash := canvasRunFixture(t)
	call := canvasRunCall(t, "run ./submap-1/video-1/ ./submap-2/video-1/ --canary", hash)
	run, state := canvasRunStart(t, s, call, 4)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.CloudAgentRun("user", run.ID)
	if err != nil || waiting.Approval == nil {
		t.Fatalf("canary run should request approval: %v", err)
	}
	for _, item := range waiting.Approval.Preview.Items {
		if err := s.DecideCloudAgentOpApproval("user", run.ID, waiting.Approval.ID, item.OpID, "approve", ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.DecideCloudAgentApproval("user", run.ID, waiting.Approval.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	_, approved := agentMediaBatchState(t, s, run.ID)
	if _, err := s.PiToolAdvance("user", run.ID, "worker-a", approved.PiToolBatchTaskID, approved.Calls[0].ID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.stepCloudAgentMediaBatch(ctx, "user", run.ID); err != nil {
		t.Fatal(err)
	}
	_, submitted := agentMediaBatchState(t, s, run.ID)
	if submitted.MediaBatch.Items[0].Status != cloudAgentMediaBatchItemSubmitted || submitted.MediaBatch.Items[1].Status != cloudAgentMediaBatchItemPending {
		t.Fatalf("canary must submit only the first item: %+v", submitted.MediaBatch.Items)
	}
	firstTask := submitted.MediaBatch.Items[0].taskID()
	if err := db.Model(&model.Task{}).Where("id = ?", firstTask).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": `{"mode":"video","video":{"storageKey":"resource:canary-out"}}`}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Resource{ID: "canary-out", UserID: "user", Kind: "video", Status: model.ResourceStatusReady, MimeType: "video/mp4", Width: 720, Height: 1280}).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.stepCloudAgentMediaBatch(ctx, "user", run.ID); err != nil {
		t.Fatal(err)
	}
	latestRun, canaryDone := agentMediaBatchState(t, s, run.ID)
	for step := 0; step < 4 && canaryDone.MediaBatch.Phase != cloudAgentMediaBatchPhaseCanaryDone; step++ {
		if _, err := s.stepCloudAgentMediaBatch(ctx, "user", run.ID); err != nil {
			t.Fatal(err)
		}
		latestRun, canaryDone = agentMediaBatchState(t, s, run.ID)
	}
	if canaryDone.MediaBatch.Phase != cloudAgentMediaBatchPhaseCanaryDone || canaryDone.MediaBatch.Items[1].Status != cloudAgentMediaBatchItemPending {
		t.Fatalf("canary should pause the rest after the first result: phase=%s items=%+v", canaryDone.MediaBatch.Phase, canaryDone.MediaBatch.Items)
	}
	control := piAgentTestCall("continue-batch", "media_batch_control", `{"action":"continue"}`)
	// media_batch_control 是已下发的真实调用；测试直接推进时补进本轮调用列表。
	canaryDone.Calls = append(canaryDone.Calls, control)
	canaryDone.CallIndex = len(canaryDone.Calls) - 1
	if err := s.advanceCloudAgentMediaBatchControl(latestRun, &canaryDone, control); err != nil {
		t.Fatal(err)
	}
	for step := 0; step < 2; step++ {
		if _, err := s.stepCloudAgentMediaBatch(ctx, "user", run.ID); err != nil {
			t.Fatal(err)
		}
	}
	_, continued := agentMediaBatchState(t, s, run.ID)
	if continued.MediaBatch.Items[1].Status != cloudAgentMediaBatchItemSubmitted {
		t.Fatalf("continue must release the remaining item: %+v", continued.MediaBatch.Items[1])
	}
}
