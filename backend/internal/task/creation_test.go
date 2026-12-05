package task

import (
	"errors"
	"testing"
)

type creationStubHost struct {
	activeLimit      int
	activeCount      int64
	textReplay       bool
	videoConfigCalls int
}

func (h *creationStubHost) RequireFeatures(string, string, string, string, string, map[string]any) error {
	return nil
}
func (h *creationStubHost) PrepareEcommerceWorkbench(userID string, input map[string]any, prompt string) (string, error) {
	return prompt, nil
}
func (h *creationStubHost) PrepareEcommerceModel(map[string]any) error { return nil }
func (h *creationStubHost) PrepareVideoProcessing(string, map[string]any) (*VideoProcessing, error) {
	return nil, nil
}
func (h *creationStubHost) ValidatePromptMentions(string, string, string, map[string]any) error {
	return nil
}
func (h *creationStubHost) PrepareModelRoute(string, string, map[string]any) (*Routing, map[string]any, error) {
	return &Routing{LogicalModelID: "model-1", Code: "gpt", Provider: "managed", Run: 1}, map[string]any{"mode": "text"}, nil
}
func (h *creationStubHost) IsTextReplay(map[string]any) bool { return h.textReplay }
func (h *creationStubHost) ValidateVideoConfig(map[string]any) error {
	h.videoConfigCalls++
	return nil
}
func (h *creationStubHost) RequireCustomChannels(map[string]any) error  { return nil }
func (h *creationStubHost) ValidateCapability(map[string]any) error     { return nil }
func (h *creationStubHost) ActiveTaskLimit() (int, error)               { return h.activeLimit, nil }
func (h *creationStubHost) ActiveTaskCount(string) (int64, error)       { return h.activeCount, nil }
func (h *creationStubHost) RequireStorageCapacity(string, string) error { return nil }
func (h *creationStubHost) EnsureProjectActive(string, string) error    { return nil }

func TestPreflightReturnsNormalizedTextTask(t *testing.T) {
	host := &creationStubHost{activeLimit: 5}
	result, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "text", Prompt: "hello", Input: map[string]any{"mode": "text"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Prompt != "hello" || result.Input["mode"] != "text" || result.Routing == nil || result.Routing.LogicalModelID != "model-1" {
		t.Fatalf("preflight result = %+v", result)
	}
	if result.TextReplay {
		t.Fatal("text task classified as replay")
	}
}

func TestPreflightRejectsMissingPromptInlineMediaAndActiveLimit(t *testing.T) {
	host := &creationStubHost{activeLimit: 1, activeCount: 1}
	if _, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "text", Prompt: "  "}); err == nil {
		t.Fatal("empty prompt accepted")
	}
	inline := map[string]any{"mode": "text", "canvasSnapshot": map[string]any{"image": "data:image/png;base64,AAAA"}}
	_, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "text", Prompt: "p", Input: inline})
	var life *LifecycleError
	if !errors.As(err, &life) || life.Status != 400 {
		t.Fatalf("inline media = %v", err)
	}
	limited := &creationStubHost{activeLimit: 1, activeCount: 1}
	_, err = NewCreator(limited).Preflight("user", PreflightRequest{Type: "text", Prompt: "p"})
	if !errors.As(err, &life) || life.Status != 400 {
		t.Fatalf("active limit = %v", err)
	}
}

func TestPreflightTextReplaySkipsCapacityAdmission(t *testing.T) {
	host := &creationStubHost{textReplay: true, activeLimit: 1, activeCount: 99}
	result, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "canvas_text", Prompt: "p"})
	if err != nil || !result.TextReplay {
		t.Fatalf("text replay = %+v %v", result, err)
	}
}

func TestPreflightOnlyValidatesVideoConfigForVideoTaskTypes(t *testing.T) {
	host := &creationStubHost{activeLimit: 5}
	if _, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "canvas_video", Prompt: "p", Input: map[string]any{"mode": "video"}}); err != nil {
		t.Fatal(err)
	}
	if host.videoConfigCalls != 0 {
		t.Fatalf("canvas_video called ValidateVideoConfig %d times", host.videoConfigCalls)
	}
	if _, err := NewCreator(host).Preflight("user", PreflightRequest{Type: "video_generation", Prompt: "p", Input: map[string]any{"mode": "video"}}); err != nil {
		t.Fatal(err)
	}
	if host.videoConfigCalls != 1 {
		t.Fatalf("video_* calls = %d", host.videoConfigCalls)
	}
}
