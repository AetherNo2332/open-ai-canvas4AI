// Package facade 是 canvas 命令对外唯一的门面与依赖注入容器。
//
// app 侧只实现 ports，不把内部原子函数暴露给调用方；主 dispatch、审批预览与
// prewarm 都收口到这里。门面本身只做分类、编译、门控与编排，原子动作由注入的
// port 落到 4AI 现有函数。
package facade

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"yingce/backend/internal/canvascommand"
	"yingce/backend/internal/canvascommand/execute"
	"yingce/backend/internal/canvascommand/gate"
	"yingce/backend/internal/canvascommand/plan"
)

// Facade 是 canvas 命令的唯一对外接口。
type Facade interface {
	Classify(ctx context.Context, call canvascommand.Call) (canvascommand.Class, error)
	Compile(ctx context.Context, call canvascommand.Call) (*plan.Plan, error)
	Read(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (execute.Receipt, error)
	PrepareWrite(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (canvascommand.Preview, error)
	// PrepareApproval creates stable per-operation decisions without business writes.
	PrepareApproval(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, state *plan.PlanState) (canvascommand.Preview, *plan.PlanState, error)
	Execute(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, state *plan.PlanState) (execute.Receipt, *plan.PlanState, error)
}

// Container 装配所有窄端口；NextOpID 由 app 侧提供，避免模块内长出 shortplay 式发号源。
type Container struct {
	Compiler                 canvascommand.CompilerPort
	Catalog                  canvascommand.CatalogPort
	Freshness                canvascommand.FreshnessPort
	WriteValidation          canvascommand.WriteValidationPort
	Read                     canvascommand.ReadPort
	Write                    canvascommand.WritePort
	Preview                  canvascommand.PreviewPort
	Filter                   canvascommand.FilterPort
	Footprint                canvascommand.ReadFootprintPort
	ReadLedger               canvascommand.ReadLedgerPort
	Generate                 canvascommand.GeneratePort
	NodeRef                  canvascommand.NodeRefPort
	ExpectedFreshnessVersion int64
	NextOpID                 func(callID string, index int) string
}

type service struct {
	c Container
}

func New(c Container) Facade {
	return &service{c: c}
}

func (s *service) Classify(ctx context.Context, call canvascommand.Call) (canvascommand.Class, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return canvascommand.ClassUnsupported, err
	}
	command, err := callCommand(call)
	if err != nil {
		return canvascommand.ClassUnsupported, err
	}
	return gate.Classify(command, s.c.Compiler, s.c.Catalog)
}

func (s *service) Compile(ctx context.Context, call canvascommand.Call) (*plan.Plan, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return nil, err
	}
	command, err := callCommand(call)
	if err != nil {
		return nil, err
	}
	if s.c.Compiler == nil || s.c.Catalog == nil {
		return nil, fmt.Errorf("编译器或命令表未注入")
	}
	steps, err := s.c.Compiler.Compile(command)
	if err != nil {
		return nil, err
	}
	index := 0
	p := &plan.Plan{ID: call.ID, ParentID: call.ID, Source: command}
	p.Ops = s.compileSteps(steps, call.ID, &index, 0)
	if len(p.Ops) == 0 {
		return nil, fmt.Errorf("命令没有编译出任何操作")
	}
	return p, nil
}

func (s *service) compileSteps(steps []canvascommand.CompiledStep, parentID string, index *int, stepIndex int) []plan.Op {
	ops := make([]plan.Op, 0, len(steps))
	for _, step := range steps {
		op := plan.Op{
			ID:        s.opID(parentID, *index),
			ParentID:  parentID,
			StepIndex: stepIndex,
			Name:      step.Name,
			Source:    stepSource(step),
			Args:      step.Args,
			Number:    step.Number,
			Connector: step.Connector,
			Effect:    s.effectOf(step.Name),
			Status:    plan.StatusPending,
		}
		*index = *index + 1
		// `run @new` 的编译期绑定：紧邻前一条主 op 产出的真实 nodeID 只在
		// 执行器内存态解析，不写 PlanState、不持久化。
		if step.BindPrev && len(ops) > 0 {
			op.RefOpID = ops[len(ops)-1].ID
		}
		op.Pipeline = s.compileSteps(step.Pipeline, op.ID, index, op.StepIndex)
		markFilters(op.Pipeline)
		ops = append(ops, op)
	}
	return ops
}

