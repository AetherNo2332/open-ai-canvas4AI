package task

import (
	"errors"
	"testing"
)

func TestValidateTypeAllowsKnownAndVideoSuffixes(t *testing.T) {
	for _, taskType := range []string{"text", "canvas_text", "canvas_image", "canvas_video", "canvas_audio", "video_t2v"} {
		if err := ValidateType(taskType); err != nil {
			t.Fatalf("known type %q rejected: %v", taskType, err)
		}
	}
	for _, taskType := range []string{"", "video_", "unknown"} {
		if err := ValidateType(taskType); err == nil {
			t.Fatalf("invalid type %q accepted", taskType)
		}
	}
}

func TestNormalizeInputCompactAndImageParameters(t *testing.T) {
	input := map[string]any{
		"config":         map[string]any{"imageParameters": `{"size":"1024x1024"}`},
		"canvasSnapshot": map[string]any{"image": "data:image/png;base64,AAAA", "title": "keep"},
		"nonJSONChannel": "private",
	}
	normalized, err := NormalizeInput(input)
	if err != nil {
		t.Fatal(err)
	}
	config := normalized["config"].(map[string]any)
	if parameters, ok := config["imageParameters"].(map[string]any); !ok || parameters["size"] != "1024x1024" {
		t.Fatalf("image parameters not decoded: %+v", config)
	}
	snapshot := normalized["canvasSnapshot"].(map[string]any)
	if snapshot["image"] != "" || snapshot["title"] != "keep" {
		t.Fatalf("data URL not compacted: %+v", snapshot)
	}
	if normalized["nonJSONChannel"] == nil {
		t.Fatalf("normalization dropped a key: %+v", normalized)
	}
}

func TestNormalizeInputRejectsBrokenImageParameters(t *testing.T) {
	_, err := NormalizeInput(map[string]any{"config": map[string]any{"imageParameters": "not-json"}})
	var invalid *InvalidInputError
	if !errors.As(err, &invalid) || invalid.Message == "" {
		t.Fatalf("expected InvalidInputError, got %v", err)
	}
}

func TestWorkbenchKindRequiresTrustedMetadata(t *testing.T) {
	input := map[string]any{"mode": "image", "metadata": map[string]any{"source": "workbench", "workbenchKind": "image"}}
	if got := WorkbenchKind(input, "canvas_image"); got != "image" {
		t.Fatalf("workbench kind = %q", got)
	}
	if got := WorkbenchKind(input, "canvas_video"); got != "" {
		t.Fatalf("mismatched task type archived: %q", got)
	}
	input["mode"] = "video"
	if got := WorkbenchKind(input, "canvas_image"); got != "" {
		t.Fatalf("mode mismatch archived: %q", got)
	}
}
