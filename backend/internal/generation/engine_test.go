package generation_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/generation"
	"yingce/backend/internal/generation/polling"
	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

type stubMediaResolver struct {
	called bool
	prefer bool
}

func (s *stubMediaResolver) HydrateGenerationMedia(_ string, input *generation.Input, preferURL bool) error {
	s.called = true
	s.prefer = preferURL
	for idx := range input.ReferenceImages {
		if input.ReferenceImages[idx].URL == "" {
			input.ReferenceImages[idx].URL = "https://cdn.example.com/hydrated.png"
		}
	}
	return nil
}

type stubTaskProgress struct {
	syncedTaskID string
	syncedBody   string
}

func (s *stubTaskProgress) SyncProviderTaskProgress(taskID string, responseBody []byte) {
	s.syncedTaskID = taskID
	s.syncedBody = string(responseBody)
}

func (s *stubTaskProgress) Log(_, _, _, _, _ string) error { return nil }

type stubTransport struct {
	handler func(req *http.Request) ([]byte, string, error)
	reqs    []*http.Request
}

func (s *stubTransport) Do(_ context.Context, req *http.Request) ([]byte, string, error) {
	s.reqs = append(s.reqs, req)
	return s.handler(req)
}

func (s *stubTransport) DoWithConsumer(ctx context.Context, req *http.Request, _ func(string, []byte)) ([]byte, string, error) {
	return s.Do(ctx, req)
}

func (s *stubTransport) DownloadExternal(_ context.Context, _ generation.Config, rawURL string) ([]byte, string, error) {
	return []byte("video-bytes:" + rawURL), "video/mp4", nil
}

func (s *stubTransport) DownloadBinary(_ context.Context, _ generation.Config, path string) ([]byte, string, error) {
	return []byte("binary:" + path), "application/octet-stream", nil
}

type stubLifecycle struct {
	resumedID    string
	detachedID   string
	terminalErrs []generation.TerminalError
}

func (s *stubLifecycle) ResumedProviderRequestID(_ context.Context) string { return s.resumedID }
func (s *stubLifecycle) SubmissionKey(_ context.Context) string            { return "sub-key-1" }
func (s *stubLifecycle) RecordDetachedProviderTask(_ context.Context, providerTaskID string, _ time.Time) error {
	s.detachedID = providerTaskID
	return nil
}
func (s *stubLifecycle) RecordTerminalFailure(_ context.Context, err generation.TerminalError) {
	s.terminalErrs = append(s.terminalErrs, err)
}
func (s *stubLifecycle) RecoverProtocolMedia(_ context.Context, _ generation.Config, _ string, _ []protocol.MediaReference) (map[string]interface{}, bool, error) {
	return nil, false, nil
}
func (s *stubLifecycle) DefaultVideoPollPolicy() polling.Policy {
	return polling.Policy{
		InitialDelay:          0,
		Interval:              time.Millisecond,
		MaxNotFoundMisses:     1,
		MaxMalformedResponses: 1,
		MaxDownloadTries:      1,
		RetryTransient:        false,
		Sleep:                 func(context.Context, time.Duration) error { return nil },
		Translate:             generation.TranslatePollError,
	}
}

func TestGenerationPackageHasEngineAndOfficialRegistry(t *testing.T) {
	engine := generation.NewEngine(generation.Deps{})
	if engine == nil {
		t.Fatal("NewEngine returned nil")
	}
	if name, ok := generation.OfficialDeclarativeImageInterface("openai-image"); !ok || name == "" {
		t.Fatalf("openai-image whitelist = %q %v", name, ok)
	}
	registry := generation.LoadOfficialFallbackRegistry()
	if registry == nil {
		t.Fatal("LoadOfficialFallbackRegistry returned nil")
	}
}

