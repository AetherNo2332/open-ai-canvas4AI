package app

import (
	"encoding/json"
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

func TestCloudAgentInternalSelectionPublicProjection(t *testing.T) {
	args := cloudAgentMediaArgs{
		Mode: "video", Prompt: "镜头", SelectionID: "signed-selection",
		ChannelID: "CHANNEL_000001", ChannelModelKey: "internal-model-key",
		Duration: 5, Size: "9:16", ReferenceNodeIDs: []string{},
		ImageParameters: `{"style":"natural"}`,
	}
	raw, err := cloudAgentMediaCallArguments(args)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"channelId", "channelModelKey", "logicalModelId", "channelModelId", "_selectionResolved"} {
		if _, exists := fields[key]; exists {
			t.Fatalf("public call exposes internal selection %s: %s", key, raw)
		}
	}
	request := agentTestRequest()
	request.PermissionMode = "auto"
	for _, tool := range compileCloudAgentTools(request) {
		fn := tool["function"].(map[string]any)
		if fn["name"] == "generate_media" {
			if err := validateCloudAgentToolArguments(fn["parameters"].(map[string]any), string(raw)); err != nil {
				t.Fatalf("server-projected call violates public contract: %v; %s", err, raw)
			}
			return
		}
	}
	t.Fatal("generate_media schema missing")
}

func TestCloudAgentInternalSelectionApprovalRoundTrip(t *testing.T) {
	s, db, args := agentMediaFixture(t)
	query, _ := json.Marshal(map[string]any{
		"mode": args.Mode, "referenceNodeIds": args.ReferenceNodeIDs,
		"size": args.Size, "durationSeconds": args.Duration, "videoGenerateAudio": *args.VideoGenerateAudio,
	})
	intent, queryArgs, err := s.cloudAgentModelIntentWithSpecs("user", "agent-canvas", string(query))
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := s.cloudAgentModelQuery("user", *intent, cloudAgentModelIntentSpecs(queryArgs), cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil || len(catalog.Models) != 1 {
		t.Fatalf("query failed: %+v %v", catalog, err)
	}
	// Copy the serialized public specs exactly as an Agent would. In particular,
	// durationSeconds must remain a JSON number and audio a JSON boolean.
	wireSpecs, err := json.Marshal(catalog.Models[0].EffectiveSpecs)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wireSpecs, &args); err != nil {
		t.Fatal(err)
	}
	args.SelectionID, args.ChannelID, args.ChannelModelKey = catalog.Models[0].SelectionID, "", ""
	run, state := agentMediaRun(t, s, args, "request_approval")
	// Exercise the public boundary with actual wire arguments, independently
	// of legacy domain fixture helpers.
	var fields map[string]any
	_ = json.Unmarshal([]byte(state.Calls[0].Function.Arguments), &fields)
	for _, key := range []string{"logicalModelId", "channelId", "channelModelKey"} {
		delete(fields, key)
	}
	raw, _ := json.Marshal(fields)
	state.Calls[0].Function.Arguments = string(raw)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if state.Approval == nil || state.Approval.Prepared == nil {
		t.Fatalf("missing prepared approval: events=%+v", state.Events)
	}
	public, err := s.CloudAgentRun("user", run.ID)
	if err != nil {
		t.Fatal(err)
	}
	publicJSON, _ := json.Marshal(public.Approval.Prepared)
	if strings.Contains(string(publicJSON), `"selection"`) || strings.Contains(string(publicJSON), `"input"`) {
		t.Fatalf("public approval exposes durable internal selection: %s", publicJSON)
	}
	for _, key := range []string{`"channelId"`, `"channelModelKey"`, `"logicalModelId"`, `"_selectionResolved"`} {
		if strings.Contains(state.Approval.Call.Function.Arguments, key) {
			t.Fatalf("approval call leaked %s: %s", key, state.Approval.Call.Function.Arguments)
		}
	}
	if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	_, state = agentMediaBatchState(t, s, run.ID)
	if state.MediaTaskID == "" {
		t.Fatalf("approved call did not create a task: events=%+v", state.Events)
	}
	task, err := s.repo.TaskForUser("user", state.MediaTaskID)
	if err != nil || task.Model != "seedance-test" {
		t.Fatalf("selected model changed: task=%+v err=%v", task, err)
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(task.InputJSON), &input); err != nil {
		t.Fatal(err)
	}
	config := input["config"].(map[string]any)
	if config["channelId"] != "channel" || config["channelModelKey"] != "seedance-test" {
		t.Fatalf("selected route changed: %+v", config)
	}
	var tasks int64
	if err := db.Model(task).Where("type = ?", "canvas_video").Count(&tasks).Error; err != nil || tasks != 1 {
		t.Fatalf("expected exactly one generation, got %d: %v", tasks, err)
	}
	orders, err := s.repo.BillingOrdersByTaskIDs("user", []string{task.ID})
	if err != nil || len(orders) != 1 || orders[task.ID].AmountMicrocredits != catalog.Models[0].Quote.AmountMicrocredits {
		t.Fatalf("query quote differs from actual reservation: orders=%+v quote=%+v err=%v", orders, catalog.Models[0].Quote, err)
	}
}

