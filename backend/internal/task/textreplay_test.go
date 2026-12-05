package task

import (
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

type textReplayStubHost struct {
	prepare   bool
	completed bool
	created   bool
	logs      int
}

func (h *textReplayStubHost) NewTaskID() string                   { return "task-text" }
func (h *textReplayStubHost) HasCreationPrepare() bool            { return h.prepare }
func (h *textReplayStubHost) CompleteCreationPrepare(*model.Task) { h.completed = true }
func (h *textReplayStubHost) ProtectSecrets(map[string]any) error { return nil }
func (h *textReplayStubHost) CreateWithinQuota(*model.Task) error { h.created = true; return nil }
func (h *textReplayStubHost) Log(string, string, string, string, string) error {
	h.logs++
	return nil
}

func TestCreateTextReplayPersistsFrontendManagedTask(t *testing.T) {
	host := &textReplayStubHost{}
	value, err := CreateTextReplay(host, TextReplayRequest{
		UserID: "user-1", Type: "canvas_text", Prompt: "hello", ClientOperationID: "client-1",
		Input: map[string]any{"mode": "text"},
	})
	if err != nil || value == nil {
		t.Fatalf("text replay = %+v %v", value, err)
	}
	if value.Status != model.TaskStatusTextReplay || !host.created || host.logs != 1 {
		t.Fatalf("text replay side effects = %+v", host)
	}
	if !strings.Contains(value.InputJSON, "client-1") {
		t.Fatalf("client operation id missing: %s", value.InputJSON)
	}
}

func TestCreateTextReplayCreationPrepareSkipsPersistence(t *testing.T) {
	host := &textReplayStubHost{prepare: true}
	value, err := CreateTextReplay(host, TextReplayRequest{UserID: "user-1", Type: "canvas_text", Prompt: "hello", Input: map[string]any{}})
	if err != nil || value == nil {
		t.Fatalf("creation prepare = %+v %v", value, err)
	}
	if !host.completed || host.created || host.logs != 0 {
		t.Fatalf("creation prepare must not persist: %+v", host)
	}
}

func TestCreateTextReplayRequiresPrompt(t *testing.T) {
	if _, err := CreateTextReplay(&textReplayStubHost{}, TextReplayRequest{Type: "canvas_text"}); err == nil {
		t.Fatal("empty prompt accepted")
	}
}
