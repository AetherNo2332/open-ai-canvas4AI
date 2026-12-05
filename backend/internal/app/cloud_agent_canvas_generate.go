package app

// canvas run 的生成端口：run 已是门面计划里的普通 op（EffectGenerate），
// 本文件只把 op 接到 4AI 既有媒体批次状态机，并承担 new --run 的编译期展开
// 与 @new 的内存态节点绑定。审批状态机、批次提交与回写仍复用既有实现。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"yingce/backend/internal/canvascommand"
)

// canvasGenerateDeclaration 是 new --run 展开出的 run @new 在审批期可用的声明：
// 节点还没落库，报价与审批只能基于 new 的类型、标题与正文。
type canvasGenerateDeclaration struct {
	Mode   string
	Title  string
	Prompt string
}

// canvasExpandNewRun 在编译出口把 `new ... --run` 展开成 `new ... && run @new`。
// PrepareApproval 与 Execute 都经同一个 Compile，审批报价与执行因此拿同一份计划。
func canvasExpandNewRun(steps []canvascommand.CompiledStep) []canvascommand.CompiledStep {
	out := make([]canvascommand.CompiledStep, 0, len(steps)+1)
	for _, step := range steps {
		out = append(out, step)
		if step.Name != "new" || !canvasArgsContain(step.Args, "--run") {
			continue
		}
		out = append(out, canvascommand.CompiledStep{
			Name: "run", Args: []string{"@new"}, Source: "run @new",
			Connector: canvascommand.ConnectorAnd, BindPrev: true,
		})
	}
	return out
}

func canvasArgsContain(args []string, want string) bool {
	for _, arg := range args {
		if arg == want {
			return true
		}
	}
	return false
}

// canvasNewRunDeclaration 从 new op 的源码读出 run @new 的目标声明。
func canvasNewRunDeclaration(command string) (canvasGenerateDeclaration, error) {
	steps, err := canvasCommandCompile(command)
	if err != nil {
		return canvasGenerateDeclaration{}, err
	}
	if len(steps) != 1 || steps[0].Name != "new" {
		return canvasGenerateDeclaration{}, canvasCommandError("command", "invalid_value", "run @new 只能绑定紧邻的一条 new 命令")
	}
	_, workflowID, nodeType, title, inline, err := canvasCommandNewArgs(steps[0].Args)
	if err != nil {
		return canvasGenerateDeclaration{}, err
	}
	if workflowID != "" {
		return canvasGenerateDeclaration{}, canvasCommandError("command", "unsupported", "new --workflow 不支持 --run")
	}
	mode := strings.ToLower(strings.TrimSpace(nodeType))
	if !canvasRunMediaType(mode) {
		return canvasGenerateDeclaration{}, canvasCommandError("command", "invalid_value", fmt.Sprintf("new --run 只支持 image/video/audio，%q 不能直接生成", nodeType))
	}
	prompt := strings.TrimSpace(steps[0].Body)
	if prompt == "" {
		prompt = strings.TrimSpace(inline)
	}
	if prompt == "" {
		return canvasGenerateDeclaration{}, canvasCommandError("command", "required", "new --run 需要 --prompt 或 heredoc 正文作为生成提示词")
	}
	return canvasGenerateDeclaration{Mode: mode, Title: title, Prompt: prompt}, nil
}

// canvasGenerateTargetNodeID 取展开后 run 命令的唯一目标节点：门面已把 @new
// 替换成前序 new 真实产出的 nodeID，因此这里只接受单个位置参数。
func canvasGenerateTargetNodeID(command string) (string, error) {
	steps, err := canvasCommandCompile(command)
	if err != nil {
		return "", err
	}
	if len(steps) != 1 || steps[0].Name != "run" {
		return "", canvasCommandError("command", "invalid_value", "生成端口只接受单条 run 命令")
	}
	for _, arg := range steps[0].Args {
		if !strings.HasPrefix(strings.TrimSpace(arg), "--") {
			return strings.TrimSpace(arg), nil
		}
	}
	return "", canvasCommandError("command", "required", "run 缺少目标节点")
}

