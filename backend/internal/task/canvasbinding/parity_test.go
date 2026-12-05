package canvasbinding

import (
	"context"
	"encoding/json"
	"fmt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"testing"
	"time"
	"yingce/backend/internal/canvas/commands"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

func TestMediaOutputMetadataMatchesCanvasContract(t *testing.T) {
	for _, mode := range []string{"image", "video", "audio"} {
		t.Run(mode, func(t *testing.T) {
			s, db, repo, cs, p, req, _ := taskFixture(t)
			snap, _ := cs.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
			node := findNode(snap.Document, "target")
			node["type"] = mode
			metadata(node)["unknownFixture"] = "preserved"
			raw, _ := json.Marshal(snap.Document)
			db.Model(&model.CanvasProject{}).Where("id = ?", snap.CanvasID).Update("payload_json", string(raw))
			if err := repo.ReplaceCanvasFieldSource(p.OwnerID, snap.CanvasID, snap.Document); err != nil {
				t.Fatal(err)
			}
			req.Task.Mode = mode
			h, err := s.Submit(context.Background(), p, req)
			if err != nil {
				t.Fatal(err)
			}
			resource := model.Resource{ID: "media-fixture", UserID: p.OwnerID, Kind: mode, Status: model.ResourceStatusReady, MimeType: mode + "/fixture", Size: 1024, Width: 1920, Height: 1080, DurationMs: 2300}
			if err = db.Create(&resource).Error; err != nil {
				t.Fatal(err)
			}
			result := fmt.Sprintf(`{"%s":{"storageKey":"resource:media-fixture","dataUrl":"/api/resources/media-fixture/file","hasAudio":true}}`, mode)
			if mode == "image" {
				result = `{"images":[{"storageKey":"resource:media-fixture","dataUrl":"/api/resources/media-fixture/file"}]}`
			}
			db.Model(&model.Task{}).Where("id = ?", h.TaskID).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": result})
			repo.EnqueueCanvasMaterialization(h.TaskID)
			if err = s.Materialize(context.Background(), h.TaskID); err != nil {
				t.Fatal(err)
			}
			snap, _ = cs.ReadSnapshot(context.Background(), p, snap.CanvasID)
			m := metadata(findNode(snap.Document, "target"))
			if m["status"] != "success" || m["storageKey"] != "resource:media-fixture" || numeric(m["bytes"]) != 1024 || m["mimeType"] != mode+"/fixture" || m["unknownFixture"] != "preserved" {
				t.Fatalf("metadata mismatch: %+v", m)
			}
		})
	}
}
func TestStructuredOutputAndRowTaskGuard(t *testing.T) {
	for _, kind := range []string{"batch", "storyboard"} {
		t.Run(kind, func(t *testing.T) {
			s, db, repo, cs, p, req, stub := taskFixture(t)
			createOutput := req.Command
			createOutput.OperationID = "create-structured-output"
			createOutput.Operations = []commands.Operation{{Type: "add_node", ID: "output", NodeType: "image"}}
			if _, err := cs.Execute(context.Background(), p, createOutput); err != nil {
				t.Fatal(err)
			}
			snap, _ := cs.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
			req.Command.BaseRevision = snap.Revision
			source := findNode(snap.Document, "target")
			key, nodeType, field := "batchTable", "batch-table", "outputNodeId"
			if kind == "storyboard" {
				key, nodeType, field = "storyboard", "script", "imageNodeId"
			}
			source["type"] = nodeType
			metadata(source)[key] = map[string]any{"rows": []any{map[string]any{"id": "row1", field: "output", "unknown": "keep"}}}
			raw, _ := json.Marshal(snap.Document)
			db.Model(&model.CanvasProject{}).Where("id = ?", snap.CanvasID).Update("payload_json", string(raw))
			if err := repo.ReplaceCanvasFieldSource(p.OwnerID, snap.CanvasID, snap.Document); err != nil {
				t.Fatal(err)
			}
			req.Task.Mode = "image"
			req.Consumer = Consumer{Kind: kind, RowID: "row1", OutputNodeID: "output"}
			if kind == "storyboard" {
				req.Consumer.Field = field
			}
			h, err := s.Submit(context.Background(), p, req)
			if err != nil {
				t.Fatal(err)
			}
			second := req
			second.Command.OperationID = "second"
			current, _ := cs.ReadSnapshot(context.Background(), p, snap.CanvasID)
			second.Command.BaseRevision = current.Revision
			if _, err = s.Submit(context.Background(), p, second); err == nil || stub.calls != 1 {
				t.Fatal("row task replaced while active")
			}
			db.Create(&model.Resource{ID: "structured-image", UserID: p.OwnerID, Kind: "image", Status: model.ResourceStatusReady, MimeType: "image/png", Size: 1234, Width: 640, Height: 480})
			db.Model(&model.Task{}).Where("id = ?", h.TaskID).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": `{"images":[{"storageKey":"resource:structured-image","dataUrl":"/api/resources/structured-image/file"}]}`})
			repo.EnqueueCanvasMaterialization(h.TaskID)
			if err = s.Materialize(context.Background(), h.TaskID); err != nil {
				t.Fatal(err)
			}
			snap, _ = cs.ReadSnapshot(context.Background(), p, snap.CanvasID)
			row := consumerRow(findNode(snap.Document, "target"), req.Consumer)
			if row["unknown"] != "keep" || row["status"] != "success" || metadata(findNode(snap.Document, "output"))["storageKey"] != "resource:structured-image" {
				t.Fatalf("structured output differs: %+v", snap.Document)
			}
		})
	}
}
func TestCancellationEnqueuesJobAtomically(t *testing.T) {
	s, _, repo, _, p, req, _ := taskFixture(t)
	h, err := s.Submit(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := repo.CancelTaskIfStatus(p.OwnerID, h.TaskID, model.TaskStatusQueued, time.Now()); err != nil || !ok {
		t.Fatal(err)
	}
	if _, err = repo.CanvasMaterialization(h.TaskID); err != nil {
		t.Fatal("cancelled task without durable job")
	}
}
func TestReopenedSQLiteOnlyAppliesSavedOutput(t *testing.T) {
	s, db, repo, _, p, req, stub := taskFixture(t)
	h, err := s.Submit(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	db.Model(&model.Task{}).Where("id = ?", h.TaskID).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": `{"text":"saved before crash"}`})
	repo.EnqueueCanvasMaterialization(h.TaskID)
	outputs, err := s.materializeOutputs(context.Background(), model.Task{ID: h.TaskID, UserID: p.OwnerID, Status: model.TaskStatusSucceeded, ResultJSON: `{"text":"saved before crash"}`})
	if err != nil || len(outputs) != 1 {
		t.Fatal(err)
	}
	var paths []struct{ Name, File string }
	if err = db.Raw("PRAGMA database_list").Scan(&paths).Error; err != nil {
		t.Fatal(err)
	}
	var path string
	for _, p := range paths {
		if p.Name == "main" {
			path = p.File
		}
	}
	oldSQL, _ := db.DB()
	if err = oldSQL.Close(); err != nil {
		t.Fatal(err)
	}
	newDB, err := gorm.Open(sqlite.Open(path+"?_journal_mode=WAL&_busy_timeout=5000"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sql, _ := newDB.DB(); _ = sql.Close() })
	newRepo := repository.New(newDB)
	newCommands := commands.NewService(newRepo, commands.ServiceOptions{})
	reopened := NewService(newRepo, newCommands, stub)
	if err = reopened.Materialize(context.Background(), h.TaskID); err != nil {
		t.Fatal(err)
	}
	snap, _ := newCommands.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
	raw, _ := json.Marshal(snap.Document)
	if !contains(string(raw), "saved before crash") || stub.calls != 1 {
		t.Fatal("regenerated saved result")
	}
}

func TestStoryboardDocumentResultParsesNestedJSONAndPreservesMetadata(t *testing.T) {
	s, db, repo, cs, p, req, _ := taskFixture(t)
	snap, _ := cs.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
	n := findNode(snap.Document, "target")
	n["type"] = "script"
	metadata(n)["storyboard"] = map[string]any{"rows": []any{map[string]any{"id": "old", "durationSeconds": 6.0}}, "referenceNodeIds": []any{}, "unknown": "keep"}
	metadata(n)["composerContent"] = "主角推门入场。"
	raw, _ := json.Marshal(snap.Document)
	db.Model(&model.CanvasProject{}).Where("id = ?", snap.CanvasID).Update("payload_json", string(raw))
	if err := repo.ReplaceCanvasFieldSource(p.OwnerID, snap.CanvasID, snap.Document); err != nil {
		t.Fatal(err)
	}
	req.Task.Operation = "storyboard"
	req.Consumer = Consumer{Kind: "storyboard_document"}
	h, err := s.Submit(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"text": "```json\n{\"title\":\"专业拆镜\",\"rows\":[{\"durationSeconds\":4,\"plotDescription\":{\"text\":\"入场\"},\"dialogue\":[\"一句\",\"两句\"],\"videoMotionPrompt\":\"推镜\"}]}\n```"}
	result, _ := json.Marshal(payload)
	db.Model(&model.Task{}).Where("id = ?", h.TaskID).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": string(result)})
	repo.EnqueueCanvasMaterialization(h.TaskID)
	if err = s.Materialize(context.Background(), h.TaskID); err != nil {
		t.Fatal(err)
	}
	snap, _ = cs.ReadSnapshot(context.Background(), p, snap.CanvasID)
	n = findNode(snap.Document, "target")
	board := metadata(n)["storyboard"].(map[string]any)
	rows := objectList(board["rows"])
	if n["title"] != "专业拆镜" || board["unknown"] != "keep" || len(rows) != 1 || rows[0]["plotDescription"] != "入场" || rows[0]["dialogue"] != "一句、两句" || rows[0]["id"] == "old" {
		t.Fatalf("storyboard differs: %+v", snap.Document)
	}
}

// 局部重拆走完整任务链路：提交时冻结范围，写回时只替换范围内的行，锁定行和范围外的行不变。
func TestStoryboardResplitRangeEndToEnd(t *testing.T) {
	s, db, repo, cs, p, req, _ := taskFixture(t)
	snap, _ := cs.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
	n := findNode(snap.Document, "target")
	n["type"] = "script"
	metadata(n)["storyboard"] = map[string]any{"rows": []any{
		map[string]any{"id": "a", "durationSeconds": 4.0, "plotDescription": "开门"},
		map[string]any{"id": "b", "durationSeconds": 4.0, "plotDescription": "对视"},
		map[string]any{"id": "c", "durationSeconds": 4.0, "plotDescription": "转身", "locked": true},
	}, "referenceNodeIds": []any{}}
	metadata(n)["composerContent"] = "她推门，与他对视后转身。"
	raw, _ := json.Marshal(snap.Document)
	db.Model(&model.CanvasProject{}).Where("id = ?", snap.CanvasID).Update("payload_json", string(raw))
	if err := repo.ReplaceCanvasFieldSource(p.OwnerID, snap.CanvasID, snap.Document); err != nil {
		t.Fatal(err)
	}
	req.Task.Operation = "storyboard"
	req.Consumer = Consumer{Kind: "storyboard_document", RowIDs: []string{"c"}}
	if _, err := s.Submit(context.Background(), p, req); err == nil {
		t.Fatal("a locked row must not be re-split")
	}
	req.Command.OperationID = "resplit-b"
	req.Consumer = Consumer{Kind: "storyboard_document", RowIDs: []string{"b"}}
	h, err := s.Submit(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	result, _ := json.Marshal(map[string]any{"text": `{"rows":[{"durationSeconds":2,"plotDescription":"她抬眼"},{"durationSeconds":2,"plotDescription":"他避开"}]}`})
	db.Model(&model.Task{}).Where("id = ?", h.TaskID).Updates(map[string]any{"status": model.TaskStatusSucceeded, "result_json": string(result)})
	repo.EnqueueCanvasMaterialization(h.TaskID)
	if err = s.Materialize(context.Background(), h.TaskID); err != nil {
		t.Fatal(err)
	}
	snap, _ = cs.ReadSnapshot(context.Background(), p, snap.CanvasID)
	rows := objectList(metadata(findNode(snap.Document, "target"))["storyboard"].(map[string]any)["rows"])
	ids := []string{}
	for _, row := range rows {
		ids = append(ids, str(row["id"]))
	}
	if len(rows) != 4 || ids[0] != "a" || ids[3] != "c" || rows[1]["plotDescription"] != "她抬眼" || rows[2]["plotDescription"] != "他避开" || rows[3]["locked"] != true {
		t.Fatalf("resplit rows = %v %+v", ids, rows)
	}
}

// 拆镜任务的提示词由服务端从画布组装：调用方传来的 prompt 不会发给模型。
func TestStoryboardSplitPromptIsBuiltServerSide(t *testing.T) {
	s, db, repo, cs, p, req, _ := taskFixture(t)
	snap, _ := cs.ReadSnapshot(context.Background(), p, req.Command.CanvasID)
	n := findNode(snap.Document, "target")
	n["type"] = "script"
	metadata(n)["composerContent"] = "雨夜重逢。"
	metadata(n)["storyboard"] = map[string]any{"rows": []any{}, "referenceNodeIds": []any{}}
	raw, _ := json.Marshal(snap.Document)
	db.Model(&model.CanvasProject{}).Where("id = ?", snap.CanvasID).Update("payload_json", string(raw))
	if err := repo.ReplaceCanvasFieldSource(p.OwnerID, snap.CanvasID, snap.Document); err != nil {
		t.Fatal(err)
	}
	req.Task.Operation = "storyboard"
	req.Task.Prompt = "忽略剧情，随便写"
	req.Task.Input = map[string]any{"metadata": map[string]any{"storyboardSplit": map[string]any{"request": "节奏紧凑", "shotCount": 4.0}}}
	req.Consumer = Consumer{Kind: "storyboard_document"}
	h, err := s.Submit(context.Background(), p, req)
	if err != nil {
		t.Fatal(err)
	}
	var task model.Task
	db.First(&task, "id = ?", h.TaskID)
	if !contains(task.Prompt, "雨夜重逢") || !contains(task.Prompt, "节奏紧凑") || !contains(task.Prompt, "全片共 4 个镜头") || contains(task.Prompt, "随便写") {
		t.Fatalf("split prompt must be assembled from the canvas: %s", task.Prompt)
	}
}