func TestEngineValidatePreFlightAndInterfaceChecks(t *testing.T) {
	emptyReg, _ := protocol.NewRegistry()
	engine := generation.NewEngine(generation.Deps{Registry: emptyReg})

	err := engine.ValidatePreFlight(context.Background(), generation.Input{
		Mode: "image",
		Config: generation.Config{
			BaseURL:       "https://api.example.com",
			APIKey:        "sk-test",
			Model:         "img-1",
			InterfaceType: "missing-plugin",
		},
	})
	if err == nil || !strings.Contains(err.Error(), "未安装") {
		t.Fatalf("expected missing plugin error, got %v", err)
	}

	engineOfficial := generation.NewEngine(generation.Deps{})
	if err := engineOfficial.ValidateInterface("image", string(model.ChannelInterfaceGeminiImage)); err != nil {
		t.Fatalf("ValidateInterface(gemini-image) error = %v", err)
	}
	if err := engineOfficial.ValidateInterface("audio", string(model.ChannelInterfaceGeminiImage)); err == nil {
		t.Fatal("expected unsupported capability error for audio on gemini-image")
	}
}

func TestEngineExecuteRunsDeclarativeFlowEndToEnd(t *testing.T) {
	manifest := `{
		"apiVersion": "yingce.plugin/v1",
		"id": "synthetic-engine-video",
		"name": "Synthetic Video",
		"version": "1.0.0",
		"author": "Test",
		"documentation": "# Synthetic Video",
		"contributes": {
			"providers": [{
				"id": "synthetic-engine-video",
				"label": "Synthetic Video",
				"capabilities": ["video"],
				"scopes": ["canvas"],
				"auth": {"type": "bearer", "field": "apiKey"},
				"create": {"method": "POST", "path": "/videos", "fields": {"model": "request.model", "prompt": "request.prompt"}},
				"poll": {"method": "GET", "path": "/videos/{{taskId}}"},
				"response": {
					"taskIdPaths": ["id"],
					"statusPaths": ["status"],
					"statusMap": {"succeeded": ["succeeded"], "failed": ["failed"], "processing": ["running"]},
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

	mediaResolver := &stubMediaResolver{}
	lifecycle := &stubLifecycle{}
	transport := &stubTransport{
		handler: func(req *http.Request) ([]byte, string, error) {
			if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/videos") {
				return []byte(`{"id":"job-123"}`), "application/json", nil
			}
			if req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/videos/job-123") {
				return []byte(`{"status":"succeeded","video_url":"https://cdn.example.com/out.mp4"}`), "application/json", nil
			}
			return nil, "", errors.New("unexpected request: " + req.Method + " " + req.URL.String())
		},
	}

	engine := generation.NewEngine(generation.Deps{
		Media:     mediaResolver,
		Transport: transport,
		Lifecycle: lifecycle,
		Registry:  registry,
	})

	rawInput, _ := json.Marshal(generation.Input{
		Mode:   "video",
		Prompt: "a cat running",
		ReferenceImages: []generation.Media{
			{ID: "img-1", StorageKey: "resource:r1"},
		},
		Config: generation.Config{
			InterfaceType: "synthetic-engine-video",
			BaseURL:       "https://api.example.com",
			APIKey:        "sk-test",
			Model:         "vid-v1",
		},
	})

	result, err := engine.Execute(context.Background(), generation.ExecuteRequest{
		UserID:   "user-1",
		TaskType: "canvas_video",
		RawInput: string(rawInput),
	})
	if err != nil {
		t.Fatalf("Engine.Execute() error = %v", err)
	}
	if !mediaResolver.called {
		t.Fatal("expected MediaResolver to be invoked")
	}
	if result["mode"] != "video" {
		t.Fatalf("result mode = %#v, want video", result["mode"])
	}
	if len(transport.reqs) != 2 {
		t.Fatalf("transport request count = %d, want 2", len(transport.reqs))
	}
	if got := transport.reqs[0].Header.Get("Authorization"); got != "Bearer sk-test" {
		t.Fatalf("Authorization = %q, want Bearer sk-test", got)
	}
	bodyBytes, _ := io.ReadAll(transport.reqs[0].Body)
	if !strings.Contains(string(bodyBytes), "a cat running") {
		t.Fatalf("create body missing prompt: %s", string(bodyBytes))
	}
}
