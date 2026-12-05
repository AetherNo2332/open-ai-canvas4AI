package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"yingce/backend/internal/canvas/capability"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

const (
	canvasCommandMaxTitleRunes = 240
	canvasCommandMaxBodyRunes  = 16000
	canvasCommandCopyOffset    = 36.0
)

type cloudAgentCanvasCommandPlan struct {
	Canvas         *model.CanvasProject
	Document       map[string]any
	BeforeJSON     string
	BeforeRevision int64
	Preview        cloudAgentApprovalPreview
	Steps          []map[string]any
	Output         string
	WriteCount     int
}

// cloudAgentCanvasCommandHasWrites 报告一条 canvas 调用是否含写命令。解析失败按写处理（fail closed）。
func cloudAgentCanvasCommandHasWrites(call cloudAgentCall) bool {
	var args struct {
		Command string `json:"command"`
	}
	if decodeCloudAgentJSONObject(call.Function.Arguments, &args) != nil {
		return true
	}
	steps, err := canvasCommandCompile(args.Command)
	if err != nil {
		return true
	}
	for _, step := range steps {
		if step.sensitive() {
			return true
		}
	}
	return false
}

func cloudAgentCanvasCommandDestructive(call cloudAgentCall) bool {
	var args struct {
		Command string `json:"command"`
	}
	if decodeCloudAgentJSONObject(call.Function.Arguments, &args) != nil {
		return false
	}
	steps, err := canvasCommandCompile(args.Command)
	if err != nil {
		trimmed := strings.TrimSpace(args.Command)
		return strings.HasPrefix(trimmed, "rm ") || strings.HasPrefix(trimmed, "rm	")
	}
	for _, step := range steps {
		if step.destructive() {
			return true
		}
	}
	return false
}

func cloudAgentCanvasCommandReadOnlyError(call cloudAgentCall) error {
	var args struct {
		Command string `json:"command"`
	}
	_ = decodeCloudAgentJSONObject(call.Function.Arguments, &args)
	name := "写命令"
	if tokens, err := canvasCommandTokens(strings.TrimSpace(args.Command)); err == nil && len(tokens) > 0 {
		name = tokens[0]
	}
	reads := make([]string, 0, len(canvasCommandSpecs))
	for _, spec := range canvasCommandSpecs {
		if !spec.Sensitive {
			reads = append(reads, spec.Name)
		}
	}
	return canvasCommandError("command", "permission_denied", fmt.Sprintf("只读会话不能执行 %s：%s会修改画布或用户数据。当前可用的只读命令：%s。要写画布请让用户把权限模式切到 request_approval 或 auto", name, canvasCommandAction(name), strings.Join(reads, "、")))
}

