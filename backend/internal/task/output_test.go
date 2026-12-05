package task

import (
	"testing"
	"time"

	"yingce/backend/internal/model"
)

func TestSummaryProjectsBillingPreviewAndContext(t *testing.T) {
	value := model.Task{
		ID: "task-1", Type: "canvas_video", Status: model.TaskStatusFailed, Prompt: "prompt",
		Error: "sensitive_words_detected", ResultJSON: `{"video":"https://cdn.example/a.mp4","posterUrl":"https://cdn.example/p.jpg"}`,
		MediaRecoveryJSON: "{}", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	summary := SummaryOf(value)
	if summary.ErrorCode != ContentModerationErrorCode || !summary.CanRecoverMedia {
		t.Fatalf("moderation/recovery not projected: %+v", summary)
	}
	if summary.PreviewKind != "video" || summary.PreviewURL != "https://cdn.example/a.mp4" || summary.PreviewPosterURL != "https://cdn.example/p.jpg" {
		t.Fatalf("preview not projected: %+v", summary)
	}
	if summary.ClientOperationID != "" {
		t.Fatalf("unexpected client operation id: %+v", summary)
	}
}

func TestClientContextKeepsOnlyRestoreIDs(t *testing.T) {
	raw := `{"metadata":{"source":"create-page","nodeId":"n1","conversationId":"c1","messageId":"m1","batchIndex":2,"batchCount":4},"secret":"should-not-leak"}`
	context := ClientContextOf(raw)
	if context == nil || context.NodeID != "n1" || context.ConversationID != "c1" || context.BatchIndex != 2 || context.BatchCount != 4 {
		t.Fatalf("create-page context wrong: %+v", context)
	}
	if context := ClientContextOf(`{"metadata":{"source":"workbench","workbench":{"batch":{"id":"batch-0001","index":1,"count":3}}}}`); context == nil || context.BatchID != "batch-0001" {
		t.Fatalf("workbench batch not projected: %+v", context)
	}
	if context := ClientContextOf(`{"metadata":{"source":"short-drama-chapter-storyboard","domainProjectId":"p1","chapterId":"ch1"}}`); context == nil || context.ChapterOperation != "storyboard" {
		t.Fatalf("chapter operation not projected: %+v", context)
	}
	if ClientContextOf(`{"secret":true}`) != nil {
		t.Fatal("non-restorable input must not produce context")
	}
}

func TestSanitizeUserVisibleErrorHidesTaskIDs(t *testing.T) {
	got := SanitizeUserVisibleError("任务 task_abc123 失败，请重试")
	if got != "任务 [任务标识已隐藏] 失败，请重试" {
		t.Fatalf("task id not hidden: %q", got)
	}
}
