package app

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"yingce/backend/internal/canvas/commands"
	cp "yingce/backend/internal/creationplatform"
	"yingce/backend/internal/identity"
	"yingce/backend/internal/model"
	tasks "yingce/backend/internal/task/canvasbinding"
)

func TestCreateTaskIdempotentReplayConflictAndNoKey(t *testing.T) {
	f := newPlatformImageFixture(t)
	newReq := func(prompt string) CreateTaskRequest {
		return CreateTaskRequest{
			Type:   "canvas_image",
			Prompt: prompt,
			Input: map[string]any{
				"mode":   "image",
				"prompt": prompt,
				"config": map[string]any{"channelId": f.channelID, "model": f.modelKey, "size": "1024x1024"},
			},
		}
	}

	req := newReq("日出海面")
	req.IdempotencyKey = "task-idem-1"
	first, err := f.svc.CreateTask("user-a", req)
	if err != nil {
		t.Fatalf("first CreateTask: %v", err)
	}
	replay, err := f.svc.CreateTask("user-a", req)
	if err != nil {
		t.Fatalf("replay CreateTask: %v", err)
	}
	if replay.ID != first.ID {
		t.Fatalf("replay task ID = %q, want %q", replay.ID, first.ID)
	}
	if got := platformCount(t, f.db, &model.Task{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("tasks = %d, want 1", got)
	}
	if got := platformCount(t, f.db, &model.BillingOrder{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("billing orders = %d, want 1", got)
	}

	// 同键改内容返回冲突，不产生新任务或冻结。
	changed := newReq("雪山日落")
	changed.IdempotencyKey = "task-idem-1"
	if _, err := f.svc.CreateTask("user-a", changed); platformErrorCode(err) != cp.CodeIdempotencyConflict {
		t.Fatalf("changed payload error = %v, want idempotency_conflict", err)
	}
	if got := platformCount(t, f.db, &model.Task{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("conflict created extra task: %d", got)
	}

	// metadata.clientOperationId 同样生效并回显到 Task.ClientOperationID。
	metaReq := newReq("森林晨雾")
	metaReq.Input["metadata"] = map[string]any{"clientOperationId": "op-meta-1", "nodeId": "node-1"}
	metaFirst, err := f.svc.CreateTask("user-a", metaReq)
	if err != nil {
		t.Fatalf("metadata clientOperationId CreateTask: %v", err)
	}
	if metaFirst.ClientOperationID != "op-meta-1" {
		t.Fatalf("ClientOperationID = %q, want op-meta-1", metaFirst.ClientOperationID)
	}
	metaReplay, err := f.svc.CreateTask("user-a", metaReq)
	if err != nil || metaReplay.ID != metaFirst.ID {
		t.Fatalf("metadata replay = %+v %v, want %s", metaReplay, err, metaFirst.ID)
	}

	// 不同用户同键互不影响。
	otherUser, err := f.svc.CreateTask("user-b", req)
	if err != nil || otherUser.ID == first.ID {
		t.Fatalf("user-b CreateTask = %+v %v", otherUser, err)
	}

	// 无幂等键保持“主动再生成”每次新建语义。
	plainA, err := f.svc.CreateTask("user-a", newReq("再生成"))
	if err != nil {
		t.Fatal(err)
	}
	plainB, err := f.svc.CreateTask("user-a", newReq("再生成"))
	if err != nil || plainA.ID == plainB.ID {
		t.Fatalf("plain CreateTask must create distinct tasks: %s vs %s (%v)", plainA.ID, plainB.ID, err)
	}

	// 超长幂等键被拒绝。
	tooLong := newReq("超长键")
	tooLong.IdempotencyKey = strings.Repeat("x", 161)
	if _, err := f.svc.CreateTask("user-a", tooLong); platformErrorCode(err) != cp.CodeInvalidRequest {
		t.Fatalf("oversized key error = %v, want invalid_request", err)
	}
}

func TestCreateTaskConcurrentIdempotency(t *testing.T) {
	f := newPlatformImageFixture(t)
	actor := &model.User{ID: "admin", Role: model.UserRoleAdmin}
	policy, err := f.svc.RuntimePolicy()
	if err != nil {
		t.Fatal(err)
	}
	policy.Task.ActiveTaskLimit = 1
	if _, err := f.svc.UpdateRuntimePolicySetting(actor, policy); err != nil {
		t.Fatal(err)
	}
	req := CreateTaskRequest{
		Type:           "canvas_image",
		Prompt:         "并发幂等",
		IdempotencyKey: "concurrent-task-key",
		Input: map[string]any{
			"mode":   "image",
			"prompt": "并发幂等",
			"config": map[string]any{"channelId": f.channelID, "model": f.modelKey, "size": "1024x1024"},
		},
	}
	const workers = 10
	ids := make([]string, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			task, err := f.svc.CreateTask("user-a", req)
			if task != nil {
				ids[idx] = task.ID
			}
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range ids {
		if errs[i] != nil {
			t.Fatalf("worker %d err = %v", i, errs[i])
		}
		if ids[i] != ids[0] || ids[i] == "" {
			t.Fatalf("worker %d task ID = %q, want %q", i, ids[i], ids[0])
		}
	}
	if got := platformCount(t, f.db, &model.Task{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("tasks = %d, want 1", got)
	}
	if got := platformCount(t, f.db, &model.BillingOrder{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("orders = %d, want 1", got)
	}
}

func TestWorkbenchUnbatchedIdempotencyKeyReplaysAndConflicts(t *testing.T) {
	f := workbenchPlatformFixture(t)
	req := workbenchImageRequest(f, "", 0, 1)
	req.Batch = nil
	req.IdempotencyKey = "wb-single-1"

	first, err := f.svc.CreateWorkbenchTask("user-a", req, "", "")
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.svc.CreateWorkbenchTask("user-a", req, "", "")
	if err != nil || replay.ID != first.ID {
		t.Fatalf("workbench unbatched replay = %+v %v, want %s", replay, err, first.ID)
	}
	if got := platformCount(t, f.db, &model.Task{}, "user_id = ?", "user-a"); got != 1 {
		t.Fatalf("tasks = %d, want 1", got)
	}
	changed := req
	changed.Prompt = "换一个提示词"
	if _, err := f.svc.CreateWorkbenchTask("user-a", changed, "", ""); platformErrorCode(err) != cp.CodeIdempotencyConflict {
		t.Fatalf("changed workbench payload error = %v, want idempotency_conflict", err)
	}
}

func TestPlatformVideoFirstFrameMetadataPropagated(t *testing.T) {
	f := newPlatformImageFixture(t)
	videoProfile := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceMiniMaxVideo), "MiniMax-H3")
	videoProfile.Video.Operations = []string{"text_to_video", "image_to_video", "reference_to_video"}
	videoProfile.Video.References.MaxImages = 2
	videoProfile.Video.Resolutions = []string{"480P"}
	videoProfile.Video.DefaultResolution = "480P"
	capabilityJSON := mustEncodeModelCapabilityConfig(t, videoProfile)
	for _, row := range []any{
		&model.ChannelModel{
			ID: "platform-video-cm", ChannelID: f.channelID, ModelKey: "MiniMax-H3", ProviderModelKey: "MiniMax-H3",
			Capability: "video", Protocol: model.ChannelInterfaceMiniMaxVideo, CapabilityConfigJSON: capabilityJSON,
			BillingMode: "fixed_request", UnitPriceMicrocredits: 200_000, PriceConfigured: true, Enabled: true,
		},
		&model.ChannelModelPriceTier{
			ID: "platform-video-tier", ChannelModelID: "platform-video-cm", SelectorKey: "{}", SelectorJSON: "{}",
			BillingMode: "fixed_request", UnitPriceMicrocredits: 200_000, PriceConfigured: true, Enabled: true,
		},
	} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}

	req := cp.GenerationRequest{
		ContractVersion: cp.ContractVersion,
		Capability:      cp.CapabilityVideo,
		Model:           cp.ModelSelection{ChannelID: f.channelID, ModelKey: "MiniMax-H3"},
		Prompt:          "镜头缓缓推进",
		Parameters:      map[string]any{"vquality": "480P", "size": "16:9", "videoSeconds": 6},
		References:      []cp.ReferenceResource{{ResourceID: "ref-a", Kind: "image", Role: "first_frame"}},
		Business:        cp.BusinessRef{Application: "drama", ProjectID: "p-1", ObjectType: "shot", ObjectID: "s-1", OperationID: "op-1"},
		IdempotencyKey:  "video-frame-1",
	}
	taskReq, err := f.svc.CreationPlatform().(*creationPlatform).platformTaskRequest("user-a", req)
	if err != nil {
		t.Fatal(err)
	}
	if taskReq.Operation != "" {
		t.Fatalf("taskReq.Operation = %q, want empty for model default", taskReq.Operation)
	}
	metadata, _ := taskReq.Input["metadata"].(map[string]any)
	if metadata["videoEditOperation"] != "image_to_video" || metadata["videoStartFrameNodeId"] != "ref-a" {
		t.Fatalf("video metadata = %+v", metadata)
	}
	raw, _ := json.Marshal(taskReq.Input)
	var execution canvasGenerationInput
	if err := json.Unmarshal(raw, &execution); err != nil {
		t.Fatal(err)
	}
	for i := range execution.ReferenceImages {
		execution.ReferenceImages[i].URL = "https://media.example/first.png"
	}
	protoReq := protocolRequestFromInput(execution)
	if protoReq.Operation != "image_to_video" || len(protoReq.Images) != 1 || protoReq.Images[0].Role != "first_frame" {
		t.Fatalf("protocolRequestFromInput = %+v", protoReq)
	}
}

func TestCanvasTaskSubmitterUsesSinglePreparedChannelSnapshot(t *testing.T) {
	f := newPlatformImageFixture(t)
	f.svc.canvasCommandMode = true
	principal := identity.Principal{ID: "user-a", OwnerID: "user-a", Role: "owner", Scopes: identity.OwnerScopes()}
	prepared, err := f.svc.CanvasTaskSubmitter().Prepare(context.Background(), principal, tasks.TaskRequest{
		Mode:   "image",
		Type:   "canvas_image",
		Prompt: "画布单次解析",
		Input: map[string]any{
			"mode":   "image",
			"prompt": "画布单次解析",
			"config": map[string]any{"channelId": f.channelID, "model": f.modelKey, "size": "1024x1024"},
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if prepared.ChannelID != f.channelID || prepared.Task.ChannelModelID != "platform-cm" || prepared.ChannelUpdatedAt.IsZero() || prepared.ModelUpdatedAt.IsZero() {
		t.Fatalf("prepared snapshot missing channel info: %+v", prepared)
	}
}

func TestCreateTaskTopLevelClientOperationIDAndTextReplayIdempotency(t *testing.T) {
	f := newPlatformImageFixture(t)
	req := CreateTaskRequest{
		Type:              "canvas_image",
		Prompt:            "顶层操作标识",
		ClientOperationID: "top-op-1",
		Input: map[string]any{
			"mode":   "image",
			"prompt": "顶层操作标识",
			"config": map[string]any{"channelId": f.channelID, "model": f.modelKey, "size": "1024x1024"},
		},
	}
	created, err := f.svc.CreateTask("user-a", req)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if created.ClientOperationID != "top-op-1" {
		t.Fatalf("created ClientOperationID = %q, want top-op-1", created.ClientOperationID)
	}
	replayed, err := f.svc.CreateTask("user-a", req)
	if err != nil || replayed.ID != created.ID || replayed.ClientOperationID != "top-op-1" {
		t.Fatalf("replay = %+v %v", replayed, err)
	}
	list, err := f.svc.TasksWithOptions("user-a", TaskListOptions{Limit: 10})
	if err != nil || len(list) == 0 || list[0].ClientOperationID != "top-op-1" {
		t.Fatalf("list ClientOperationID = %+v %v", list, err)
	}

	replayProfile := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceChatCompletion), "gpt-text")
	replayCap, _ := json.Marshal(replayProfile)
	for _, row := range []any{
		&model.ChannelModel{ID: "cm-text-replay", ChannelID: f.channelID, ModelKey: "gpt-text", ProviderModelKey: "gpt-text", Capability: "text", Protocol: model.ChannelInterfaceChatCompletion, CapabilityConfigJSON: string(replayCap), BillingMode: "fixed_request", UnitPriceMicrocredits: 100, PriceConfigured: true, Enabled: true},
		&model.ChannelModelPriceTier{ID: "tier-text-replay", ChannelModelID: "cm-text-replay", SelectorKey: "{}", SelectorJSON: "{}", BillingMode: "fixed_request", UnitPriceMicrocredits: 100, PriceConfigured: true, Enabled: true},
	} {
		if err := f.db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	textReq := CreateTaskRequest{
		Type:              "canvas_text",
		Prompt:            "持久化文本",
		IdempotencyKey:    "text-replay-idem-1",
		ClientOperationID: "text-replay-idem-1",
		Input: map[string]any{
			"mode":   "text",
			"prompt": "持久化文本",
			"replay": true,
			"config": map[string]any{"channelId": f.channelID, "model": "gpt-text"},
		},
	}
	tr1, err := f.svc.CreateTask("user-a", textReq)
	if err != nil {
		t.Fatalf("text_replay CreateTask: %v", err)
	}
	if tr1.Status != model.TaskStatusTextReplay || tr1.ClientOperationID != "text-replay-idem-1" {
		t.Fatalf("unexpected text_replay task: %+v", tr1)
	}
	tr2, err := f.svc.CreateTask("user-a", textReq)
	if err != nil || tr2.ID != tr1.ID {
		t.Fatalf("text_replay replay = %+v %v, want %s", tr2, err, tr1.ID)
	}
	changed := textReq
	changed.Prompt = "改过的文本"
	if _, err := f.svc.CreateTask("user-a", changed); platformErrorCode(err) != cp.CodeIdempotencyConflict {
		t.Fatalf("text_replay conflict err = %v, want idempotency_conflict", err)
	}
}

func TestPrepareCanvasStoryboardFirstFrameVideoOperation(t *testing.T) {
	s, db, doc, _ := storyboardMediaFixture(t)
	nodes := creationMaps(doc["nodes"])
	for _, n := range nodes {
		if stringValue(n["id"]) == "board" {
			meta := n["metadata"].(map[string]any)
			meta["storyboardVideoInputMode"] = "keyframe"
			board := meta["storyboard"].(map[string]any)
			delete(board, "referenceNodeIds")
			row := creationMaps(board["rows"])[0]
			row["imageNodeId"] = "hero"
			delete(row, "assetBindings")
		}
	}
	raw, _ := json.Marshal(doc)
	canvas, err := s.repo.CanvasProjectForUser("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	updateAppCanvasDoc(t, db, canvas, string(raw))
	doc, _ = creationDocument(string(raw))
	request := tasks.SubmitRequest{
		Command:      commands.Command{CanvasID: "agent-canvas"},
		TargetNodeID: "board",
		Consumer:     tasks.Consumer{Kind: "storyboard", RowID: "row", OutputNodeID: "output", Field: "videoNodeId"},
		Task:         tasks.TaskRequest{Mode: "video"},
	}
	resolved, err := prepareCanvasStoryboardInput(context.Background(), s.repo, identity.Principal{ID: "user", OwnerID: "user"}, doc, request)
	if err != nil {
		t.Fatalf("prepareCanvasStoryboardInput: %v", err)
	}
	if resolved.Operation != "image_to_video" {
		t.Fatalf("resolved.Operation = %q, want image_to_video", resolved.Operation)
	}
	metadata, _ := resolved.Input["metadata"].(map[string]any)
	if metadata["videoEditOperation"] != "image_to_video" || metadata["videoStartFrameNodeId"] != "hero" {
		t.Fatalf("unexpected metadata: %+v", metadata)
	}
	refs := creationMaps(resolved.Input["referenceImages"])
	if len(refs) != 1 || refs[0]["role"] != "first_frame" {
		t.Fatalf("expected first_frame role on referenceImages, got %+v", refs)
	}
}

func TestHydrateTaskMediaReferencesRejectsWrongKind(t *testing.T) {
	f := newPlatformImageFixture(t)
	if err := f.db.Create(&model.Resource{ID: "vid-res", UserID: "user-a", Kind: "video", Status: model.ResourceStatusReady, MimeType: "video/mp4"}).Error; err != nil {
		t.Fatal(err)
	}
	input := map[string]any{
		"referenceImages": []any{map[string]any{"id": "vid-res", "storageKey": "resource:vid-res"}},
	}
	if err := f.svc.hydrateTaskMediaReferences("user-a", input); err == nil {
		t.Fatal("expected kind mismatch error when video resource is passed in referenceImages")
	}
}
