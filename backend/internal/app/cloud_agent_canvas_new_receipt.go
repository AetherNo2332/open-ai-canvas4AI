// canvas new 回执的字段来源报告：只把字段清单交给统一回执出口，不在结果类型上做投影。
//
// 设计动机（2026-11-26 用户裁决）：原回执把 document.Render 的整份文档回给模型，
// 同一份字节付两次钱；而且渲染器读 canonical 契约键，与模型 cat 字段文件看到的
// 语义值不是同一套。这里改为在 new 落点用 cat / ls -l 同一个字段渲染器收集清单，
// 再由 cloudAgentScrubModelToolResult 的 projector 表决定 Agent 看到什么：
// 显式字段只报名字，服务端默认报「名字=值」（60 rune 截断），标题与正文不进清单。
//
// 信封是源与投影层之间的内部协议：显式值根本不写入信封（回显纯属重复计费），
// 默认值仅带一个内部上限以内的副本，Agent 视界的 60 rune 规则只在 projector 里。
package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"yingce/backend/internal/agentreceipt"
	"yingce/backend/internal/canvas/capability"
	"yingce/backend/internal/repository"
)

// canvasNewFieldReceiptRunes 是 Agent 视界单个默认字段值的截断长度（契约层口径）。
const canvasNewFieldReceiptRunes = agentreceipt.NewFieldReceiptRunes

// canvasNewFieldSourceValueRunes 是内部信封携带默认值的上限，不是显示规则：
// 显示口径的 60 rune 截断在 projector 表里收口。
const canvasNewFieldSourceValueRunes = 240

// canvasNewReceiptMarker 标识 output 末尾的字段信封；模型回执里不会出现这行。
const canvasNewReceiptMarker = agentreceipt.NewFieldMarker

type canvasNewFieldEntry struct {
	Name     string `json:"name"`
	Value    string `json:"value,omitempty"`
	Explicit bool   `json:"explicit,omitempty"`
}

type canvasNewFieldEnvelope struct {
	Fields []canvasNewFieldEntry `json:"fields"`
}

// canvasNewFieldReport 按 ls -l 的字段文件口径收集新节点的字段来源。
// 只读字段（未标记 Writable/Editable）与 title 都不进清单：title 由外层回执表达，
// 只读字段不是 Agent 在这次 new 里写入或服务端替它默认填的。
func canvasNewFieldReport(repo *repository.Repository, userID string, descriptor capability.Descriptor, node map[string]any, explicit map[string]bool) canvasNewFieldEnvelope {
	projection := newCanvasNodeFieldProjection(repo, userID)
	entry := canvasShellNode{
		ID: stringValue(node["id"]), Node: node, Descriptor: descriptor,
		Known: true, Projection: projection,
	}
	envelope := canvasNewFieldEnvelope{Fields: make([]canvasNewFieldEntry, 0)}
	for _, file := range canvasShellFieldIndex(entry, projection) {
		if !file.Writable || file.Key == "title" || file.Product != nil || file.Schema {
			continue
		}
		text, ok := canvasShellFieldFileText(entry, file, userID, projection)
		if !ok {
			continue
		}
		text = strings.TrimSpace(strings.ReplaceAll(text, "\r", ""))
		if text == "" || text == "（空）" {
			continue
		}
		item := canvasNewFieldEntry{Name: file.Name, Explicit: explicit[file.Key]}
		if !item.Explicit {
			// 显式值不进内部信封；默认值只留一个受控副本，供 projector 截断后显示。
			item.Value = truncateRunes(strings.ReplaceAll(text, "\n", " / "), canvasNewFieldSourceValueRunes)
		}
		envelope.Fields = append(envelope.Fields, item)
	}
	return envelope
}

// canvasNewExplicitKeys 报告本次 new 显式指定的契约键：heredoc / --prompt 的正文
// 由 descriptor.Metadata 写入这些正文位，字段文件按类型取其中之一显示。
func canvasNewExplicitKeys(body string) map[string]bool {
	keys := make(map[string]bool, 3)
	if strings.TrimSpace(body) != "" {
		for _, key := range []string{"content", "prompt", "composerContent"} {
			keys[key] = true
		}
	}
	return keys
}

// canvasNewReceiptOutput 保留「已创建 path（nodeId）」首行（path 继续承担 nodeId 的
// 不变量接管），把字段清单放进内部信封；document.Render 正文不再进回执。
func canvasNewReceiptOutput(path, nodeID string, envelope canvasNewFieldEnvelope) string {
	payload, err := json.Marshal(envelope)
	if err != nil {
		return fmt.Sprintf("已创建 %s（%s）", path, nodeID)
	}
	return fmt.Sprintf("已创建 %s（%s）\n%s%s", path, nodeID, canvasNewReceiptMarker, string(payload))
}
