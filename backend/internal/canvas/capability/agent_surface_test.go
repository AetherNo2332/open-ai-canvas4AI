package capability

import (
	"strings"
	"testing"
)

func TestAgentFieldExclusionsAreJustified(t *testing.T) {
	seen := map[string]bool{}
	for _, exclusion := range AgentFieldExclusions() {
		key := exclusion.Type + "|" + exclusion.Path
		if seen[key] {
			t.Fatalf("重复排除项：%s", key)
		}
		seen[key] = true
		switch exclusion.Category {
		case AgentSurfaceDisplay, AgentSurfaceServerOwned, AgentSurfaceSourceElsewhere, AgentSurfaceRequestParameter:
		default:
			t.Fatalf("%s 的类别 %q 不在四类之内", key, exclusion.Category)
		}
		if len(strings.TrimSpace(exclusion.Reason)) < 8 {
			t.Fatalf("%s 的排除理由不足以核查：%q", key, exclusion.Reason)
		}
	}
}

func TestAgentDescriptorRemovesExcludedFields(t *testing.T) {
	for _, descriptor := range BuiltinRegistry().List() {
		agent := AgentDescriptor(descriptor)
		for key, field := range agent.PatchFields {
			if agentPathExcluded(descriptor.Type, field.Path) {
				t.Fatalf("%s 的 PatchFields 仍暴露排除字段 %s (%s)", descriptor.Type, key, field.Path)
			}
		}
		for key, field := range agent.Fields {
			if agentPathExcluded(descriptor.Type, field.Path) {
				t.Fatalf("%s 的 Fields 仍暴露排除字段 %s (%s)", descriptor.Type, key, field.Path)
			}
		}
		for _, list := range [][]string{agent.SummaryFields, agent.DetailFields} {
			for _, key := range list {
				path := ""
				if field, ok := agent.Fields[key]; ok {
					path = field.Path
				} else if field, ok := agent.PatchFields[key]; ok {
					path = field.Path
				} else {
					path = "metadata." + key
				}
				if agentPathExcluded(descriptor.Type, path) {
					t.Fatalf("%s 的投影清单仍含排除字段 %s (%s)", descriptor.Type, key, path)
				}
			}
		}
	}
}

func TestAgentDescriptorKeepsSemanticFields(t *testing.T) {
	registry := BuiltinRegistry()
	cases := []struct {
		nodeType string
		keys     []string
	}{
		{"text", []string{"title", "content"}},
		{"image", []string{"title", "generationSpec"}},
		{"video", []string{"title", "generationSpec"}},
		{"audio", []string{"title", "generationSpec"}},
		{"html", []string{"title", "content"}},
		{"svg", []string{"title", "content"}},
		{"chart", []string{"title", "content"}},
	}
	for _, item := range cases {
		descriptor, ok := registry.AgentResolve(item.nodeType)
		if !ok {
			t.Fatalf("%s 未注册为 Agent 可见类型", item.nodeType)
		}
		for _, key := range item.keys {
			if _, exists := descriptor.PatchFields[key]; !exists {
				t.Errorf("%s 的 PatchFields 缺少语义字段 %s", item.nodeType, key)
			}
		}
	}
}

func TestAgentDescriptorKeepsMediaPromptDeclaration(t *testing.T) {
	registry := BuiltinRegistry()
	// 扁平镜像退役，但 generationSpec 内的声明路径必须保留。
	image, _ := registry.AgentResolve("image")
	if _, ok := image.PatchFields["content"]; ok {
		t.Fatal("image 仍暴露 metadata.composerContent 镜像")
	}
	if _, ok := image.PatchFields["prompt"]; ok {
		t.Fatal("image 仍暴露 metadata.prompt 镜像")
	}
	if _, ok := image.PatchFields["generationSpec"]; !ok {
		t.Fatal("image 丢失 generationSpec 声明路径")
	}
	// text 的 prompt 不在 shortplay 的四类排除之内，保持原样。
	text, _ := registry.AgentResolve("text")
	if _, ok := text.PatchFields["prompt"]; !ok {
		t.Fatal("text 的 prompt 被误伤")
	}
}

func TestAgentListExcludesVisualOnlyAndHiddenFields(t *testing.T) {
	for _, descriptor := range BuiltinRegistry().AgentList() {
		if descriptor.VisualOnly {
			t.Fatalf("AgentList 仍包含 VisualOnly 类型 %s", descriptor.Type)
		}
		for key, field := range descriptor.PatchFields {
			if agentPathExcluded(descriptor.Type, field.Path) {
				t.Fatalf("AgentList 的 %s 仍暴露 %s (%s)", descriptor.Type, key, field.Path)
			}
		}
	}
	// VisualOnly 只退出发现/创建清单；已有节点的解析与专用工具仍可用，但字段为空。
	frame, ok := BuiltinRegistry().AgentResolve("frame")
	if !ok {
		t.Fatal("AgentResolve 应保留已有节点解析能力")
	}
	if len(frame.PatchFields) != 0 || len(frame.Fields) != 0 {
		t.Fatal("frame 的 Agent 视图字段未清空")
	}
}
