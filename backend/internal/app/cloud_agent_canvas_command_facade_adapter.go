package app

// canvasCommand 门面的 app adapter：只把 4AI 现有原子函数接到模块声明的窄端口上。
// 命令表、词法编译、FS、账本、审批与写底座全部仍是 4AI 实现；这里不复制第二套，
// 也不引入 shortplay 的 op 发号、审批落库、runtime_media 或 drain 批结算。
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/canvascommand"
	"yingce/backend/internal/canvascommand/execute"
	"yingce/backend/internal/canvascommand/facade"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// canvasCommandAdapter 实现 canvascommand 的全部端口。作用域是一次工具调用，
// 因此 repo / policy / recorder 都取自 4AI 当前检查点上下文。
type canvasCommandAdapter struct {
	service  *Service
	run      *model.CloudAgentExecution
	state    *cloudAgentRuntime
	call     cloudAgentCall
	repo     *repository.Repository
	userID   string
	canvasID string
	policy   RuntimePolicySetting
	recorder cloudAgentMutationRecorder
	services []*Service
	reads    map[string]canvasCommandDeliveredRead
	fields   map[string]map[string]canvasCommandDeliveredRead
	// createdNodeIDs 只记录本次门面执行里 new op 真实产出的 nodeID，
	// 供 run @new 在损坏核对/恢复重放之外的内存态绑定使用。
	createdNodeIDs map[string]string
}

type canvasCommandDeliveredRead struct {
	fs     *canvasCommandFS
	output string
	node   map[string]any
}

func (a *canvasCommandAdapter) container() facade.Container {
	return facade.Container{
		Compiler:                 a,
		Catalog:                  a,
		Freshness:                a,
		WriteValidation:          a,
		Read:                     a,
		Write:                    a,
		Preview:                  a,
		Filter:                   a,
		Footprint:                a,
		ReadLedger:               a,
		Generate:                 a,
		NodeRef:                  a,
		ExpectedFreshnessVersion: cloudAgentReadFreshnessVersion,
		// 稳定 op-N 身份：随 PlanState / StateJSON 持久化，恢复后按游标认领不重复发号。
		NextOpID: func(callID string, index int) string {
			return fmt.Sprintf("op-%d", index+1)
		},
	}
}

// canvasCommandFacadeFor 是 Service 侧构造门面的唯一入口；不往 Service 结构里塞可变状态。
func (s *Service) canvasCommandFacadeFor(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, repo *repository.Repository, policy RuntimePolicySetting, recorder cloudAgentMutationRecorder) facade.Facade {
	adapter := &canvasCommandAdapter{
		service: s, run: run, state: state, call: call, repo: repo,
		userID: run.UserID, canvasID: state.Request.CanvasID,
		policy: policy, recorder: recorder, services: []*Service{s},
	}
	return facade.New(adapter.container())
}

// canvasCommandCompileFacade 供 prewarm 的编译薄转发使用，只需要编译器与命令表。
func canvasCommandCompileFacade() facade.Facade {
	adapter := &canvasCommandAdapter{}
	return facade.New(facade.Container{Compiler: adapter, Catalog: adapter})
}

// prepareCanvasOpApproval 接在 4AI checkpointCloudAgentWriteApproval 闸门之后：
// 逐 op 出卡（稳定 op-N），准备期只生成预览和待决策状态。
// 只写 state.Approval.Preview 与 state.CanvasPlanState，随 StateJSON 落盘，不进 state.Calls。
func (s *Service) prepareCanvasOpApproval(run *model.CloudAgentExecution, current *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, policy RuntimePolicySetting, repo *repository.Repository) error {
	facadeService := s.canvasCommandFacadeFor(run, state, call, repo, policy, cloudAgentCanvasEventRecorder(run.ID, state))
	runtime := canvasCommandRuntimeFor(run.UserID, state)
	preview, nextState, err := facadeService.PrepareApproval(context.Background(), runtime, toFacadeCall(call), state.CanvasPlanState)
	if err != nil {
		return err
	}
	if state.Approval != nil {
		state.Approval.Preview = facadePreviewToApp(preview)
	}
	state.CanvasPlanState = nextState
	return cloudAgentSave(current, state)
}