func prepareCloudAgentCanvasCommandPlan(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, contexts ...*cloudAgentCanvasWriteContext) (*cloudAgentCanvasCommandPlan, error) {
	context := firstCloudAgentCanvasWriteContext(contexts)
	models := []*cloudAgentNodeModels{context.Models}
	var args struct {
		Command string `json:"command"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	steps, err := canvasCommandCompile(args.Command)
	if err != nil {
		return nil, err
	}
	canvas, _, doc, err := repo.CanvasDocumentMap(userID, canvasID)
	if err != nil {
		return nil, err
	}
	beforeRaw, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	working, err := canvasCommandCloneDocument(doc)
	if err != nil {
		return nil, err
	}
	counters := canvasCommandLoadCounters(working)
	plan := &cloudAgentCanvasCommandPlan{
		Canvas: canvas, Document: working, BeforeJSON: string(beforeRaw), BeforeRevision: canvas.Revision,
	}
	items := make([]cloudAgentApprovalPreviewItem, 0, len(steps))
	outputs := make([]string, 0, len(steps))
	for _, step := range steps {
		fs, err := newCanvasCommandModelFS(canvasID, working, canvas.Revision, firstCloudAgentNodeModels(models))
		if err != nil {
			return nil, err
		}
		if step.Name == "run" {
			// 生成 op 不写画布字段：审批卡与提交由 canvascommand 的 GeneratePort
			// 负责，这里只把它计为本次命令的一个写步骤。
			plan.WriteCount++
			plan.Steps = append(plan.Steps, map[string]any{"command": step.Name, "write": true, "generate": true})
			continue
		}
		if step.sensitive() {
			if context.RequireRead || context.Ledger != nil {
				if err := canvasCommandVerifyStepRead(context.Ledger, doc, canvas.Revision, fs, step); err != nil {
					return nil, err
				}
			}
			item, output, err := canvasCommandExecWrite(repo, userID, canvasID, working, counters, fs, step)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
			outputs = append(outputs, output)
			plan.WriteCount++
			plan.Steps = append(plan.Steps, map[string]any{"command": step.Name, "output": output, "write": true})
			continue
		}
		output, err := canvasCommandExecRead(repo, userID, nil, fs, step, nil)
		if err != nil {
			return nil, err
		}
		outputs = append(outputs, output)
		plan.Steps = append(plan.Steps, map[string]any{"command": step.Name, "output": output, "write": false})
	}
	if plan.WriteCount == 0 {
		return nil, canvasCommandError("command", "invalid_value", "这条命令没有写操作，不能走写管道；这是服务端分派缺陷，请报告")
	}
	if err := cloudAgentNodeModelPreview(items, working, doc, firstCloudAgentNodeModels(models)); err != nil {
		return nil, err
	}
	canvasCommandStoreCounters(working, counters)
	plan.Output = strings.Join(outputs, "\n")
	plan.Preview = cloudAgentCanvasCommandPreview(items)
	return plan, nil
}

func cloudAgentCanvasCommandPreview(items []cloudAgentApprovalPreviewItem) cloudAgentApprovalPreview {
	counts := map[string]int{}
	for _, item := range items {
		counts[item.Operation]++
	}
	parts := make([]string, 0, 4)
	for _, entry := range []struct {
		operation string
		label     string
	}{
		{"new", "新建节点"}, {"dup", "复制节点"}, {"update", "重命名节点"},
		{"delete", "删除节点"}, {"edit", "写字段"}, {"sed", "替换正文"},
	} {
		if counts[entry.operation] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d 项", entry.label, counts[entry.operation]))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "修改画布")
	}
	return cloudAgentApprovalPreview{
		Kind: "canvas_mutation", Title: "确认画布命令写入",
		Description: fmt.Sprintf("Agent 准备%s。请确认目标节点和修改字段；批准后才会写入画布。", strings.Join(parts, "，")),
		Items:       items,
	}
}

// The preview uses the server ledger and authenticated model resolver. Neither
// snapshot tokens nor temporary model credentials are persisted in the canvas.
func resolveCloudAgentCanvasCommandApproval(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, contexts ...*cloudAgentCanvasWriteContext) (cloudAgentCall, cloudAgentApprovalPreview, error) {
	plan, err := prepareCloudAgentCanvasCommandPlan(repo, userID, canvasID, call, contexts...)
	if err != nil {
		return call, cloudAgentApprovalPreview{}, err
	}
	return call, plan.Preview, nil
}

func applyCloudAgentCanvasCommand(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, policy RuntimePolicySetting, recorder ...cloudAgentMutationRecorder) (any, error) {
	return applyCloudAgentCanvasCommandWithModels(repo, userID, canvasID, call, policy, nil, recorder...)
}

func applyCloudAgentCanvasCommandWithModels(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, policy RuntimePolicySetting, models *cloudAgentNodeModels, recorder ...cloudAgentMutationRecorder) (any, error) {
	return applyCloudAgentCanvasCommandWithContext(repo, userID, canvasID, call, policy, &cloudAgentCanvasWriteContext{Models: models}, recorder...)
}

func applyCloudAgentCanvasCommandWithLedger(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, policy RuntimePolicySetting, ledger *cloudAgentCanvasReadLedger, recorder ...cloudAgentMutationRecorder) (any, error) {
	return applyCloudAgentCanvasCommandWithContext(repo, userID, canvasID, call, policy, &cloudAgentCanvasWriteContext{Ledger: ledger}, recorder...)
}

func applyCloudAgentCanvasCommandWithContext(repo *repository.Repository, userID, canvasID string, call cloudAgentCall, policy RuntimePolicySetting, writeCtx *cloudAgentCanvasWriteContext, recorder ...cloudAgentMutationRecorder) (any, error) {
	var out any
	err := repo.CanvasAtomicWrite(context.Background(), userID, canvasID, func(tx *repository.Repository) error {
		plan, err := prepareCloudAgentCanvasCommandPlan(tx, userID, canvasID, call, writeCtx)
		if err != nil {
			return err
		}
		beforeRevision := plan.Canvas.Revision
		if err := saveCloudAgentDocument(tx, plan.Canvas, plan.Document, policy); err != nil {
			return err
		}
		afterRevision := plan.Canvas.Revision
		if len(recorder) > 0 && recorder[0] != nil {
			if err := recorder[0](tx, cloudAgentMutationInput{
				UserID:         userID,
				CanvasID:       canvasID,
				StepID:         call.ID,
				Operation:      "canvas_command",
				BeforeRevision: beforeRevision,
				AfterRevision:  afterRevision,
				BeforeJSON:     plan.BeforeJSON,
				Preview:        &plan.Preview,
			}); err != nil {
				return err
			}
		}
		out = map[string]any{
			"canvasId": canvasID, "currentRevision": afterRevision, "beforeRevision": beforeRevision,
			"output": plan.Output, "steps": plan.Steps,
			"summary": fmt.Sprintf("已执行 %d 项画布命令", plan.WriteCount), "preview": plan.Preview,
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func canvasCommandExecWrite(repo *repository.Repository, userID, canvasID string, doc map[string]any, counters map[string]int64, fs *canvasCommandFS, step canvasCommandStep) (cloudAgentApprovalPreviewItem, string, error) {
	item := cloudAgentApprovalPreviewItem{Operation: step.Name, NodeTitle: step.Name}
	var output string
	var err error
	switch step.Name {
	case "new":
		item, output, err = canvasCommandNew(repo, userID, doc, counters, fs, step)
	case "dup":
		item, output, err = canvasCommandDup(doc, counters, fs, step)
	case "mv":
		item, output, err = canvasCommandMove(doc, fs, step)
	case "rm":
		item, output, err = canvasCommandRemove(doc, fs, step)
	case "edit":
		item, output, err = canvasCommandEdit(doc, fs, step)
	case "sed":
		item, output, err = canvasCommandSed(doc, fs, step)
	case "cat":
		if step.Redirect == "" {
			err = canvasCommandError("command", "invalid_value", "cat 写通道只接受 cat > <字段文件> <<'EOF'")
			break
		}
		item, output, err = canvasCommandHeredocWrite(doc, fs, step)
	case "run":
		err = canvasCommandError("command", "invalid_value", "run 必须单独调用并走批次审批；不能和其他画布写命令混用")
	default:
		err = canvasCommandError("command", "unsupported", fmt.Sprintf("命令 %q 是写命令但尚未实现", step.Name))
	}
	return item, output, err
}

func canvasCommandNew(repo *repository.Repository, userID string, doc map[string]any, counters map[string]int64, fs *canvasCommandFS, step canvasCommandStep) (cloudAgentApprovalPreviewItem, string, error) {
	scopeID, workflowID, nodeType, title, inlinePrompt, err := canvasCommandNewArgs(step.Args)
	if err != nil {
		return cloudAgentApprovalPreviewItem{}, "", err
	}
	// heredoc 与 --prompt 单行值二选一：都给时以 heredoc 为准并拒绝歧义。
	body := step.Body
	if body != "" && inlinePrompt != "" {
		return cloudAgentApprovalPreviewItem{}, "", canvasCommandError("command", "invalid_value", "new 的 --prompt 行内值与 heredoc 正文二选一，不能同时给")
	}
	if body == "" {
		body = inlinePrompt
	}
	descriptor, err := canvasCommandCreateDescriptor(fs, nodeType, scopeID, workflowID)
	if err != nil {
		return cloudAgentApprovalPreviewItem{}, "", err
	}
	title, err = canvasCommandCreateTitle(doc, scopeID, title, descriptor)
	if err != nil {
		return cloudAgentApprovalPreviewItem{}, "", err
	}
	if err := canvasCommandValidateCreateBody(descriptor, body); err != nil {
		return cloudAgentApprovalPreviewItem{}, "", err
	}
	prefix := descriptor.Type
	if scopeID != "" {
		prefix = scopeID + "__" + descriptor.Type
	}
	id := canvasCommandNextID(doc, counters, prefix)
	position := canvasCommandNextPosition(doc, scopeID)
	metadata := descriptor.Metadata(body)
	if metadata == nil {
		metadata = map[string]any{}
	}
	node := map[string]any{
		"id": id, "type": descriptor.Type, "title": title,
		"position": position, "width": descriptor.DefaultWidth, "height": descriptor.DefaultHeight,
		"metadata": metadata,
	}
	if scopeID != "" {
		node["scopeId"] = scopeID
	}
	nodes := creationMaps(doc["nodes"])
	nodes = append(nodes, node)
	doc["nodes"] = nodes
	path := canvasCommandEntryPath(scopeID, id)
	// 字段清单只进内部信封；整份 document.Render 不再作为回执正文（省重复计费），
	// Agent 视界由统一出口的 projector 表按 writtenFields / defaultFields 投影。
	envelope := canvasNewFieldReport(repo, userID, descriptor, node, canvasNewExplicitKeys(body))
	item := cloudAgentApprovalPreviewItem{
		Operation: "new", NodeID: id, NodeTitle: title, NodeType: descriptor.Type, NodeTypeLabel: descriptor.Label,
		Summary: fmt.Sprintf("新建%s《%s》（%s）", descriptor.Label, title, path),
	}
	return item, canvasNewReceiptOutput(path, id, envelope), nil
}

func canvasCommandCreateDescriptor(fs *canvasCommandFS, nodeType, scopeID, workflowID string) (capability.Descriptor, error) {
	if workflowID != "" {
		return capability.Descriptor{}, canvasCommandError("command", "dependency", "new submap --workflow 需要在服务端实例化子画布模板；请使用 S07 的模板插入或页面「子画布形式」，本片不复制前端模板实例化逻辑")
	}
	descriptor, ok := cloudAgentNodeCapabilityForType(nodeType)
	if !ok {
		return capability.Descriptor{}, canvasCommandError("command", "invalid_type", fmt.Sprintf("未注册的节点类型 %q：可建类型从 canvas ls --types 里取", nodeType))
	}
	if descriptor.VisualOnly {
		return capability.Descriptor{}, canvasCommandError("command", "visual_only", fmt.Sprintf("%s 是人类视觉专用容器，Agent 不创建", descriptor.Label))
	}
	if nodeType == "submap" && scopeID != "" {
		return capability.Descriptor{}, canvasCommandError("command", "invalid_value", "v1 不支持嵌套 submap：submap 不能建在另一个 submap 里")
	}
	if scopeID != "" {
		parent, ok := fs.lookupNodeID(scopeID)
		if !ok || parent.Type != "submap" {
			return capability.Descriptor{}, canvasCommandError("command", "not_found", fmt.Sprintf("--in %s 不是已存在的 submap；先 ls ./submap 取真实 ID", scopeID))
		}
		if canvasCommandLocked(parent.Node) {
			return capability.Descriptor{}, canvasCommandError("command", "locked", fmt.Sprintf("子画布 %s 已锁定；请让用户解锁后再创建子节点", parent.Path))
		}
		if nodeType == "submap" {
			return capability.Descriptor{}, canvasCommandError("command", "invalid_value", "v1 不支持嵌套 submap")
		}
	}
	return descriptor, nil
}

func canvasCommandCreateTitle(doc map[string]any, scopeID, title string, descriptor capability.Descriptor) (string, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = descriptor.Label
	}
	if utf8.RuneCountInString(title) > canvasCommandMaxTitleRunes {
		return "", canvasCommandError("command", "too_long", fmt.Sprintf("标题超过 %d 字", canvasCommandMaxTitleRunes))
	}
	if strings.Contains(title, "$") {
		return "", canvasCommandError("command", "invalid_value", "标题不能含 $：本命令面没有变量展开")
	}
	if canvasCommandTitleTaken(doc, scopeID, title, "") {
		return "", canvasCommandError("command", "invalid_value", fmt.Sprintf("同一作用域已有标题《%s》的节点；请换标题或先读取目标", title))
	}
	return title, nil
}

func canvasCommandValidateCreateBody(descriptor capability.Descriptor, body string) error {
	if utf8.RuneCountInString(body) > canvasCommandMaxBodyRunes {
		return canvasCommandError("command", "too_long", fmt.Sprintf("正文超过单次写入上限 %d 字", canvasCommandMaxBodyRunes))
	}
	if body != "" && !canvasCommandHasContentField(descriptor) {
		return canvasCommandError("command", "unsupported", fmt.Sprintf("%s（%s）没有可预填的正文位；请先 new 建空节点，再写可写字段", descriptor.Label, descriptor.Type))
	}
	return nil
}

func canvasCommandEntryPath(scopeID, id string) string {
	if scopeID == "" {
		return "./" + id + "/"
	}
	return "./" + scopeID + "/" + strings.TrimPrefix(id, scopeID+"__") + "/"
}

func canvasCommandNewArgs(args []string) (scopeID, workflowID, nodeType, title, prompt string, err error) {
	rest := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		switch args[index] {
		case "--in":
			if index+1 >= len(args) {
				return "", "", "", "", "", canvasCommandError("command", "required", "new --in 缺少 submap ID")
			}
			scopeID = args[index+1]
			index++
		case "--workflow":
			if index+1 >= len(args) {
				return "", "", "", "", "", canvasCommandError("command", "required", "new --workflow 缺少模板 ID")
			}
			workflowID = args[index+1]
			index++
		case "--prompt":
			// 开关本身不进标题；紧跟其后的非开关 token 是行内值，缺省时
			// 由 4AI 词法层切出的 heredoc 正文提供（new ... --prompt <<EOF）。
			if index+1 < len(args) && !strings.HasPrefix(args[index+1], "--") {
				prompt = args[index+1]
				index++
			}
		case "--run":
			// 无值布尔开关：编译出口据此展开 run @new；写入路径只接受并忽略。
		default:
			rest = append(rest, args[index])
		}
	}
	if len(rest) == 0 {
		return "", "", "", "", "", canvasCommandError("command", "required", "new 缺少节点类型；用法：new [--in <submap>] <type> <title...> [--prompt 正文]")
	}
	nodeType = rest[0]
	title = strings.Join(rest[1:], " ")
	return scopeID, workflowID, nodeType, title, prompt, nil
}

func canvasCommandHasContentField(descriptor capability.Descriptor) bool {
	if field, ok := descriptor.Fields["content"]; ok {
		return (field.Writable || field.Editable) && field.Kind == capability.KindString
	}
	if field, ok := descriptor.PatchFields["content"]; ok {
		return field.Kind == "string"
	}
	return false
}
