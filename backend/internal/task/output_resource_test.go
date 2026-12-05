package task

import (
	"testing"

	"yingce/backend/internal/assets"
)

func TestCapabilityFromTaskType(t *testing.T) {
	cases := map[string]string{
		"canvas_video": "video", "canvas_image": "image", "canvas_audio": "audio",
		"canvas_text": "text", "storyboard_edit": "text", "agent_run": "text", "unknown": "",
	}
	for taskType, want := range cases {
		if got := CapabilityFromTaskType(taskType); got != want {
			t.Fatalf("capability(%s) = %q, want %q", taskType, got, want)
		}
	}
}

func TestOutputResourcePrefersResourceKeys(t *testing.T) {
	if id, kind := OutputResource(`{"data":{"resourceId":"resource:abc"}}`, "canvas_image"); id != "abc" || kind != "image" {
		t.Fatalf("resource key = %q %q", id, kind)
	}
	url := assets.FileURL("asset-1")
	if id, kind := OutputResource(`{"url":"`+url+`"}`, "canvas_video"); id != "asset-1" || kind != "video" {
		t.Fatalf("file url = %q %q", id, kind)
	}
	if id, _ := OutputResource("not-json", "canvas_image"); id != "" {
		t.Fatalf("invalid json = %q", id)
	}
}