// facadePreviewToApp 把模块逐 op 预览转回 4AI 审批卡数据；opId 只进审批卡，
// 不进模型回执 / schema / prompt，不改变 4AI 审批状态机。
func facadePreviewToApp(preview canvascommand.Preview) cloudAgentApprovalPreview {
	out := cloudAgentApprovalPreview{Kind: preview.Kind, Title: preview.Title, Description: preview.Description}
	for _, item := range preview.Items {
		out.Items = append(out.Items, cloudAgentApprovalPreviewItem{
			OpID:      item.OpID,
			Operation: item.Operation,
			NodeID:    item.NodeID,
			NodeTitle: item.NodeTitle,
			Summary:   item.Summary,
			Details:   append([]string{}, item.Details...),
			Fields:    append([]string{}, item.Fields...),
		})
	}
	return out
}

// --- CompilerPort / CatalogPort：复用 4AI 命令表与编译器 ---

func (a *canvasCommandAdapter) Compile(command string) ([]canvascommand.CompiledStep, error) {
	steps, err := canvasCommandCompileStatements(command)
	if err != nil {
		return nil, err
	}
	// `new --run` 在编译器出口展开为 `new && run @new`；PrepareApproval 与
	// Execute 都经同一 Compile，报价与执行因此共享同一份计划。
	return canvasExpandNewRun(compileStepsToDTO(steps)), nil
}

func compileStepsToDTO(steps []canvasCommandStep) []canvascommand.CompiledStep {
	out := make([]canvascommand.CompiledStep, 0, len(steps))
	for _, step := range steps {
		dto := canvascommand.CompiledStep{
			Name:      step.Name,
			Args:      append([]string{}, step.Args...),
			Number:    step.Number,
			Source:    step.Source,
			Body:      step.Body,
			Connector: connectorToString(step.Connector),
			Pipeline:  compileStepsToDTO(step.Pipeline),
		}
		out = append(out, dto)
	}
	return out
}

func connectorToString(connector canvasShellConnector) string {
	switch connector {
	case canvasShellAnd:
		return canvascommand.ConnectorAnd
	case canvasShellOr:
		return canvascommand.ConnectorOr
	case canvasShellSemicolon:
		return canvascommand.ConnectorSemicolon
	default:
		return canvascommand.ConnectorNone
	}
}

func connectorFromString(connector string) canvasShellConnector {
	switch connector {
	case canvascommand.ConnectorAnd:
		return canvasShellAnd
	case canvascommand.ConnectorOr:
		return canvasShellOr
	case canvascommand.ConnectorSemicolon:
		return canvasShellSemicolon
	default:
		return canvasShellNone
	}
}

func (a *canvasCommandAdapter) Known(name string) bool       { return canvasCommandKnown(name) }
func (a *canvasCommandAdapter) Sensitive(name string) bool   { return canvasCommandSensitive(name) }
func (a *canvasCommandAdapter) Destructive(name string) bool { return canvasCommandDestructive(name) }
func (a *canvasCommandAdapter) ReadNames() []string          { return canvasCommandNames(false) }
func (a *canvasCommandAdapter) Action(name string) string    { return canvasCommandAction(name) }

// --- FreshnessPort：账本与 revision 都取服务端权威 ---

// canvasCommandRuntimeFor 是门面上下文的唯一构造器：Freshness 只来自服务端读账本，
// 模型传入的版本令牌永远不会进入门面。
func canvasCommandRuntimeFor(userID string, state *cloudAgentRuntime) canvascommand.Context {
	runtime := canvascommand.Context{
		UserID:         userID,
		CanvasID:       state.Request.CanvasID,
		PermissionMode: state.Request.PermissionMode,
	}
	if state.CanvasRead != nil {
		runtime.Freshness = &canvascommand.Freshness{
			Version:  state.CanvasRead.Version,
			Revision: state.CanvasRead.Revision,
			Partial:  state.CanvasRead.Partial,
		}
	}
	return runtime
}

