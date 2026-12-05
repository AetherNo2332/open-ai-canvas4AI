package task

import (
	"errors"
	"testing"

	"yingce/backend/internal/platform"
)

type admissionStubHost struct {
	ecommerce bool
	features  []string
}

func (h *admissionStubHost) EcommerceProjectOwned(string, string, string) (bool, error) {
	return h.ecommerce, nil
}

func (h *admissionStubHost) RequireFeature(name string) error {
	h.features = append(h.features, name)
	return nil
}

func TestRequireGenerationFeaturesRejectsUnboundEcommerceTask(t *testing.T) {
	err := RequireGenerationFeatures(&admissionStubHost{}, "user", "", "canvas_text", "", "", map[string]any{
		"metadata": map[string]any{"source": "ecommerce-agent"},
	})
	var life *LifecycleError
	if !errors.As(err, &life) || life.Status != 400 {
		t.Fatalf("unbound ecommerce task = %v", err)
	}
}

func TestRequireGenerationFeaturesSelectsWorkbenchGate(t *testing.T) {
	host := &admissionStubHost{}
	err := RequireGenerationFeatures(host, "user", "", "canvas_image", "", "", map[string]any{
		"mode": "image", "metadata": map[string]any{"source": "workbench", "workbenchKind": "image"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(host.features) != 1 || host.features[0] != platform.FeatureImageWorkbench {
		t.Fatalf("image gate = %v", host.features)
	}
	video := &admissionStubHost{}
	err = RequireGenerationFeatures(video, "user", "", "video_t2v", "", "video", map[string]any{"mode": "video"})
	if err != nil {
		t.Fatal(err)
	}
	if len(video.features) != 1 || video.features[0] != platform.FeatureVideoWorkbench {
		t.Fatalf("video gate = %v", video.features)
	}
}

func TestRequireGenerationFeaturesKeepsEcommerceVideoGate(t *testing.T) {
	host := &admissionStubHost{ecommerce: true}
	err := RequireGenerationFeatures(host, "user", "project-1", "canvas_video", "", "", map[string]any{
		"metadata": map[string]any{"source": "ecommerce-agent", "ecommerceProjectId": "project-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{platform.FeatureEcommerce, platform.FeatureEcommerceVideo, platform.FeatureVideoWorkbench}
	if len(host.features) != len(want) {
		t.Fatalf("ecommerce video gates = %v", host.features)
	}
	for index := range want {
		if host.features[index] != want[index] {
			t.Fatalf("ecommerce video gates = %v", host.features)
		}
	}
}