// markFilters 递归标记管道过滤段，确保嵌套管道也走 FilterPort 而不是写通道。
func markFilters(ops []plan.Op) {
	for i := range ops {
		ops[i].Effect = canvascommand.EffectFilter
		markFilters(ops[i].Pipeline)
	}
}

// opID 生成稳定 op-N 身份：同一计划恢复后按游标认领，不重复发号。
// app 可通过 NextOpID 提供带调用域前缀的实现；模块默认用纯 op-N。
func (s *service) opID(callID string, index int) string {
	if s.c.NextOpID != nil {
		return s.c.NextOpID(callID, index)
	}
	return fmt.Sprintf("op-%d", index+1)
}

func (s *service) effectOf(name string) string {
	if name == "run" {
		// run 不写画布字段：它是提交生成批次，审批/执行都走 GeneratePort。
		return canvascommand.EffectGenerate
	}
	if s.c.Catalog == nil {
		return canvascommand.EffectNone
	}
	if s.c.Catalog.Destructive(name) {
		return canvascommand.EffectDestructive
	}
	if s.c.Catalog.Sensitive(name) {
		return canvascommand.EffectDataWrite
	}
	return canvascommand.EffectNone
}

func stepSource(step canvascommand.CompiledStep) string {
	if step.Body == "" {
		return step.Source
	}
	return step.Source + " <<'EOF'\n" + step.Body + "\nEOF"
}

func (s *service) Read(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (execute.Receipt, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, err
	}
	class, err := s.Classify(ctx, call)
	if err != nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, err
	}
	if class != canvascommand.ClassRead {
		return execute.Receipt{Steps: []execute.OpResult{}}, fmt.Errorf("该命令包含写操作，不能走只读门面")
	}
	if s.c.Read == nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, fmt.Errorf("只读端口未注入")
	}
	// 只读门面同样走编译 → 编排：主体 op 的管道由 FilterPort 真实消费，
	// 不支持的过滤段在 executor 里 fail-closed，绝不再把带管道的原命令直接
	// 交给 4AI 只读原子函数（那里只编译不执行，会静默交付全文）。
	p, err := s.Compile(ctx, call)
	if err != nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, err
	}
	footprints := map[string][]string{}
	runner := execute.Runner{Execute: s.executor(runtime, p, footprints)}
	receipt, _, runErr := runner.Run(ctx, p, nil)
	s.recordFootprints(ctx, runtime, footprints)
	return receipt, runErr
}

func (s *service) PrepareWrite(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (canvascommand.Preview, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return canvascommand.Preview{}, err
	}
	class, err := s.Classify(ctx, call)
	if err != nil {
		return canvascommand.Preview{}, err
	}
	if class != canvascommand.ClassWrite && class != canvascommand.ClassDestructive {
		return canvascommand.Preview{}, fmt.Errorf("只读命令不需要写审批预览")
	}
	if s.c.Preview == nil {
		return canvascommand.Preview{}, fmt.Errorf("审批预览端口未注入")
	}
	return s.c.Preview.Prepare(ctx, runtime, call)
}