func (a *canvasCommandAdapter) Ledger(ctx context.Context, userID, canvasID string) (*canvascommand.Freshness, error) {
	if a.state == nil {
		return nil, nil
	}
	return canvasCommandRuntimeFor(userID, a.state).Freshness, nil
}

func (a *canvasCommandAdapter) CurrentRevision(ctx context.Context, userID, canvasID string) (int64, error) {
	if a.repo == nil {
		return 0, errors.New("画布仓库未注入")
	}
	canvas, err := a.repo.CanvasProjectForUser(userID, canvasID)
	if err != nil {
		return 0, err
	}
	return canvas.Revision, nil
}

// --- ReadPort / WritePort / PreviewPort：4AI 原子函数接线 ---

func (a *canvasCommandAdapter) Read(ctx context.Context, call canvascommand.Call) (any, error) {
	if a.repo == nil || a.state == nil {
		return nil, errors.New("只读端口缺少仓库或运行态")
	}
	// 低层 4AI 只读原子函数不消费管道。这里 fail-closed：管道必须先在门面
	// 编译成过滤 op 并经 FilterPort 执行，绝不能带着管道原文静默返回全文。
	command := call.Command
	if command == "" {
		var args struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(call.Arguments, &args)
		command = args.Command
	}
	steps, err := canvasCommandCompile(command)
	if err != nil {
		return nil, err
	}
	for _, step := range steps {
		if len(step.Pipeline) > 0 {
			return nil, canvasCommandError("command", "unsupported", "只读原子函数不执行管道过滤；请经 canvas 门面执行，由过滤段真实消费上一段输出")
		}
	}
	return canvasCommandHandleReadSnapshot(a.repo, a.userID, a.state, fromFacadeCall(call), func(fs *canvasCommandFS, output string) {
		if a.reads == nil {
			a.reads = map[string]canvasCommandDeliveredRead{}
		}
		a.reads[call.ID] = canvasCommandDeliveredRead{fs: fs, output: output}
	}, a.services...)
}

func (a *canvasCommandAdapter) ValidateWrite(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) error {
	if a.repo == nil || a.state == nil {
		return errors.New("写入校验缺少仓库或运行态")
	}
	// Plan against the complete call before executing any operation. The caller
	// holds the same repository transaction through validation and execution.
	_, err := prepareCloudAgentCanvasCommandPlan(a.repo, a.userID, a.canvasID, fromFacadeCall(call),
		&cloudAgentCanvasWriteContext{Ledger: a.state.CanvasRead, RequireRead: true,
			Models: &cloudAgentNodeModels{service: a.service, repo: a.repo, userID: a.userID}})
	return err
}

