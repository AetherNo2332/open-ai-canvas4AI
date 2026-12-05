package app

import (
	"encoding/json"

	"yingce/backend/internal/model"
)

func (s *Service) prepareCloudAgentBatchItems(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, args cloudAgentMediaBatchArgs, doc map[string]any) ([]cloudAgentMediaBatchPrepared, int64, int, error) {
	probe := cloudAgentMediaBatchProbeState(state)
	prepared := make([]cloudAgentMediaBatchPrepared, 0, len(args.Items))
	var total int64
	videoSeconds := 0
	for index := range args.Items {
		itemArgs, err := cloudAgentMediaBatchItemArgs(doc, args, index)
		if err != nil {
			return nil, 0, 0, err
		}
		entry, err := s.prepareCloudAgentGenerateItem(run, probe, call, index, itemArgs)
		if err != nil {
			return nil, 0, 0, err
		}
		total += entry.item.Amount
		videoSeconds += entry.plan.Args.Duration
		prepared = append(prepared, entry)
	}
	return prepared, total, videoSeconds, nil
}

// prepareCloudAgentGenerateItem 对单条生成做不扣费试准入：报价、模型名与稳定
// 哈希都从这里产出，批次审批与提交必须共用同一条链路。
func (s *Service) prepareCloudAgentGenerateItem(run *model.CloudAgentExecution, probe *cloudAgentRuntime, call cloudAgentCall, index int, itemArgs cloudAgentMediaArgs) (cloudAgentMediaBatchPrepared, error) {
	itemCall, err := cloudAgentMediaBatchItemCall(call.ID, index, itemArgs)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, err
	}
	req, plan, err := s.prepareCloudAgentInternalMedia(run, probe, itemCall, itemArgs)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, cloudAgentMediaBatchItemAdmissionError(index, err)
	}
	preparation := &creationTaskPreparation{}
	req.creationPrepare = preparation
	task, err := s.CreateTask(run.UserID, req)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, cloudAgentMediaBatchItemAdmissionError(index, err)
	}
	if err := applyCloudAgentResolvedMediaDefaults(&req, plan, task); err != nil {
		return cloudAgentMediaBatchPrepared{}, cloudAgentMediaBatchItemAdmissionError(index, err)
	}
	resolvedHash, err := cloudAgentResolvedMediaHash(task)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, err
	}
	specHash, err := cloudAgentResolvedMediaSpecHash(task)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, err
	}
	modelName, err := s.cloudAgentMediaModelName(plan.Args)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, cloudAgentMediaBatchItemAdmissionError(index, err)
	}
	stored := plan.Args
	stored.Prompt, stored.SnapshotHash = itemArgs.Prompt, ""
	raw, err := json.Marshal(stored)
	if err != nil {
		return cloudAgentMediaBatchPrepared{}, err
	}
	amount := int64(0)
	if preparation.Order != nil {
		amount = preparation.Order.AmountMicrocredits
	}
	return cloudAgentMediaBatchPrepared{plan: plan, model: modelName, item: cloudAgentMediaBatchItem{
		NodeID: plan.Args.NodeID, Title: plan.Args.Title, Arguments: string(raw), ResolvedHash: resolvedHash, SpecHash: specHash,
		Amount: amount, Duration: plan.Args.Duration, PinnedRoute: pinnedRouteFromPreparedTask(task, preparation.Order),
		ResourceIDs: cloudAgentMediaBatchResourceIDs(req.Input), Status: cloudAgentMediaBatchItemPending,
	}}, nil
}

func cloudAgentBatchConcurrency(policy RuntimePolicySetting, args cloudAgentMediaBatchArgs) (int, int, int) {
	limit := policy.Task.ActiveTaskLimit
	if limit <= 0 {
		limit = 1
	}
	concurrency := args.Concurrency
	if concurrency == 0 {
		concurrency = cloudAgentMediaBatchDefaultSlots
	}
	if concurrency > limit {
		concurrency = limit
	}
	maxRetries := 1
	if args.MaxRetries != nil {
		maxRetries = *args.MaxRetries
	}

	return limit, concurrency, maxRetries
}
