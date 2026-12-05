package agentreceipt

// canvas new 回执投影：把 new 落点写入 output 的内部字段信封拆成
// writtenFields / defaultFields，正文与显式值不再回显给模型（避免重复计费）。
// 这是回执层里最重的一块专用投影，因此下沉到独立契约包。

import (
	"encoding/json"
	"strings"

	"yingce/backend/internal/canvascommand/execute"
)

// NewFieldMarker 标识 output 末尾的字段信封；模型回执里不会出现这行。
const NewFieldMarker = "@@canvas-new-fields@@"

// NewFieldReceiptRunes 是 Agent 视界单个默认字段值的截断长度。
const NewFieldReceiptRunes = 60

type newFieldEntry struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	Explicit bool   `json:"explicit,omitempty"`
}

type newFieldEnvelope struct {
	Fields []newFieldEntry `json:"fields"`
}

// NewReceiptProjector 只认 canvas 命令回执：把 new 的内部字段信封投影成
// writtenFields / defaultFields。没带信封的回执交回通用链路。
func NewReceiptProjector() Projector {
	return projectNewReceipt
}

func projectNewReceipt(toolName string, value any) (any, bool) {
	if toolName != "canvas" {
		return nil, false
	}
	switch typed := value.(type) {
	case execute.Receipt:
		out := NewReceiptMap(map[string]any{}, typed.Output)
		out["steps"] = projectNewStepValue(typed.Steps)
		if typed.Summary != "" {
			out["summary"] = typed.Summary
		}
		if typed.Error != "" {
			out["error"] = typed.Error
		}
		return out, true
	case *execute.Receipt:
		if typed == nil {
			return nil, false
		}
		return projectNewReceipt(toolName, *typed)
	case map[string]any:
		output, _ := typed["output"].(string)
		steps := typed["steps"]
		if !NewReceiptHasEnvelope(output) && !NewReceiptHasEnvelope(steps) {
			return nil, false
		}
		out := make(map[string]any, len(typed)+2)
		for key, item := range typed {
			if key != "output" && key != "steps" {
				out[key] = item
			}
		}
		out = NewReceiptMap(out, output)
		if _, exists := typed["steps"]; exists {
			out["steps"] = projectNewStepValue(steps)
		}
		return out, true
	default:
		return nil, false
	}
}

// NewReceiptMap 把一条 output 拆成「首行 + writtenFields + defaultFields」。
func NewReceiptMap(out map[string]any, output string) map[string]any {
	projected, written, defaults := NewReceiptFields(output)
	out["output"] = projected
	if len(written) > 0 {
		out["writtenFields"] = written
	}
	if len(defaults) > 0 {
		out["defaultFields"] = defaults
	}
	return out
}

// NewReceiptFields 剥掉输出里的内部信封，返回面向模型的首行与两份清单。
func NewReceiptFields(output string) (string, []string, []string) {
	var written, defaults []string
	kept := make([]string, 0, 1)
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, NewFieldMarker) {
			kept = append(kept, line)
			continue
		}
		envelope := newFieldEnvelope{}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, NewFieldMarker)), &envelope); err != nil {
			continue
		}
		for _, field := range envelope.Fields {
			name := strings.TrimSpace(field.Name)
			if name == "" || name == "title" || strings.HasPrefix(name, "title.") || strings.Contains(name, "=") {
				continue
			}
			if field.Explicit {
				written = append(written, name)
				continue
			}
			value := strings.TrimSpace(strings.ReplaceAll(field.Value, "\r", ""))
			value = strings.ReplaceAll(value, "\n", " / ")
			if value == "" {
				continue
			}
			defaults = append(defaults, name+"="+truncate(value, NewFieldReceiptRunes))
		}
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), written, defaults
}

// NewReceiptHasEnvelope 递归报告值里是否带 new 字段信封。
func NewReceiptHasEnvelope(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.Contains(typed, NewFieldMarker)
	case execute.Receipt:
		return NewReceiptHasEnvelope(typed.Output) || NewReceiptHasEnvelope(typed.Steps)
	case map[string]any:
		for _, item := range typed {
			if NewReceiptHasEnvelope(item) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if NewReceiptHasEnvelope(item) {
				return true
			}
		}
	case []execute.OpResult:
		for _, item := range typed {
			if NewReceiptHasEnvelope(item.Output) {
				return true
			}
		}
	}
	return false
}

// projectNewStepValue 递归投影 program 批量回执：steps 里可能是结构体、
// map 或嵌套 result，不能只裁顶层。
func projectNewStepValue(value any) any {
	switch typed := value.(type) {
	case execute.OpResult:
		entry := map[string]any{"name": typed.Name, "status": typed.Status}
		if !NewReceiptHasEnvelope(typed.Output) {
			entry["command"] = typed.Source
		}
		entry = NewReceiptMap(entry, typed.Output)
		if typed.Error != "" {
			entry["error"] = typed.Error
		}
		return entry
	case []execute.OpResult:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = projectNewStepValue(item)
		}
		return out
	case map[string]any:
		hasEnvelope := NewReceiptHasEnvelope(typed["output"]) || NewReceiptHasEnvelope(typed["result"])
		out := make(map[string]any, len(typed)+2)
		for key, item := range typed {
			if hasEnvelope && (key == "command" || key == "source") {
				continue
			}
			switch key {
			case "output":
				out = NewReceiptMap(out, stringValue(item))
			case "result":
				out[key] = projectNewStepValue(item)
			default:
				out[key] = item
			}
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for index, item := range typed {
			out[index] = projectNewStepValue(item)
		}
		return out
	default:
		return value
	}
}
