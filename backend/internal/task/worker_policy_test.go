package task

import (
	"testing"
	"time"

	"yingce/backend/internal/platform"
)

func TestExecutionTimeoutFollowsTaskPolicy(t *testing.T) {
	policy := platform.RuntimeTaskPolicy{DefaultTimeoutMinutes: 15, VideoTimeoutMinutes: 1, ImageTimeoutMinutes: 5, AudioTimeoutMinutes: 7, TextTimeoutMinutes: 3}
	cases := []struct {
		taskType string
		want     time.Duration
	}{
		{"canvas_video", 5 * time.Minute},
		{"video_t2v", 5 * time.Minute},
		{"canvas_image", 5 * time.Minute},
		{"canvas_audio", 7 * time.Minute},
		{"canvas_text", 3 * time.Minute},
		{"text", 15 * time.Minute},
		{"timeline_transcription", 20 * time.Minute},
		{"timeline_render", 60 * time.Minute},
	}
	for _, tc := range cases {
		if got := ExecutionTimeoutWithPolicy(tc.taskType, policy); got != tc.want {
			t.Fatalf("%s timeout = %v, want %v", tc.taskType, got, tc.want)
		}
	}
}

func TestWorkerProgressAndTimeoutMessages(t *testing.T) {
	if !UsesUpstreamReportedProgress("video_t2v") || UsesUpstreamReportedProgress("canvas_text") {
		t.Fatal("upstream progress classification wrong")
	}
	if TimeoutMessage("canvas_video") == "" || TimeoutMessage("text") == "" {
		t.Fatal("timeout message missing")
	}
}
