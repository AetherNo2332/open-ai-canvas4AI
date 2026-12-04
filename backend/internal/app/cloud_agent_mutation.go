package app

import (
	"fmt"
	"time"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// Match the persisted canvas size ceiling so ordinary drawing/content edits
// remain undoable. Both snapshots are bounded, never arbitrary model blobs.
const cloudAgentMutationSnapshotLimit = 8 << 20

type cloudAgentMutationInput struct {
	RunID            string
	UserID           string
	CanvasID         string
	StepID           string
	Operation        string
	BeforeRevision   int64
	AfterRevision    int64
	BeforeJSON       string
	HasSubmittedTask bool
	Preview          *cloudAgentApprovalPreview
}

func cloudAgentMutationRecorderForRun(runID string) cloudAgentMutationRecorder {
	return func(repo *repository.Repository, input cloudAgentMutationInput) error {
		input.RunID = runID
		return recordCloudAgentCanvasMutation(repo, input)
	}
}

type cloudAgentMutationRecorder func(*repository.Repository, cloudAgentMutationInput) error

func recordCloudAgentCanvasMutation(repo *repository.Repository, input cloudAgentMutationInput) error {
	if input.RunID == "" || input.UserID == "" || input.CanvasID == "" || input.StepID == "" || input.Operation == "" {
		return BadAuthRequest("画布变更缺少可追踪的 Agent 操作信息")
	}
	// 撤销锚点只能来自 saveCloudAgentDocument 前后读到的 canvas.Revision：写入前是
	// repository 的 revision CAS 断言值，写入后由 CAS 就地推进。拿不到就明确报错而不是
	// 退化成 0 或哈希 —— 锚点为空会让「这一版是不是我写入的那一版」失去答案，撤销会
	// 把画布回滚到一个它并不处于的版本。
	if input.BeforeRevision <= 0 || input.AfterRevision <= input.BeforeRevision {
		return fmt.Errorf("记录 Agent 画布变更缺少写入前后的画布版本号：operation=%s stepId=%s canvasId=%s before=%d after=%d（调用方必须在 saveCloudAgentDocument 前后分别读 canvas.Revision）", input.Operation, input.StepID, input.CanvasID, input.BeforeRevision, input.AfterRevision)
	}
	mutation := &model.CloudAgentCanvasMutation{
		ID:               newID(),
		RunID:            input.RunID,
		UserID:           input.UserID,
		CanvasID:         input.CanvasID,
		StepID:           input.StepID,
		Operation:        input.Operation,
		BeforeRevision:   input.BeforeRevision,
		AfterRevision:    input.AfterRevision,
		HasSubmittedTask: input.HasSubmittedTask,
		Status:           "applied",
		CreatedAt:        time.Now().UTC(),
	}
	if len(input.BeforeJSON) <= cloudAgentMutationSnapshotLimit {
		mutation.BeforeJSON = input.BeforeJSON
	} else {
		mutation.Status = "not_undoable"
	}
	return repo.CreateCloudAgentCanvasMutation(mutation)
}