func TestCloudAgentInternalSelectionPreservesApprovedDefault(t *testing.T) {
	s, db, args := setupMultiRouteLogicalAgentFixture(t)
	run, state := agentMediaRun(t, s, args, "request_approval")
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if state.Approval == nil || state.Approval.Prepared == nil {
		t.Fatalf("missing logical default approval: events=%+v", state.Events)
	}
	pinned := state.Approval.Prepared.PinnedRoute
	if pinned == nil {
		t.Fatal("missing pinned logical route")
	}
	// The project default may change after approval preparation. The durable
	// selection and pinned route still describe the user's actual approval.
	if err := db.Model(&model.Project{}).Where("id = ?", "agent-default-project").Update("default_image_model", "channel::gpt-image-a").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	_, state = agentMediaBatchState(t, s, run.ID)
	if state.MediaTaskID == "" {
		t.Fatalf("approved default was not restored: events=%+v", state.Events)
	}
	task, err := s.repo.TaskForUser("user", state.MediaTaskID)
	if err != nil || task.LogicalModelID != pinned.LogicalModelID || task.RouteID != pinned.RouteID {
		t.Fatalf("approved default drifted: task=%+v err=%v", task, err)
	}
}

func TestCloudAgentInternalSelectionPreflightAcceptsPublicHandle(t *testing.T) {
	s, db := agentMediaBatchFixture(t)
	_, state := agentMediaBatchRun(t, s, agentMediaBatchArgs("v1"), 2)
	call := state.Calls[0]
	call.Function.Name = "canvas_preflight"
	var fields map[string]any
	if err := json.Unmarshal([]byte(call.Function.Arguments), &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"canary", "concurrency", "maxRetriesPerItem"} {
		delete(fields, key)
	}
	raw, _ := json.Marshal(fields)
	call.Function.Arguments = string(raw)
	if err := validateCloudAgentToolArguments(workflowTool(t, "canvas_preflight"), call.Function.Arguments); err != nil {
		t.Fatal(err)
	}
	var beforeTasks, beforeOrders int64
	if err := db.Model(&model.Task{}).Count(&beforeTasks).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&beforeOrders).Error; err != nil {
		t.Fatal(err)
	}
	result, err := cloudAgentHandleCanvasPreflight(s.repo, "user", &state, call, s)
	if err != nil {
		t.Fatal(err)
	}
	report := result.(map[string]any)
	if report["ok"] != true || report["estimatedCredits"] == nil {
		t.Fatalf("public selection handle lost preflight quote: %+v", report)
	}
	var afterTasks, afterOrders int64
	if err := db.Model(&model.Task{}).Count(&afterTasks).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&afterOrders).Error; err != nil {
		t.Fatal(err)
	}
	if afterTasks != beforeTasks || afterOrders != beforeOrders {
		t.Fatalf("preflight caused writes: tasks %d->%d orders %d->%d", beforeTasks, afterTasks, beforeOrders, afterOrders)
	}
}
