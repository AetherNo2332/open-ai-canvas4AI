package agentreceipt

import (
	"encoding/json"
	"strings"
	"testing"

	"yingce/backend/internal/canvascommand/execute"
)

func TestWriteFamilyKeepsOnlyDoneAndRequiredIDs(t *testing.T) {
	registry := DefaultRegistry()
	value := map[string]any{
		"nodeId": "image-7", "summary": "已修改正文", "output": strings.Repeat("x", 2000),
		"previewOmitted": true, "applied": true,
	}
	projected := registry.Project("canvas_apply_ops", value).(map[string]any)
	if projected["done"] != true || projected["nodeId"] != "image-7" {
		t.Fatalf("写工具成功只回 done + 必要 ID：%+v", projected)
	}
	for _, key := range []string{"summary", "output", "applied", "previewOmitted"} {
		if _, ok := projected[key]; ok {
			t.Fatalf("写工具成功回执残留 %q：%+v", key, projected)
		}
	}
	if raw, _ := json.Marshal(projected); len(raw) > 160 {
		t.Fatalf("写工具成功回执超出长度预算：%d bytes %s", len(raw), raw)
	}
}

func TestWriteFamilyFailureKeepsOnlyShortError(t *testing.T) {
	projected := DefaultRegistry().Project("canvas_undo", map[string]any{
		"error": "没有可撤销的变更", "errorClass": "state_conflict", "requiredAction": "reread",
		"guidance": strings.Repeat("长引导", 100),
	}).(map[string]any)
	if projected["err"] != "没有可撤销的变更" {
		t.Fatalf("写工具失败只回短因：%+v", projected)
	}
	if len(projected) != 1 {
		t.Fatalf("写工具失败回执不应携带分类/引导：%+v", projected)
	}
}

func TestCompoundReceiptKeepsOutputButAnchorsFirstError(t *testing.T) {
	success := map[string]any{"output": "line1\nline2", "steps": []any{map[string]any{"status": "ok"}}}
	projected := DefaultRegistry().Project("canvas", success).(map[string]any)
	if projected["output"] != "line1\nline2" {
		t.Fatalf("复合命令成功保留读取输出：%+v", projected)
	}

	failed := map[string]any{
		"output": "", "steps": []any{
			map[string]any{"command": "cat a.txt", "status": "ok"},
			map[string]any{"command": "edit b.txt x", "status": "error", "error": "字段只读"},
		},
		"error": "字段只读",
	}
	anchored := DefaultRegistry().Project("canvas", failed).(map[string]any)
	if anchored["err"] != "字段只读" || anchored["stepIndex"] != 2 || anchored["step"] != "edit b.txt x" {
		t.Fatalf("复合命令失败缺少首错步锚点：%+v", anchored)
	}
	if raw, _ := json.Marshal(anchored); len(raw) > 600 {
		t.Fatalf("复合失败回执超出长度预算：%d bytes", len(raw))
	}
}

func TestNewReceiptProjectorSplitsFieldEnvelope(t *testing.T) {
	output := "已创建 ./text-1（text-1）\n" + NewFieldMarker + `{"fields":[{"name":"content.txt","explicit":true},{"name":"title","value":"不应出现"},{"name":"style.txt","value":"默认值"}]}`
	receipt := execute.Receipt{Output: output, Steps: []execute.OpResult{{Name: "new", Source: "new text 标题", Status: "ok", Output: output}}}
	projected := DefaultRegistry().Project("canvas", receipt).(map[string]any)
	if strings.Contains(stringValue(projected["output"]), NewFieldMarker) {
		t.Fatalf("字段信封泄漏到模型回执：%v", projected["output"])
	}
	if got := stringSlice(projected["writtenFields"]); len(got) != 1 || got[0] != "content.txt" {
		t.Fatalf("显式字段清单错误：%v", projected["writtenFields"])
	}
	defaults := stringSlice(projected["defaultFields"])
	if len(defaults) != 1 || !strings.HasPrefix(defaults[0], "style.txt=") {
		t.Fatalf("默认字段清单错误：%v", projected["defaultFields"])
	}
}
