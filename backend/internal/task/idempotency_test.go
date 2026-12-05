package task

import (
	"strings"
	"testing"
)

func TestSubmissionKeyPrecedenceAndLimit(t *testing.T) {
	if key, err := SubmissionKey("explicit", "client", map[string]any{"metadata": map[string]any{"clientOperationId": "meta"}}); err != nil || key != "explicit" {
		t.Fatalf("explicit key = %q %v", key, err)
	}
	if key, _ := SubmissionKey("", "client", map[string]any{"metadata": map[string]any{"clientOperationId": "meta"}}); key != "client" {
		t.Fatalf("client key = %q", key)
	}
	if key, _ := SubmissionKey("", "", map[string]any{"metadata": map[string]any{"clientOperationId": "meta"}}); key != "meta" {
		t.Fatalf("metadata key = %q", key)
	}
	if _, err := SubmissionKey(strings.Repeat("k", MaxIdempotencyKeyRunes+1), "", nil); err == nil {
		t.Fatal("overlong idempotency key accepted")
	}
}

func TestFingerprintIsStableAndFieldSensitive(t *testing.T) {
	base := FingerprintInput{ProjectID: "p1", Type: "canvas_text", Prompt: "hello", Input: map[string]any{"mode": "text"}}
	first, err := Fingerprint(base)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := Fingerprint(base)
	if first != second || len(first) != 64 {
		t.Fatalf("fingerprint not stable: %q %q", first, second)
	}
	changed := base
	changed.Prompt = "hello2"
	other, _ := Fingerprint(changed)
	if other == first {
		t.Fatal("fingerprint ignored prompt change")
	}
}

func TestEnsureInputClientOperationIDDoesNotOverwrite(t *testing.T) {
	input := map[string]any{}
	EnsureInputClientOperationID(input, "client-1")
	metadata := input["metadata"].(map[string]any)
	if metadata["clientOperationId"] != "client-1" {
		t.Fatalf("client operation id missing: %+v", input)
	}
	EnsureInputClientOperationID(input, "client-2")
	if metadata["clientOperationId"] != "client-1" {
		t.Fatalf("existing id overwritten: %+v", input)
	}
}
