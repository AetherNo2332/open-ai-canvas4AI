package app

import (
	"context"
	"encoding/json"
	"maps"

	"yingce/backend/internal/canvascommand"
	"yingce/backend/internal/canvascommand/execute"
	"yingce/backend/internal/canvascommand/plan"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

func (s *Service) runCanvasCommandFacade(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, repo *repository.Repository, policy RuntimePolicySetting) (any, *plan.PlanState, error) {
	// Keep the entire program atomic even when a business refusal is recorded
	// as a successful checkpoint containing an error receipt.
	staged := *state
	staged.Events = append([]CloudAgentEvent(nil), state.Events...)
	staged.ServerSnapshotHashes = maps.Clone(state.ServerSnapshotHashes)
	if state.CanvasRead != nil {
		raw, err := json.Marshal(state.CanvasRead)
		if err != nil {
			return nil, nil, err
		}
		staged.CanvasRead = &cloudAgentCanvasReadLedger{}
		if err := json.Unmarshal(raw, staged.CanvasRead); err != nil {
			return nil, nil, err
		}
	}
	var receipt any
	var cursor *plan.PlanState
	err := repo.Transaction(func(tx *repository.Repository) error {
		var err error
		receipt, cursor, err = s.executeCanvasCommandProgram(run, &staged, call, tx, policy)
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	state.Events, state.CanvasRead = staged.Events, staged.CanvasRead
	// 生成 op 在门面执行里把批次写进 staged；提交成功后随检查点一起落盘。
	state.MediaBatch = staged.MediaBatch
	state.ServerSnapshotHashes = staged.ServerSnapshotHashes
	return receipt, cursor, nil
}

func (s *Service) executeCanvasCommandProgram(run *model.CloudAgentExecution, state *cloudAgentRuntime, call cloudAgentCall, repo *repository.Repository, policy RuntimePolicySetting) (execute.Receipt, *plan.PlanState, error) {
	facadeService := s.canvasCommandFacadeFor(run, state, call, repo, policy, cloudAgentCanvasEventRecorder(run.ID, state))
	runtime := canvasCommandRuntimeFor(run.UserID, state)
	compiled, err := facadeService.Compile(context.Background(), toFacadeCall(call))
	if err != nil {
		return execute.Receipt{}, nil, err
	}
	cursor := state.CanvasPlanState
	if cursor == nil || cursor.PlanID != call.ID {
		cursor = &plan.PlanState{PlanID: call.ID}
	} else {
		// Execute mutates its cursor. Preserve runtime state until the enclosing
		// business-write transaction has committed successfully.
		raw, cloneErr := json.Marshal(cursor)
		if cloneErr != nil {
			return execute.Receipt{}, nil, cloneErr
		}
		var copied plan.PlanState
		if cloneErr := json.Unmarshal(raw, &copied); cloneErr != nil {
			return execute.Receipt{}, nil, cloneErr
		}
		cursor = &copied
	}
	approved := state.Approval != nil && state.Approval.Decision == "approve" &&
		state.Approval.CallHash == cloudAgentApprovalCallHash(call)
	for _, op := range compiled.Ops {
		if cursor.DecisionFor(op.ID) != "" {
			continue
		}
		autoGenerate := runtime.PermissionMode == "auto" && op.Effect == canvascommand.EffectGenerate
		if approved || autoGenerate || (runtime.PermissionMode == "auto" && op.Effect == canvascommand.EffectDataWrite) {
			cursor.Decide(op.ID, "approve")
		}
	}
	receipt, nextState, err := facadeService.Execute(context.Background(), runtime, toFacadeCall(call), cursor)
	if err != nil {
		return receipt, nil, err
	}
	// The caller stores the cursor only after the receipt transaction succeeds.
	return receipt, nextState, nil
}
