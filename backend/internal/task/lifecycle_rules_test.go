package task

import (
	"encoding/json"
	"errors"
	"testing"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

func TestHasAgentOriginReadsTrustedMetadata(t *testing.T) {
	if !HasAgentOrigin(`{"metadata":{"source":"cloud_agent"}}`) {
		t.Fatal("cloud_agent origin not detected")
	}
	if HasAgentOrigin(`{"metadata":{"source":"canvas"}}`) || HasAgentOrigin(`not-json`) {
		t.Fatal("non-agent origin detected")
	}
}

func TestUpstreamSubmittedAndCancellationStages(t *testing.T) {
	if !UpstreamSubmitted(&model.Task{Status: model.TaskStatusQueued, ProviderRequestID: "req"}) {
		t.Fatal("provider request id must block user cancellation")
	}

	if !UpstreamSubmitted(&model.Task{Status: model.TaskStatusRunning, Stage: "生成中"}) {
		t.Fatal("unknown running stage must block cancellation")
	}
	if StageAllowsUserCancellation(model.TaskStatusRunning, "queued") != true {
		t.Fatal("queued stage must allow cancellation")
	}
	if StageAllowsUserCancellation(model.TaskStatusSucceeded, "") {
		t.Fatal("terminal task must not allow cancellation")
	}
}

func TestAuthorizeRetryBillingReleaseRequiresLockedEvidence(t *testing.T) {
	repo, _ := taskTestRepo(t)
	result := &model.Task{ID: "t", ResultJSON: "{}"}
	if err := AuthorizeRetryBillingRelease(repo, result, &model.BillingOrder{ID: "o"}); !errors.Is(err, repository.ErrTaskBillingReview) {
		t.Fatalf("persisted result must require review: %v", err)
	}
	diagnostic, _ := json.Marshal(model.TaskExecutionDiagnostic{TaskSubmitted: false, SubmissionOutcome: "not_submitted"})
	notSent := &model.Task{ID: "t", ExecutionDiagnosticJSON: string(diagnostic)}
	if err := AuthorizeRetryBillingRelease(repo, notSent, &model.BillingOrder{ID: "o"}); err != nil {
		t.Fatalf("not_submitted retry should release: %v", err)
	}
}
