// Package execute 按连接符与管道逐步执行计划，产出逐 op 回执。
//
// 原子动作本身不由本包实现：StepExecutor 由门面注入，最终落到 app 侧的
// 4AI 原子函数。本包只负责控制流、回执与恢复游标。
package execute

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"yingce/backend/internal/canvascommand"
	"yingce/backend/internal/canvascommand/plan"
)

// OpResult 是一条原子操作的回执。ParentID 非空表示它是管道过滤段。
type OpResult struct {
	OpID      string `json:"opId"`
	ParentID  string `json:"parentId,omitempty"`
	StepIndex int    `json:"stepIndex"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Status    string `json:"status"` // ok | error | skipped
	Output    string `json:"output,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Receipt 是一次执行的完整回执：逐条状态 + 拼接输出 + 首错。
// CreatedNodeIDs 只收本次执行内 new op 真实产出的 nodeID，供回执层做最小 ID
// 白名单；它不写 PlanState，也不参与恢复游标。
type Receipt struct {
	Output         string     `json:"output,omitempty"`
	Steps          []OpResult `json:"steps"`
	Summary        string     `json:"summary,omitempty"`
	Error          string     `json:"error,omitempty"`
	CreatedNodeIDs []string   `json:"createdNodeIds,omitempty"`
}

func (r Receipt) Err() error {
	if r.Error == "" {
		return nil
	}
	return errors.New(r.Error)
}

// StepExecutor 执行一条原子操作并返回可展示文本；input 是管道上一段输出。
type StepExecutor func(ctx context.Context, op plan.Op, input string) (string, error)

// Runner 是计划执行器；Execute 由门面注入，Runner 不接触任何原子函数。
type Runner struct {
	Execute StepExecutor
}

// ShouldRun 按连接符与前一步成败决定是否执行当前步。skipped 不改变 previousFailed，
// 因此 `a && b || c` 里 a 失败时 b 跳过、c 仍会执行。
func ShouldRun(connector string, previousFailed bool) bool {
	switch connector {
	case canvascommand.ConnectorAnd:
		return !previousFailed
	case canvascommand.ConnectorOr:
		return previousFailed
	default:
		return true
	}
}

// Run 执行计划；state 非空时从 Cursor 恢复，已结算的 op 不再重复执行。
func (r *Runner) Run(ctx context.Context, p *plan.Plan, state *plan.PlanState) (Receipt, *plan.PlanState, error) {
	if p == nil || len(p.Ops) == 0 {
		receipt := Receipt{Steps: []OpResult{}}
		return receipt, state, errors.New("命令没有编译出任何操作；这是服务端缺陷，请报告")
	}
	if state == nil {
		state = &plan.PlanState{PlanID: p.ID}
	}
	if state.PlanID == "" {
		state.PlanID = p.ID
	}
	completed := make(map[string]plan.OpState, len(state.Ops))
	for _, entry := range state.Ops {
		completed[entry.ID] = entry
	}
	previousFailed := false
	for index, op := range p.Ops {
		if index >= state.Cursor {
			break
		}
		if entry, ok := completed[op.ID]; ok {
			previousFailed = entry.Status == plan.StatusError
		}
	}
	results := make([]OpResult, 0, len(p.Ops))
	var output strings.Builder
	var firstErr error
	for index, op := range p.Ops {
		if index < state.Cursor {
			results = append(results, replayStep(op, completed))
			continue
		}
		if entry, ok := completed[op.ID]; ok && entry.Status != plan.StatusPending {
			step := stepFromState(op, entry)
			results = append(results, step)
			previousFailed = entry.Status == plan.StatusError
			state.Cursor = index + 1
			continue
		}
		step := OpResult{OpID: op.ID, StepIndex: index, Name: op.Name, Source: op.Source}
		if state.DecisionFor(op.ID) == "reject" {
			step.Status = plan.StatusRejected
			state.Record(op.ID, plan.StatusRejected, "")
			results = append(results, step)
			previousFailed = true
			state.Cursor = index + 1
			continue
		}
		if !ShouldRun(op.Connector, previousFailed) {
			step.Status = plan.StatusSkipped
			state.Record(op.ID, plan.StatusSkipped, "")
			results = append(results, step)
			state.Cursor = index + 1
			continue
		}
		text, execErr, filterSteps := r.executeOp(ctx, op)
		if execErr != nil {
			step.Status = plan.StatusError
			step.Error = execErr.Error()
			state.Record(op.ID, plan.StatusError, step.Error)
			if firstErr == nil {
				firstErr = execErr
			}
			previousFailed = true
		} else {
			step.Status = plan.StatusOK
			step.Output = text
			state.Record(op.ID, plan.StatusOK, "")
			previousFailed = false
			if text != "" {
				output.WriteString(text)
				output.WriteString("\n")
			}
		}
		opResult, _ := json.Marshal(text)
		op.Result = opResult
		op.Status = step.Status
		op.Err = step.Error
		p.Ops[index] = op
		results = append(results, step)
		results = append(results, filterSteps...)
		state.Cursor = index + 1
	}
	state.Status = plan.StatusOK
	if firstErr != nil {
		state.Status = plan.StatusError
	}
	receipt := Receipt{
		Output:  strings.TrimSuffix(output.String(), "\n"),
		Steps:   results,
		Summary: fmt.Sprintf("已执行 %d 步画布程序", len(results)),
	}
	if firstErr != nil {
		receipt.Error = firstErr.Error()
	}
	return receipt, state, firstErr
}

// executeOp 执行主体 op 及其管道过滤段；过滤段回执单独返回，由 Run 排在主体之后。
func (r *Runner) executeOp(ctx context.Context, op plan.Op) (string, error, []OpResult) {
	if r.Execute == nil {
		return "", errors.New("执行器未注入原子动作"), nil
	}
	text, err := r.Execute(ctx, op, "")
	filterSteps := make([]OpResult, 0, len(op.Pipeline))
	text, err = r.runPipeline(ctx, op, text, err, &filterSteps)
	return text, err, filterSteps
}

// runPipeline 递归执行过滤段（含嵌套管道），把上一段输出作为下一段输入。
func (r *Runner) runPipeline(ctx context.Context, parent plan.Op, text string, execErr error, results *[]OpResult) (string, error) {
	for _, filter := range parent.Pipeline {
		if execErr != nil {
			*results = append(*results, OpResult{
				OpID: filter.ID, ParentID: parent.ID, StepIndex: parent.StepIndex,
				Name: filter.Name, Source: filter.Source, Status: plan.StatusSkipped,
			})
			continue
		}
		filtered, filterErr := r.Execute(ctx, filter, text)
		step := OpResult{
			OpID: filter.ID, ParentID: parent.ID, StepIndex: parent.StepIndex,
			Name: filter.Name, Source: filter.Source,
		}
		if filterErr != nil {
			step.Status = plan.StatusError
			step.Error = filterErr.Error()
			execErr = filterErr
		} else {
			step.Status = plan.StatusOK
			step.Output = filtered
			text = filtered
		}
		*results = append(*results, step)
		text, execErr = r.runPipeline(ctx, filter, text, execErr, results)
	}
	return text, execErr
}

func replayStep(op plan.Op, completed map[string]plan.OpState) OpResult {
	step := OpResult{OpID: op.ID, StepIndex: op.StepIndex, Name: op.Name, Source: op.Source, Status: plan.StatusOK}
	if entry, ok := completed[op.ID]; ok {
		step.Status = entry.Status
		step.Error = entry.Err
	}
	return step
}

func stepFromState(op plan.Op, entry plan.OpState) OpResult {
	return OpResult{
		OpID: op.ID, StepIndex: op.StepIndex, Name: op.Name, Source: op.Source,
		Status: entry.Status, Error: entry.Err,
	}
}

// Text 从 4AI 原子回执里取可展示文本，与 app 侧 cloudAgentCanvasOpText 同口径。
func Text(result any) string {
	switch typed := result.(type) {
	case string:
		return typed
	case map[string]any:
		for _, key := range []string{"output", "text"} {
			if text, ok := typed[key].(string); ok {
				return text
			}
		}
	}
	return ""
}
