// Package plan 定义可 JSON 序列化的计划、原子操作与恢复游标。
//
// PlanState 只保存稳定 op-N 身份 / 游标 / 状态 / 错误 / 逐项决策，
// 刻意不保存 Result：4AI 原子回执里带 revision，把它写进持久化状态等于让版本令牌回流。
// 这些字段随 StateJSON 落盘，但不进 state.Calls，因此不破坏 piSameCalls 逐字校验。
package plan

import (
	"encoding/json"
	"strings"
)

// Op 是一条可独立寻址、可独立回执的原子操作。
type Op struct {
	ID        string          `json:"id"`
	ParentID  string          `json:"parentId,omitempty"`
	StepIndex int             `json:"stepIndex"`
	Name      string          `json:"name"`
	Source    string          `json:"source"`
	Args      []string        `json:"args,omitempty"`
	Number    bool            `json:"number,omitempty"`
	Connector string          `json:"connector,omitempty"`
	Pipeline  []Op            `json:"pipeline,omitempty"`
	Effect    string          `json:"effect,omitempty"`
	Status    string          `json:"status,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Err       string          `json:"err,omitempty"`
	// RefOpID 指向同一计划内产出节点 ID 的前序 op（`run @new` 的编译期绑定）。
	// 绑定只在单次执行的内存态解析：BoundNodeID 由执行器从 Result 取真实 ID，
	// 不写 PlanState、不进入恢复游标，也不随任何持久化状态落盘。
	RefOpID     string `json:"refOpId,omitempty"`
	BoundNodeID string `json:"-"`
}

const (
	StatusPending = "pending"
	StatusOK      = "ok"
	StatusError   = "error"
	StatusSkipped = "skipped"
	// StatusRejected 表示逐项决策拒绝；整批放行时只跳过该 op，不置 run 终态。
	StatusRejected = "rejected"
)

// Plan 是一次工具调用编译出的有序操作集合。
type Plan struct {
	ID       string `json:"id"`
	ParentID string `json:"parentId,omitempty"`
	Source   string `json:"source,omitempty"`
	Ops      []Op   `json:"ops"`
}

// OpState 是 PlanState 里的轻量条目：只够恢复时跳过已结算的 op。
// Decision 是逐项审批决定（approve/reject）；只有执行成功后才记录结算状态。
type OpState struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Err      string `json:"err,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// PlanState 随运行检查点落盘；Cursor 指向下一条待执行的主 op 下标。
// Decisions 以稳定 op-N 为键记录逐项决策，随状态一起恢复。
type PlanState struct {
	PlanID    string            `json:"planId,omitempty"`
	Cursor    int               `json:"cursor,omitempty"`
	Status    string            `json:"status,omitempty"`
	Ops       []OpState         `json:"ops,omitempty"`
	Decisions map[string]string `json:"decisions,omitempty"`
}

// Record 记录一条 op 的结算状态；只写 ID / 状态 / 错误，不写 Result（避免令牌回流）。
func (s *PlanState) Record(id, status, errText string) {
	if s == nil {
		return
	}
	for i := range s.Ops {
		if s.Ops[i].ID == id {
			s.Ops[i].Status = status
			s.Ops[i].Err = errText
			return
		}
	}
	s.Ops = append(s.Ops, OpState{ID: id, Status: status, Err: errText})
}

func (s *PlanState) entry(id string) *OpState {
	if s == nil {
		return nil
	}
	for i := range s.Ops {
		if s.Ops[i].ID == id {
			return &s.Ops[i]
		}
	}
	return nil
}

// Decide 记录逐项审批决定；同一 op 重复决定按最后一次生效，调用方负责冲突校验。
func (s *PlanState) Decide(id, decision string) {
	if s == nil || id == "" {
		return
	}
	if s.Decisions == nil {
		s.Decisions = map[string]string{}
	}
	s.Decisions[id] = decision
	if entry := s.entry(id); entry != nil {
		entry.Decision = decision
		if decision == "reject" {
			entry.Status = StatusRejected
		}
		return
	}
	status := StatusPending
	if decision == "reject" {
		status = StatusRejected
	}
	s.Ops = append(s.Ops, OpState{ID: id, Status: status, Decision: decision})
}

// DecisionFor 返回某 op 的逐项决定；未决策返回空串。
func (s *PlanState) DecisionFor(id string) string {
	if s == nil {
		return ""
	}
	if decision, ok := s.Decisions[id]; ok {
		return decision
	}
	if entry := s.entry(id); entry != nil {
		return entry.Decision
	}
	return ""
}

// IsOpApprovalID 判断一个审批 ID 是否是模块内逐 op 决策使用的稳定 op-N。
// 逐 op 决策只记入 PlanState，不进入 4AI 单卡片审批状态机。
func IsOpApprovalID(id string) bool {
	if !strings.HasPrefix(id, "op-") {
		return false
	}
	rest := strings.TrimPrefix(id, "op-")
	if rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