func (a *canvasCommandAdapter) nodeModels() *cloudAgentNodeModels {
	return &cloudAgentNodeModels{service: a.service, repo: a.repo, userID: a.userID}
}

// --- GeneratePort ---

func (a *canvasCommandAdapter) PrepareGenerate(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, ref *canvascommand.Call) (canvascommand.GeneratePreview, error) {
	if a.run == nil || a.state == nil || a.repo == nil {
		return canvascommand.GeneratePreview{}, errors.New("生成审批缺少运行态或仓库")
	}
	appCall := fromFacadeCall(call)
	runArgs, err := canvasRunArgsForCall(appCall)
	if err != nil {
		return canvascommand.GeneratePreview{}, err
	}
	var prepared []cloudAgentMediaBatchPrepared
	var total int64
	if ref != nil {
		decl, declErr := canvasNewRunDeclaration(ref.Command)
		if declErr != nil {
			return canvascommand.GeneratePreview{}, declErr
		}
		nodeID, idErr := a.simulatedNewNodeID(fromFacadeCall(*ref))
		if idErr != nil {
			return canvascommand.GeneratePreview{}, idErr
		}
		prepared, total, err = a.prepareDeclaredGenerate(appCall, decl, nodeID)
	} else {
		var args cloudAgentMediaBatchArgs
		var doc map[string]any
		args, doc, err = cloudAgentCanvasRunBatchArgs(a.repo, a.userID, a.canvasID, appCall)
		if err == nil {
			prepared, total, _, err = a.service.prepareCloudAgentBatchItems(a.run, a.state, appCall, args, doc)
		}
	}
	if err != nil {
		return canvascommand.GeneratePreview{}, err
	}
	if len(prepared) == 0 {
		return canvascommand.GeneratePreview{}, errors.New("run 没有可提交的节点")
	}
	// 审批前先按同一套并发/预算判据拦一次，避免用户批了卡却在执行期才失败。
	limit, _, _ := cloudAgentBatchConcurrency(a.policy, cloudAgentMediaBatchArgs{Concurrency: runArgs.Concurrency, MaxRetries: runArgs.MaxRetries})
	if active, countErr := a.service.repo.ActiveTaskCountForUser(a.run.UserID); countErr == nil && active >= int64(limit) {
		return canvascommand.GeneratePreview{}, BadAuthRequest(fmt.Sprintf("当前已有 %d 个任务在排队或运行，达到同时任务上限；请等它们完成后再申请批次", active))
	}
	videoSeconds := 0
	for _, entry := range prepared {
		videoSeconds += entry.plan.Args.Duration
	}
	if err := a.validateGenerateBudget(cloudAgentMediaBatchArgs{Mode: prepared[0].plan.Args.Mode, Concurrency: runArgs.Concurrency, Canary: runArgs.Canary, MaxRetries: runArgs.MaxRetries}, prepared, total, videoSeconds); err != nil {
		return canvascommand.GeneratePreview{}, err
	}
	batch := a.newGenerateBatch(runArgs, prepared, total)
	return canvascommand.GeneratePreview{Details: cloudAgentCanvasGenerateDetails(batch, prepared)}, nil
}

