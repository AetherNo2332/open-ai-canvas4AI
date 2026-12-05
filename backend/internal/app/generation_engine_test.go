package app

import "testing"

func TestGenerationEngineWiresFallbackRegistry(t *testing.T) {
	service := &Service{}
	engine := service.GenerationEngine()
	if engine == nil || engine.ProtocolRegistry() == nil {
		t.Fatalf("engine = %#v", engine)
	}
	if again := service.GenerationEngine(); again != engine {
		t.Fatal("generation engine must be constructed once")
	}
	if (&Service{repo: nil}).GenerationEngine() == nil {
		t.Fatal("engine must be available for test services without repo")
	}
}
