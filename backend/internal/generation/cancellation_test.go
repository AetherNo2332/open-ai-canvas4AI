package generation_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/protocol"
)

func TestEngineCancellationSupportsBuiltInAndDeclarative(t *testing.T) {
	manifest := `{
		"apiVersion": "yingce.plugin/v1",
		"id": "synthetic-detached-cancel",
		"name": "Detached Cancel",
		"version": "1.0.0",
		"author": "Test",
		"documentation": "# Detached Cancel",
		"contributes": {
			"providers": [{
				"id": "synthetic-detached-cancel",
				"label": "Detached Cancel",
				"capabilities": ["video"],
				"scopes": ["canvas"],
				"detachedPolling": true,
				"auth": {"type": "bearer", "field": "apiKey"},
				"create": {"method": "POST", "path": "/tasks", "fields": {"prompt": "request.prompt"}},
				"poll": {"method": "GET", "path": "/tasks/{{taskId}}"},
				"cancel": {"method": "POST", "path": "/tasks/{{taskId}}/cancel"},
				"response": {
					"taskIdPaths": ["id"],
					"statusPaths": ["status"],
					"statusMap": {"cancelled": ["cancelled"], "succeeded": ["succeeded"], "failed": ["failed"], "processing": ["running"]},
					"resultPaths": ["video_url"],
					"resultKind": "video"
				}
			}]
		}
	}`
	providers, err := protocol.LoadInstalledProviders(json.RawMessage(manifest), nil)
	if err != nil {
		t.Fatalf("LoadInstalledProviders() error = %v", err)
	}
	registry, err := protocol.NewRegistry(providers...)
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}

	var calledMethods []string
	var calledPaths []string
	transport := &stubTransport{
		handler: func(req *http.Request) ([]byte, string, error) {
			calledMethods = append(calledMethods, req.Method)
			calledPaths = append(calledPaths, req.URL.Path)
			if strings.HasSuffix(req.URL.Path, "/cancel") {
				return []byte(`{"ok":true}`), "application/json", nil
			}
			return []byte(`{"status":"cancelled"}`), "application/json", nil
		},
	}

	engine := generation.NewEngine(generation.Deps{Transport: transport, Registry: registry})
	if !engine.SupportsCancellation(context.Background(), "synthetic-detached-cancel") {
		t.Fatal("expected declarative detached plugin to support cancellation")
	}
	if !engine.SupportsCancellation(context.Background(), "gemini-veo") {
		t.Fatal("expected gemini-veo to support built-in cancellation")
	}

	input := generation.Input{
		Mode: "video",
		Config: generation.Config{
			InterfaceType: "synthetic-detached-cancel",
			BaseURL:       "https://api.example.com",
			APIKey:        "sk-cancel",
			Model:         "vid-1",
		},
	}
	if err := engine.CancelProviderTask(context.Background(), input, "prov-99"); err != nil {
		t.Fatalf("CancelProviderTask() error = %v", err)
	}
	outcome, status, err := engine.QueryProviderCancellation(context.Background(), input, "prov-99")
	if err != nil {
		t.Fatalf("QueryProviderCancellation() error = %v", err)
	}
	if outcome != generation.CancellationConfirmed || status != "cancelled" {
		t.Fatalf("QueryProviderCancellation() = (%q, %q), want (confirmed, cancelled)", outcome, status)
	}
	if len(calledPaths) != 2 || !strings.HasSuffix(calledPaths[0], "/tasks/prov-99/cancel") || !strings.HasSuffix(calledPaths[1], "/tasks/prov-99") {
		t.Fatalf("unexpected paths called: %v %v", calledMethods, calledPaths)
	}
}

func TestEngineQueryGeminiCancellationPreservesOperationError(t *testing.T) {
	transport := &stubTransport{
		handler: func(req *http.Request) ([]byte, string, error) {
			return []byte(`{"done":true,"error":{"code":1,"message":"Operation cancelled"}}`), "application/json", nil
		},
	}
	engine := generation.NewEngine(generation.Deps{Transport: transport})
	outcome, status, err := engine.QueryProviderCancellation(context.Background(), generation.Input{
		Config: generation.Config{
			InterfaceType: "gemini-veo",
			BaseURL:       "https://generativelanguage.googleapis.com",
			APIKey:        "test-key",
		},
	}, "operations/video-1")
	if err != nil {
		t.Fatalf("QueryProviderCancellation() error = %v", err)
	}
	if outcome != generation.CancellationConfirmed || status != "cancelled" {
		t.Fatalf("QueryProviderCancellation() = (%q, %q), want (confirmed, cancelled)", outcome, status)
	}
}