func (a *canvasCommandAdapter) SubmitGenerate(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call, ref *canvascommand.Call) (any, error) {
	if a.run == nil || a.state == nil || a.repo == nil {
		return nil, errors.New("生成提交缺少运行态或仓库")
	}
	appCall := fromFacadeCall(call)
	runArgs, err := canvasRunArgsForCall(appCall)
	if err != nil {
		return nil, err
	}
	_, args, prepared, total, videoSeconds, err := a.prepareGenerateSubmission(appCall, runArgs, ref, call.Command)
	if err != nil {
		return nil, err
	}
	limit, _, _ := cloudAgentBatchConcurrency(a.policy, args)
	if active, countErr := a.service.repo.ActiveTaskCountForUser(a.run.UserID); countErr == nil && active >= int64(limit) {
		return nil, BadAuthRequest(fmt.Sprintf("当前已有 %d 个任务在排队或运行，达到同时任务上限；请等它们完成后再提交批次", active))
	}
	if err := a.validateGenerateBudget(args, prepared, total, videoSeconds); err != nil {
		return nil, err
	}
	batch := a.newGenerateBatch(runArgs, prepared, total)
	batch.Phase = cloudAgentMediaBatchPhaseRunning
	if batch.Canary {
		batch.Phase = cloudAgentMediaBatchPhaseCanary
	}
	batch.Items = make([]cloudAgentMediaBatchItem, 0, len(prepared))
	for _, entry := range prepared {
		batch.Items = append(batch.Items, entry.item)
	}
	if raw, err := json.Marshal(batch); err != nil {
		return nil, err
	} else if len(raw) > cloudAgentMediaBatchStateLimit {
		return nil, canvasCommandError("command", "too_long", "本批条目的提示词合计过长，请拆成两批")
	}
	latestDoc, err := a.createGenerateDrafts(prepared)
	if err != nil {
		return nil, err
	}
	a.state.MediaBatch = batch
	if a.state.ServerSnapshotHashes == nil {
		a.state.ServerSnapshotHashes = map[string]string{}
	}
	a.state.ServerSnapshotHashes["mediasnapshothash"] = cloudAgentMediaContentHash(latestDoc)
	summary := cloudAgentCanvasGenerateReceipt(batch, prepared)
	return map[string]any{"output": summary, "summary": summary, "batchId": batch.ID, "batch": cloudAgentMediaBatchSummary(batch, false)}, nil
}

// --- 批次准备与提交 ---

func (a *canvasCommandAdapter) prepareGenerateSubmission(appCall cloudAgentCall, runArgs canvasRunArgs, ref *canvascommand.Call, command string) (map[string]any, cloudAgentMediaBatchArgs, []cloudAgentMediaBatchPrepared, int64, int, error) {
	if ref != nil {
		decl, err := canvasNewRunDeclaration(ref.Command)
		if err != nil {
			return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
		}
		nodeID, err := canvasGenerateTargetNodeID(command)
		if err != nil {
			return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
		}
		_, _, doc, err := a.repo.CanvasDocumentMap(a.userID, a.canvasID)
		if err != nil {
			return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
		}
		prepared, total, err := a.prepareDeclaredGenerate(appCall, decl, nodeID)
		if err != nil {
			return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
		}
		videoSeconds := 0
		for _, entry := range prepared {
			videoSeconds += entry.plan.Args.Duration
		}
		args := cloudAgentMediaBatchArgs{Mode: decl.Mode, Concurrency: runArgs.Concurrency, Canary: runArgs.Canary, MaxRetries: runArgs.MaxRetries}
		return doc, args, prepared, total, videoSeconds, nil
	}
	args, doc, err := cloudAgentCanvasRunBatchArgs(a.repo, a.userID, a.canvasID, appCall)
	if err != nil {
		return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
	}
	prepared, total, videoSeconds, err := a.service.prepareCloudAgentBatchItems(a.run, a.state, appCall, args, doc)
	if err != nil {
		return nil, cloudAgentMediaBatchArgs{}, nil, 0, 0, err
	}
	return doc, args, prepared, total, videoSeconds, nil
}

// prepareDeclaredGenerate 为 new --run 做一次不扣费试准入：目标节点由 new 的
// 声明给出，报价与模型解析仍走 generate_media 的同一条准入链路。
func (a *canvasCommandAdapter) prepareDeclaredGenerate(call cloudAgentCall, decl canvasGenerateDeclaration, nodeID string) ([]cloudAgentMediaBatchPrepared, int64, error) {
	itemArgs := cloudAgentMediaArgs{Mode: decl.Mode, Prompt: decl.Prompt, Title: decl.Title, NodeID: nodeID}
	probe := cloudAgentMediaBatchProbeState(a.state)
	entry, err := a.service.prepareCloudAgentGenerateItem(a.run, probe, call, 0, itemArgs)
	if err != nil {
		return nil, 0, err
	}
	return []cloudAgentMediaBatchPrepared{entry}, entry.item.Amount, nil
}