// PrepareApproval 在 4AI 审批挂起前准备逐 op 审批：
// ① 复用 4AI resolveCloudAgentCanvasCommandApproval 出卡（PreviewPort）；
// ② 按稳定 op-N 给每张卡贴身份；
// ③ 所有写操作只记录待决策状态，不产生业务副作用。
// 稳定身份只写 PlanState / StateJSON，不进 state.Calls。
func (s *service) PrepareApproval(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, state *plan.PlanState) (canvascommand.Preview, *plan.PlanState, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return canvascommand.Preview{}, state, err
	}
	class, err := s.Classify(ctx, call)
	if err != nil {
		return canvascommand.Preview{}, state, err
	}
	if class != canvascommand.ClassWrite && class != canvascommand.ClassDestructive {
		return canvascommand.Preview{}, state, fmt.Errorf("只读命令不需要写审批")
	}
	p, err := s.Compile(ctx, call)
	if err != nil {
		return canvascommand.Preview{}, state, err
	}
	// 稳定 op-N 在每个计划内独立；换了一条 call 就换一份 PlanState，避免跨调用串号。
	if state == nil || (state.PlanID != "" && state.PlanID != p.ID) {
		state = &plan.PlanState{PlanID: p.ID}
	}
	if state.PlanID == "" {
		state.PlanID = p.ID
	}
	preview, err := s.PrepareWrite(ctx, runtime, call)
	if err != nil {
		return canvascommand.Preview{}, state, err
	}
	preview.Items = gate.AttachOpIDs(p.Ops, preview.Items)
	preview.Items = gate.EnsureItems(p.Ops, preview.Items)
	if len(preview.Items) == 0 {
		preview.Items = gate.ApprovalItems(p.Ops)
	}
	if err := s.attachGenerateDetails(ctx, runtime, call, p, &preview); err != nil {
		return canvascommand.Preview{}, state, err
	}
	// 预置需审批 op 的 pending 条目：整卡放行前据此判断逐项决策是否齐全。
	for _, opID := range gate.Targets(p.Ops) {
		if state.DecisionFor(opID) == "" {
			state.Record(opID, plan.StatusPending, "")
		}
	}
	return preview, state, nil
}

func (s *service) Execute(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, state *plan.PlanState) (execute.Receipt, *plan.PlanState, error) {
	if err := gate.RejectModelTokens(call.Arguments); err != nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, state, err
	}
	p, err := s.Compile(ctx, call)
	if err != nil {
		return execute.Receipt{Steps: []execute.OpResult{}}, state, err
	}
	if state != nil && state.PlanID != "" && state.PlanID != p.ID {
		state = &plan.PlanState{PlanID: p.ID}
	}
	hasWrite := false
	for _, op := range p.Ops {
		if op.Effect != canvascommand.EffectNone && op.Effect != canvascommand.EffectFilter {
			hasWrite = true
			break
		}
	}
	if hasWrite && s.c.WriteValidation != nil {
		if err := s.c.WriteValidation.ValidateWrite(ctx, runtime, call); err != nil {
			return execute.Receipt{Steps: []execute.OpResult{}}, state, err
		}
	} else if hasWrite {
		if s.c.Freshness == nil {
			return execute.Receipt{Steps: []execute.OpResult{}}, state, fmt.Errorf("服务端读账本端口未注入")
		}
		current, revErr := s.c.Freshness.CurrentRevision(ctx, runtime.UserID, runtime.CanvasID)
		if revErr != nil {
			return execute.Receipt{Steps: []execute.OpResult{}}, state, revErr
		}
		if freshErr := gate.CheckFreshness(&runtime, current, s.c.ExpectedFreshnessVersion); freshErr != nil {
			return execute.Receipt{Steps: []execute.OpResult{}}, state, freshErr
		}
	}
	// V2 整批闸门：只要批内有一个需审批 op 未获逐项批准，整批零执行，
	// 所有批准项都在执行阶段写入，恢复只重放已经提交的结果。
	if pending := gate.Pending(p.Ops, state); len(pending) > 0 {
		return execute.Receipt{
			Steps:   []execute.OpResult{},
			Summary: "等待逐项审批，整批零执行",
		}, state, fmt.Errorf("以下 op 尚未获得逐项批准：%v", pending)
	}
	footprints := map[string][]string{}
	runner := execute.Runner{Execute: s.executor(runtime, p, footprints)}
	receipt, nextState, runErr := runner.Run(ctx, p, state)
	receipt.CreatedNodeIDs = s.createdNodeIDs(p)
	s.recordFootprints(ctx, runtime, footprints)
	return receipt, nextState, runErr
}