func (a *canvasCommandAdapter) Write(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (any, error) {
	if a.repo == nil {
		return nil, errors.New("写端口缺少仓库")
	}
	// 新鲜度在门面 Execute 入口按账本判过一次；逐步执行时 revision 会推进，
	// 这里不再对每一步重复比对同一账本，落库仍由 4AI 的 revision CAS 串行化兜底。
	result, err := applyCloudAgentCanvasCommandWithContext(a.repo, a.userID, a.canvasID, fromFacadeCall(call), a.policy, &cloudAgentCanvasWriteContext{Models: &cloudAgentNodeModels{service: a.service, repo: a.repo, userID: a.userID}}, a.recorder)
	if err == nil {
		a.recordCreatedNode(call.ID, result)
	}
	return result, err
}

// recordCreatedNode 记住 new op 真实产出的 nodeID；它只存在于本次门面执行的
// 内存态，供相邻 run @new 绑定，不写 PlanState、不进 StateJSON。
func (a *canvasCommandAdapter) recordCreatedNode(callID string, result any) {
	out, ok := result.(map[string]any)
	if !ok {
		return
	}
	preview, ok := out["preview"].(cloudAgentApprovalPreview)
	if !ok {
		return
	}
	for _, item := range preview.Items {
		if item.Operation != "new" || item.NodeID == "" {
			continue
		}
		if a.createdNodeIDs == nil {
			a.createdNodeIDs = map[string]string{}
		}
		a.createdNodeIDs[callID] = item.NodeID
		return
	}
}

func (a *canvasCommandAdapter) Prepare(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (canvascommand.Preview, error) {
	if a.repo == nil {
		return canvascommand.Preview{}, errors.New("预览端口缺少仓库")
	}
	var ledger *cloudAgentCanvasReadLedger
	if a.state != nil {
		ledger = a.state.CanvasRead
	}
	_, preview, err := resolveCloudAgentCanvasCommandApproval(a.repo, a.userID, a.canvasID, fromFacadeCall(call), &cloudAgentCanvasWriteContext{Ledger: ledger, RequireRead: true, Models: &cloudAgentNodeModels{service: a.service, repo: a.repo, userID: a.userID}})
	if err != nil {
		return canvascommand.Preview{}, err
	}
	out := canvascommand.Preview{Kind: preview.Kind, Title: preview.Title, Description: preview.Description}
	for _, item := range preview.Items {
		out.Items = append(out.Items, canvascommand.PreviewItem{
			Operation: item.Operation, NodeID: item.NodeID, NodeTitle: item.NodeTitle,
			Summary: item.Summary, Details: append([]string{}, item.Details...), Fields: append([]string{}, item.Fields...),
		})
	}
	return out, nil
}

// FilterPort：管道过滤段仍走 4AI 的文本口径（canvasCommandSplitLines /
// canvasCommandNumberLines），只是输入来自前一段交付的文本而非字段文件路径。
func (a *canvasCommandAdapter) Filter(ctx context.Context, name string, args []string, numbered bool, source, input string) (string, error) {
	switch name {
	case "head", "tail":
		return canvasCommandFilterLines(name, args, numbered, input)
	case "grep":
		return canvasCommandFilterGrep(args, numbered, source, input)
	case "wc":
		lines := canvasCommandSplitLines(input)
		words := 0
		for _, line := range lines {
			words += len(strings.Fields(line))
		}
		return fmt.Sprintf("%d %d %d %s", len(lines), words, utf8.RuneCountInString(input), source), nil
	default:
		return "", canvasCommandError("command", "unsupported", fmt.Sprintf("%q 不能作为管道过滤器", name))
	}
}

// --- ReadFootprintPort / ReadLedgerPort：字段级足迹接到 4AI 读账本 ---

// Footprint 只认「单条 cat 字段文件、无 -n、无管道、正文完整交付」这一种形态。
// 宁可少记：少记只让后续写入被 stale 拒绝（模型重读），多记会静默放行过期写入。
func (a *canvasCommandAdapter) Footprint(ctx context.Context, call canvascommand.Call, output string) map[string][]string {
	if a.state == nil {
		return nil
	}
	command := call.Command
	if command == "" {
		var args struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(call.Arguments, &args) != nil {
			return nil
		}
		command = args.Command
	}
	steps, err := canvasCommandCompile(command)
	if err != nil || len(steps) != 1 {
		return nil
	}
	step := steps[0]
	if step.Name != "cat" || step.Number || step.Redirect != "" || len(step.Args) != 1 || len(step.Pipeline) != 0 {
		return nil
	}
	read, ok := a.reads[call.ID]
	if !ok || read.fs == nil || read.output != output {
		return nil
	}
	entry, key, err := read.fs.resolveFieldPath(step.Args[0])
	if err != nil || key == "" {
		return nil
	}
	if !canvasCommandFieldWasDelivered(entry, key, output) {
		return nil
	}
	if a.fields == nil {
		a.fields = map[string]map[string]canvasCommandDeliveredRead{}
	}
	if a.fields[entry.ID] == nil {
		a.fields[entry.ID] = map[string]canvasCommandDeliveredRead{}
	}
	read.node = entry.Node
	a.fields[entry.ID][key] = read
	return map[string][]string{entry.ID: []string{key}}
}

// RecordFields only records the snapshot whose field text was delivered.
func (a *canvasCommandAdapter) RecordFields(ctx context.Context, userID, canvasID string, revision int64, footprints map[string][]string) error {
	if a.state == nil || userID != a.userID || canvasID != a.canvasID {
		return nil
	}
	entityKeys := make([]string, 0, len(footprints))
	for nodeID, keys := range footprints {
		for _, key := range keys {
			read, ok := a.fields[nodeID][key]
			if ok && read.fs != nil {
				a.state.CanvasRead = cloudAgentReadLedgerRecordFields(a.state.CanvasRead, read.node, read.fs.revision, []string{key})
			}
		}
		if nodeID != "" {
			entityKeys = append(entityKeys, "node:"+nodeID)
		}
	}
	cloudAgentRecordLedgerEntityRevisions(a.repo, a.userID, a.canvasID, a.state.CanvasRead, entityKeys...)
	return nil
}

// --- 调用形状转换：门面 DTO ↔ 4AI cloudAgentCall ---

func toFacadeCall(call cloudAgentCall) canvascommand.Call {
	out := canvascommand.Call{
		ID:        call.ID,
		Tool:      call.Function.Name,
		Arguments: json.RawMessage(call.Function.Arguments),
	}
	if call.Function.Name == cloudAgentCanvasToolName {
		var args struct {
			Command string `json:"command"`
		}
		if decodeCloudAgentJSONObject(call.Function.Arguments, &args) == nil {
			out.Command = args.Command
		}
	}
	return out
}

func fromFacadeCall(call canvascommand.Call) cloudAgentCall {
	var out cloudAgentCall
	out.ID = call.ID
	out.Type = "function"
	out.Function.Name = call.Tool
	if out.Function.Name == "" {
		out.Function.Name = cloudAgentCanvasToolName
	}
	if len(call.Arguments) > 0 {
		out.Function.Arguments = string(call.Arguments)
	} else {
		out.Function.Arguments = canvasShellEncodeArgs(map[string]any{"command": call.Command})
	}
	return out
}

// receiptToApp 把门面回执转成 app 既有回执形状，供 prewarm 的严格失败判据继续消费。
func receiptToApp(receipt execute.Receipt, program *cloudAgentCanvasProgram) (any, []cloudAgentCanvasOpOutcome) {
	steps := make([]any, 0, len(receipt.Steps))
	outcomes := make([]cloudAgentCanvasOpOutcome, 0, len(receipt.Steps))
	for index, step := range receipt.Steps {
		entry := map[string]any{"command": strings.TrimSpace(step.Source), "status": step.Status}
		switch step.Status {
		case "skipped":
			if step.Error != "" {
				entry["reason"] = step.Error
			}
		case "error":
			entry["error"] = step.Error
		default:
			entry["output"] = step.Output
		}
		steps = append(steps, entry)
		outcome := cloudAgentCanvasOpOutcome{Skipped: step.Status == "skipped", SkipReason: step.Error}
		if program != nil && index < len(program.Ops) {
			outcome.Op = program.Ops[index]
		}
		if step.Error != "" && step.Status == "error" {
			outcome.Err = errors.New(step.Error)
		} else if step.Status != "skipped" {
			outcome.Result = step.Output
		}
		outcomes = append(outcomes, outcome)
	}
	result := map[string]any{"output": receipt.Output, "steps": steps, "summary": receipt.Summary}
	if len(receipt.CreatedNodeIDs) > 0 {
		result["createdNodeIds"] = append([]string{}, receipt.CreatedNodeIDs...)
	}
	if receipt.Error != "" {
		result["error"] = receipt.Error
	}
	return result, outcomes
}