func (a *canvasCommandAdapter) simulatedNewNodeID(ref cloudAgentCall) (string, error) {
	plan, err := prepareCloudAgentCanvasCommandPlan(a.repo, a.userID, a.canvasID, ref, &cloudAgentCanvasWriteContext{Models: a.nodeModels()})
	if err != nil {
		return "", err
	}
	if len(plan.Preview.Items) == 0 || strings.TrimSpace(plan.Preview.Items[0].NodeID) == "" {
		return "", errors.New("new 预览没有产出节点 ID")
	}
	return plan.Preview.Items[0].NodeID, nil
}

func (a *canvasCommandAdapter) newGenerateBatch(runArgs canvasRunArgs, prepared []cloudAgentMediaBatchPrepared, total int64) *cloudAgentMediaBatch {
	_, concurrency, maxRetries := cloudAgentBatchConcurrency(a.policy, cloudAgentMediaBatchArgs{
		Concurrency: runArgs.Concurrency, MaxRetries: runArgs.MaxRetries, Canary: runArgs.Canary,
	})
	modelName := ""
	if len(prepared) > 0 {
		modelName = prepared[0].model
	}
	return &cloudAgentMediaBatch{
		ID: a.generateBatchID(), CallID: a.call.ID, Mode: prepared[0].plan.Args.Mode, ModelName: modelName,
		Phase: cloudAgentMediaBatchPhaseApproval, Concurrency: concurrency,
		Canary: runArgs.Canary && len(prepared) > 1, MaxRetries: maxRetries,
		CapMicrocredits: total * int64(1+maxRetries),
	}
}

func (a *canvasCommandAdapter) generateBatchID() string {
	return fmt.Sprintf("%s-%d-%d", a.run.ID, a.state.Step, a.state.CallIndex)
}

// createGenerateDrafts 在提交事务里把待生成配置投影到目标节点，返回最新画布文档。
func (a *canvasCommandAdapter) createGenerateDrafts(prepared []cloudAgentMediaBatchPrepared) (map[string]any, error) {
	resourceIDs := make([]string, 0)
	seen := map[string]bool{}
	latestDoc := map[string]any(nil)
	for _, entry := range prepared {
		_, _, doc, err := a.repo.CanvasDocumentMap(a.userID, a.canvasID)
		if err != nil {
			return nil, err
		}
		latestDoc = doc
		entry.plan.Args.SnapshotHash = cloudAgentMediaContentHash(doc)
		if err := createCloudAgentMediaNode(a.repo, a.userID, a.canvasID, entry.plan, nil, a.policy, a.recorder); err != nil {
			return nil, err
		}
		for _, id := range entry.item.ResourceIDs {
			if !seen[id] {
				seen[id] = true
				resourceIDs = append(resourceIDs, id)
			}
		}
	}
	if len(resourceIDs) > 0 {
		if err := a.repo.UpsertCloudAgentResourceLeases(a.userID, a.run.ID, a.generateBatchID(), resourceIDs, time.Now().UTC().Add(cloudAgentMediaBatchLeaseLifetime)); err != nil {
			return nil, err
		}
	}
	return latestDoc, nil
}

func (a *canvasCommandAdapter) validateGenerateBudget(args cloudAgentMediaBatchArgs, prepared []cloudAgentMediaBatchPrepared, total int64, videoSeconds int) error {
	budget := a.state.Request.Budget
	if budget.MaxGenerationTasks > 0 && a.state.Generations+len(prepared) > budget.MaxGenerationTasks {
		return cloudAgentFieldError("items", "item_count", fmt.Sprintf("本轮最多还能生成 %d 条，本批有 %d 条；请拆批，或请用户调高本轮生成次数预算", budget.MaxGenerationTasks-a.state.Generations, len(prepared)))
	}
	if args.Mode == "video" && budget.MaxVideoSeconds > 0 && a.state.VideoSeconds+videoSeconds > budget.MaxVideoSeconds {
		return cloudAgentFieldError("items", "item_count", fmt.Sprintf("本批视频共 %d 秒，超过本轮剩余视频时长预算 %d 秒；请拆批，或请用户调高预算", videoSeconds, budget.MaxVideoSeconds-a.state.VideoSeconds))
	}
	orders, err := a.service.repo.BillingOrdersByTaskIDs(a.run.UserID, a.state.TaskIDs)
	if err != nil {
		return err
	}
	remaining := int64(math.Floor(budget.MaxCredits * float64(CreditScale)))
	for _, order := range orders {
		remaining -= order.AmountMicrocredits
	}
	if total > remaining {
		return cloudAgentFieldError("items", "item_count", fmt.Sprintf("本批预计 %s，超过本轮剩余积分预算 %s；请拆批，或请用户调高本轮积分预算", cloudAgentCreditsLabel(total), cloudAgentCreditsLabel(remaining)))
	}
	return nil
}