// createdNodeIDs 从本次执行内存态收集 new op 的真实 nodeID；契约层只用它做
// 最小 ID 回执，不把它写进任何持久化状态。
func (s *service) createdNodeIDs(p *plan.Plan) []string {
	if p == nil || s.c.NodeRef == nil {
		return nil
	}
	ids := make([]string, 0, len(p.Ops))
	for _, op := range p.Ops {
		if op.Name != "new" {
			continue
		}
		if id := s.c.NodeRef.CreatedNodeID(op.ID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// recordFootprints 把本次读取真实交付的字段并进服务端账本。记账失败只影响后续
// 写入的 fail-closed 判定，不反过来让一次成功读取报错。
func (s *service) recordFootprints(ctx context.Context, runtime canvascommand.Context, footprints map[string][]string) {
	if s.c.ReadLedger == nil || len(footprints) == 0 {
		return
	}
	var revision int64
	if runtime.Freshness != nil {
		revision = runtime.Freshness.Revision
	}
	_ = s.c.ReadLedger.RecordFields(ctx, runtime.UserID, runtime.CanvasID, revision, footprints)
}

func (s *service) executor(runtime canvascommand.Context, p *plan.Plan, footprints map[string][]string) execute.StepExecutor {
	opIndex := map[string]int{}
	if p != nil {
		for index := range p.Ops {
			opIndex[p.Ops[index].ID] = index
		}
	}
	return func(ctx context.Context, op plan.Op, input string) (string, error) {
		if op.Effect == canvascommand.EffectFilter {
			if s.c.Filter == nil {
				return "", fmt.Errorf("管道过滤端口未注入")
			}
			return s.c.Filter.Filter(ctx, op.Name, op.Args, op.Number, op.Source, input)
		}
		if op.Effect == canvascommand.EffectGenerate {
			return s.submitGenerate(ctx, runtime, p, opIndex, op)
		}
		arguments, err := json.Marshal(map[string]string{"command": op.Source})
		if err != nil {
			return "", err
		}
		opCall := canvascommand.Call{ID: op.ID, Tool: "canvas", Command: op.Source, Arguments: arguments}
		if op.Effect == canvascommand.EffectNone {
			if s.c.Read == nil {
				return "", fmt.Errorf("只读端口未注入")
			}
			result, err := s.c.Read.Read(ctx, opCall)
			text := execute.Text(result)
			if err == nil && s.c.Footprint != nil && len(op.Pipeline) == 0 {
				for nodeID, keys := range s.c.Footprint.Footprint(ctx, opCall, text) {
					footprints[nodeID] = append(footprints[nodeID], keys...)
				}
			}
			return text, err
		}
		if s.c.Write == nil {
			return "", fmt.Errorf("写端口未注入")
		}
		result, err := s.c.Write.Write(ctx, runtime, opCall)
		return execute.Text(result), err
	}
}

// submitGenerate 把 run op 接到生成端口。`run @new` 的真实 nodeID 只从这里
// 解析：优先取本次执行内前序 new op 的内存结果，恢复重放时按 new 的声明在
// 画布上重新定位；两者都不把 ID 写进 PlanState 或任何持久化状态。
func (s *service) submitGenerate(ctx context.Context, runtime canvascommand.Context, p *plan.Plan, opIndex map[string]int, op plan.Op) (string, error) {
	if s.c.Generate == nil {
		return "", fmt.Errorf("生成端口未注入")
	}
	command := op.Source
	if op.RefOpID != "" {
		nodeID, err := s.resolveRefNode(ctx, runtime, p, opIndex, op)
		if err != nil {
			return "", err
		}
		command = strings.ReplaceAll(command, "@new", nodeID)
	}
	genCall := canvascommand.Call{ID: op.ID, Tool: "canvas", Command: command}
	result, err := s.c.Generate.SubmitGenerate(ctx, runtime, genCall, refCallFor(p, op.RefOpID))
	if err != nil {
		return "", err
	}
	return execute.Text(result), nil
}

func refCallFor(p *plan.Plan, refOpID string) *canvascommand.Call {
	if refOpID == "" || p == nil {
		return nil
	}
	for index := range p.Ops {
		if p.Ops[index].ID == refOpID {
			return &canvascommand.Call{ID: p.Ops[index].ID, Tool: "canvas", Command: p.Ops[index].Source}
		}
	}
	return nil
}

func (s *service) resolveRefNode(ctx context.Context, runtime canvascommand.Context, p *plan.Plan, opIndex map[string]int, op plan.Op) (string, error) {
	if s.c.NodeRef == nil {
		return "", fmt.Errorf("节点引用端口未注入，run @new 无法解析目标节点")
	}
	if nodeID := s.c.NodeRef.CreatedNodeID(op.RefOpID); nodeID != "" {
		return nodeID, nil
	}
	index, ok := opIndex[op.RefOpID]
	if !ok {
		return "", fmt.Errorf("run @new 引用的前序 op %s 不存在", op.RefOpID)
	}
	refOp := p.Ops[index]
	nodeID, err := s.c.NodeRef.ResolveCreatedNode(ctx, runtime, canvascommand.Call{ID: refOp.ID, Tool: "canvas", Command: refOp.Source})
	if err != nil {
		return "", err
	}
	if nodeID == "" {
		return "", fmt.Errorf("前序 %s 没有产出节点，run @new 未提交", op.RefOpID)
	}
	return nodeID, nil
}

// attachGenerateDetails 给 generate op 的审批卡补数量、模型与预估报价。
// Summary / opId / 审批状态机仍由 gate.ApprovalItems 决定，这里只补 Details。
func (s *service) attachGenerateDetails(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, p *plan.Plan, preview *canvascommand.Preview) error {
	if s.c.Generate == nil {
		return nil
	}
	index := map[string]int{}
	for i := range p.Ops {
		index[p.Ops[i].ID] = i
	}
	for i := range preview.Items {
		op, ok := opByID(p.Ops, preview.Items[i].OpID)
		if !ok || op.Effect != canvascommand.EffectGenerate {
			continue
		}
		var ref *canvascommand.Call
		if op.RefOpID != "" {
			if refIndex, exists := index[op.RefOpID]; exists {
				ref = &canvascommand.Call{ID: p.Ops[refIndex].ID, Tool: call.Tool, Command: p.Ops[refIndex].Source}
			}
		}
		gen, err := s.c.Generate.PrepareGenerate(ctx, runtime, canvascommand.Call{ID: op.ID, Tool: call.Tool, Command: op.Source}, ref)
		if err != nil {
			return err
		}
		preview.Items[i].Details = append([]string{}, gen.Details...)
	}
	return nil
}

func opByID(ops []plan.Op, id string) (plan.Op, bool) {
	for _, op := range ops {
		if op.ID == id {
			return op, true
		}
	}
	return plan.Op{}, false
}

func callCommand(call canvascommand.Call) (string, error) {
	if call.Command != "" {
		return call.Command, nil
	}
	if len(call.Arguments) == 0 {
		return "", fmt.Errorf("canvas 调用缺少 command")
	}
	var args struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(call.Arguments, &args); err != nil {
		return "", fmt.Errorf("canvas 参数不是合法 JSON：%w", err)
	}
	if args.Command == "" {
		return "", fmt.Errorf("canvas 调用缺少 command")
	}
	return args.Command, nil
}
