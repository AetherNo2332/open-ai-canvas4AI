// Package agentreceipt 是 Cloud Agent 工具回执的契约层（L1）。
//
// 它只回答"给模型看什么"：按工具族决定极简回执形态，并把最重的投影规则
// 收在可委托的注册表里。令牌脱敏、隐藏字段、陈旧语义改写、事件/CLI 同源
// 序列化仍是 app 侧 L2 安全网关的职责，本包不做安全判定。
package agentreceipt

import (
	"strings"
	"unicode/utf8"
)

// Family 是工具的语义族；族决定成功/失败回执的最小形态。
type Family uint8

const (
	// FamilyUnchanged 保留既有回执：信息获取、过程语义与需要结构化步骤的复合命令。
	FamilyUnchanged Family = iota
	// FamilyWrite 是简单写 CRUD：成功只回 done + 后续必须引用的最小 ID。
	FamilyWrite
	// FamilyCompound 是复合命令：成功保留结构化输出（其中可能含读取结果），
	// 失败附带最小首错步定位锚点。
	FamilyCompound
)

// writeTools 是"副作用确认"型工具。新增写工具时只在这里登记，不再按名单
// 在投影出口补 applied/outcome。
var writeTools = map[string]bool{
	"canvas_apply_ops":        true,
	"canvas_undo":             true,
	"canvas_redo":             true,
	"canvas_bind_asset":       true,
	"canvas_arrange_nodes":    true,
	"canvas_edit_batch_table": true,
	"canvas_create_character": true,
	"canvas_build_board":      true,
	"shortplay_asset":         true,
	"conversation_create":     true,
	"conversation_send":       true,
}

// compoundTools 是同一次调用内串多个原子动作的工具。
var compoundTools = map[string]bool{
	"canvas": true,
}

// Classify 返回工具所属回执族。
func Classify(toolName string) Family {
	if compoundTools[toolName] {
		return FamilyCompound
	}
	if writeTools[toolName] {
		return FamilyWrite
	}
	return FamilyUnchanged
}

// Projector 是把一条结果投影成模型视界的规则。handled=false 表示该规则
// 不认识这条结果，交给下一条规则 / 通用递归。
type Projector func(toolName string, value any) (any, bool)

// Registry 是全部投影规则的委托注册表；新增/调整规则只加改这里。
type Registry struct {
	projectors []Projector
}

// NewRegistry 按顺序装配投影规则。
func NewRegistry(projectors ...Projector) *Registry {
	return &Registry{projectors: projectors}
}

// DefaultRegistry 是运行时使用的唯一注册表。
func DefaultRegistry() *Registry {
	return NewRegistry(NewReceiptProjector())
}

// Delegate 只执行委托投影（不套工具族契约），供 L2 网关在脱敏前把
// 强类型回执转成可递归清洗的中性结构。
func (r *Registry) Delegate(toolName string, value any) any {
	if r == nil {
		return value
	}
	for _, projector := range r.projectors {
		if projected, handled := projector(toolName, value); handled {
			return projected
		}
	}
	return value
}

// Project 先走委托投影，再按工具族收口回执形态。
func (r *Registry) Project(toolName string, value any) any {
	if r != nil {
		for _, projector := range r.projectors {
			if projected, handled := projector(toolName, value); handled {
				value = projected
				break
			}
		}
	}
	switch Classify(toolName) {
	case FamilyWrite:
		if errText := ErrorText(value); errText != "" {
			return map[string]any{"err": errText}
		}
		return MinimalDone(value)
	case FamilyCompound:
		return compoundReceipt(value)
	default:
		return value
	}
}

// ErrorText 从回执里取已脱敏的短错误；没有错误返回空串。
func ErrorText(value any) string {
	fields, ok := value.(map[string]any)
	if !ok {
		return ""
	}
	for _, key := range []string{"err", "message", "error"} {
		text := strings.TrimSpace(stringValue(fields[key]))
		if text == "" {
			continue
		}
		return truncate(strings.ReplaceAll(strings.ReplaceAll(text, "\r", " "), "\n", " "), 200)
	}
	return ""
}

// MinimalDone 只保留"已执行"与后续必须引用的最小 ID 白名单。
func MinimalDone(value any) map[string]any {
	done := map[string]any{"done": true}
	fields, ok := value.(map[string]any)
	if !ok {
		return done
	}
	for _, key := range []string{"nodeId", "batchId", "taskId", "sessionId", "generationId"} {
		if id := strings.TrimSpace(stringValue(fields[key])); id != "" {
			done[key] = id
		}
	}
	for _, key := range []string{"nodeIds", "createdNodeIds"} {
		ids := stringSlice(fields[key])
		if len(ids) > 0 {
			done["nodeIds"] = ids
		}
	}
	return done
}

// compoundReceipt 保留复合命令的成功结构（可能含读取输出），失败补首错步锚点。
func compoundReceipt(value any) any {
	fields, ok := value.(map[string]any)
	if !ok {
		return value
	}
	errText := ErrorText(value)
	if errText == "" {
		return value
	}
	receipt := make(map[string]any, len(fields)+3)
	for key, item := range fields {
		if key == "err" || key == "error" {
			continue
		}
		receipt[key] = item
	}
	receipt["err"] = errText
	if index, step, ok := FirstErrorStep(fields["steps"]); ok {
		receipt["stepIndex"] = index
		if step != "" {
			receipt["step"] = step
		}
	}
	return receipt
}

// FirstErrorStep 在逐步回执里找第一条失败：返回 1 起的步号与短命令原文。
func FirstErrorStep(steps any) (int, string, bool) {
	list, ok := steps.([]any)
	if !ok {
		return 0, "", false
	}
	for index, item := range list {
		fields, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(stringValue(fields["status"])) != "error" {
			continue
		}
		return index + 1, truncate(strings.TrimSpace(stringValue(fields["command"])), 120), true
	}
	return 0, "", false
}

func stringValue(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func stringSlice(value any) []string {
	switch typed := value.(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text := strings.TrimSpace(stringValue(item)); text != "" {
				out = append(out, text)
			}
		}
		return out
	default:
		return nil
	}
}

func truncate(text string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "..."
}