func cloudAgentCanvasGenerateDetails(batch *cloudAgentMediaBatch, prepared []cloudAgentMediaBatchPrepared) []string {
	details := []string{fmt.Sprintf("条目：%d", len(prepared))}
	if batch.ModelName != "" {
		details = append(details, "模型："+truncateRunes(batch.ModelName, 80))
	}
	spec := make([]string, 0, 4)
	if len(prepared) > 0 {
		first := prepared[0].plan.Args
		for _, value := range []string{first.Size, first.Quality, first.ImageResolution} {
			if strings.TrimSpace(value) != "" {
				spec = append(spec, strings.TrimSpace(value))
			}
		}
		if first.Duration > 0 {
			spec = append(spec, fmt.Sprintf("%d 秒", first.Duration))
		}
	}
	if len(spec) > 0 {
		details = append(details, "规格："+strings.Join(spec, " · "))
	}
	var total int64
	for _, entry := range prepared {
		total += entry.item.Amount
	}
	if total > 0 {
		details = append(details, "预估："+cloudAgentCreditsLabel(total))
	}
	if batch.Concurrency > 0 {
		details = append(details, fmt.Sprintf("并发：%d", batch.Concurrency))
	}
	if batch.MaxRetries > 0 {
		details = append(details, fmt.Sprintf("每条最多重试 %d 次", batch.MaxRetries))
	}
	if batch.Canary {
		details = append(details, "先试跑第 1 条，其余等待放行")
	}
	return details
}

func cloudAgentCanvasGenerateReceipt(batch *cloudAgentMediaBatch, prepared []cloudAgentMediaBatchPrepared) string {
	label := map[string]string{"image": "图片", "video": "视频", "audio": "音频"}[batch.Mode]
	summary := fmt.Sprintf("已提交 %d 个%s生成任务（批次 %s）", len(prepared), label, batch.ID)
	if batch.Canary {
		summary += fmt.Sprintf("；先试跑第 1 条，其余 %d 条等待 media_batch_control(action=continue) 放行", len(prepared)-1)
	}
	return summary
}

// --- NodeRefPort ---

func (a *canvasCommandAdapter) CreatedNodeID(callID string) string {
	if a.createdNodeIDs == nil {
		return ""
	}
	return a.createdNodeIDs[callID]
}

// ResolveCreatedNode 是恢复重放时的兜底：按 new 的声明（作用域 + 类型 + 标题）
// 在画布上重新定位同一个节点。标题在同一作用域内唯一，因此不需要持久化 ID。
func (a *canvasCommandAdapter) ResolveCreatedNode(ctx context.Context, runtime canvascommand.Context, call canvascommand.Call) (string, error) {
	steps, err := canvasCommandCompile(call.Command)
	if err != nil {
		return "", err
	}
	if len(steps) != 1 || steps[0].Name != "new" {
		return "", errors.New("节点引用只能指向前序 new 命令")
	}
	scopeID, _, nodeType, title, _, err := canvasCommandNewArgs(steps[0].Args)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(title) == "" {
		if descriptor, ok := cloudAgentNodeCapabilityForType(nodeType); ok {
			title = descriptor.Label
		}
	}
	canvas, _, doc, err := a.repo.CanvasDocumentMap(a.userID, a.canvasID)
	if err != nil {
		return "", err
	}
	fs := newCanvasCommandFS(a.canvasID, doc, canvas.Revision)
	for _, entry := range fs.nodes {
		if entry.Type != nodeType || strings.TrimSpace(stringValue(entry.Node["title"])) != title {
			continue
		}
		if scopeID != "" && entry.ScopeID != scopeID {
			continue
		}
		return entry.ID, nil
	}
	return "", nil
}
