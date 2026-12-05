package generation_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func TestProgressParsingAndSyncPort(t *testing.T) {
	progress := &stubTaskProgress{}
	engine := generation.NewEngine(generation.Deps{Progress: progress})

	payload := []byte(`{"data":{"progress":"42%"}}`)
	pct, ok := generation.ProgressFromResponse(payload)
	if !ok || pct != 42 {
		t.Fatalf("ProgressFromResponse() = (%d, %v), want (42, true)", pct, ok)
	}
	engine.SyncProgress("task-1", payload)
	if progress.syncedTaskID != "task-1" || progress.syncedBody != string(payload) {
		t.Fatalf("SyncProgress did not invoke TaskProgress port: %+v", progress)
	}
}

func TestWorkflowFieldUnmarshalAndDynamicSource(t *testing.T) {
	raw := `{
		"node": "12",
		"input": "aspect_ratio",
		"class_type": "RatioNode",
		"defaultValue": "16:9",
		"isRequired": true
	}`
	var field generation.WorkflowField
	if err := json.Unmarshal([]byte(raw), &field); err != nil {
		t.Fatalf("UnmarshalJSON error = %v", err)
	}
	if field.NodeID != "12" || field.FieldName != "aspect_ratio" || field.Source != "aspectRatio" || !field.Required || field.ID != "12::aspect_ratio" {
		t.Fatalf("unexpected unmarshaled WorkflowField: %+v", field)
	}
}

func TestErrorsAndBusinessFailureClassification(t *testing.T) {
	httpErr := generation.HTTPError{StatusCode: http.StatusUnauthorized, Body: `{"message":"requested resource not granted"}`}
	if httpErr.Error() != generation.VolcengineSpeechResourceDeniedMessage {
		t.Fatalf("HTTPError.Error() = %q", httpErr.Error())
	}
	code, msg, failed := generation.ResponseBusinessFailure([]byte(`{"code":0}` + "\n" + `{"code":4001,"message":"bad input"}`))
	if !failed || code != "4001" || msg != "bad input" {
		t.Fatalf("ResponseBusinessFailure = (%q, %q, %v)", code, msg, failed)
	}
}

func TestApplyProtocolAuthSigning(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://bedrock-runtime.us-east-1.amazonaws.com/model/invoke", strings.NewReader(`{"hello":"world"}`))
	err := generation.ApplyProtocolAuth(req, generation.Config{
		APIKey:    "AKIAIOSFODNN7EXAMPLE",
		SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
	}, protocol.ManifestAuth{
		Type:        "aws-sigv4",
		Field:       "apiKey",
		SecretField: "secretKey",
		Service:     "bedrock",
	})
	if err != nil {
		t.Fatalf("ApplyProtocolAuth(aws-sigv4) error = %v", err)
	}
	if !strings.HasPrefix(req.Header.Get("Authorization"), "AWS4-HMAC-SHA256 ") {
		t.Fatalf("missing AWS SigV4 Authorization header: %q", req.Header.Get("Authorization"))
	}
}
