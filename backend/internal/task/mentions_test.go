package task

import (
	"errors"
	"testing"
)

type mentionStubHost struct {
	modes  []string
	failOn string
}

func (h *mentionStubHost) ResolveToolMentionTokens(userID, mode, prompt string) error {
	h.modes = append(h.modes, mode)
	if h.failOn != "" && prompt == h.failOn {
		return errors.New("tool mention unavailable")
	}
	return nil
}

func TestValidatePromptMentionsInfersModeAndChecksInputPrompt(t *testing.T) {
	cases := []struct {
		taskType string
		input    map[string]any
		want     string
	}{
		{"canvas_video", map[string]any{"prompt": "a"}, "video"},
		{"canvas_image", map[string]any{}, "image"},
		{"canvas_text", map[string]any{}, ""},
		{"canvas_image", map[string]any{"mode": "video"}, "video"},
	}
	for _, tc := range cases {
		host := &mentionStubHost{}
		if err := ValidatePromptMentions(host, "user", tc.taskType, "prompt", tc.input); err != nil {
			t.Fatalf("%s: %v", tc.taskType, err)
		}
		if len(host.modes) == 0 || host.modes[0] != tc.want {
			t.Fatalf("%s mode = %v, want %q", tc.taskType, host.modes, tc.want)
		}
	}
}

func TestValidatePromptMentionsRejectsUnresolvedInputPrompt(t *testing.T) {
	host := &mentionStubHost{failOn: "bad"}
	err := ValidatePromptMentions(host, "user", "canvas_text", "good", map[string]any{"prompt": "bad"})
	if err == nil {
		t.Fatal("unresolved input prompt accepted")
	}
}
