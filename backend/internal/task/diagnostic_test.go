package task

import (
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

func TestDiagnosticReportsSubmissionAndBilling(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-1", "user-1")
	value.Status = model.TaskStatusRunning
	value.ProviderRequestID = "req-1"
	value.BillingOrderID = "order-1"
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{
		ID: "order-1", UserID: "user-1", TaskID: "task-1", Status: model.BillingStatusReserved,
		ReservedAmountMicrocredits: 2_500_000,
	}).Error; err != nil {
		t.Fatal(err)
	}
	facts := Diagnostic(repo, value)
	if facts["submissionOutcome"] != "accepted" || facts["taskSubmitted"] != true {
		t.Fatalf("submission facts wrong: %+v", facts)
	}
	billing, ok := facts["billing"].(map[string]any)
	if !ok || billing["chargeState"] != "pending" || billing["reservedCredits"] != 2.5 {
		t.Fatalf("billing facts wrong: %+v", facts["billing"])
	}
	if Diagnostic(repo, nil)["taskStatus"] != "unavailable" {
		t.Fatal("nil task must be unavailable")
	}
}

func TestDiagnosticKeepsUnavailableBillingShape(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-2", "user-1")
	value.BillingOrderID = "other-order"
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{ID: "other-order", UserID: "other", TaskID: "other-task", Status: model.BillingStatusSettled}).Error; err != nil {
		t.Fatal(err)
	}
	billing, ok := Diagnostic(repo, value)["billing"].(map[string]any)
	if !ok || billing["stateAvailable"] != false || billing["status"] != nil {
		t.Fatalf("cross-owner billing must stay unavailable: %#v", billing)
	}
}

func TestSubmissionOutcomeFollowsLocalStatus(t *testing.T) {
	for _, tc := range []struct {
		status model.TaskStatus
		want   string
	}{
		{model.TaskStatusQueued, "queued"},
		{model.TaskStatusRunning, "submitted"},
		{model.TaskStatusSucceeded, "completed"},
		{model.TaskStatusFailed, "completed"},
	} {
		value := &model.Task{Status: tc.status}
		if got := SubmissionOutcome(value); got != tc.want {
			t.Fatalf("status %s outcome = %q, want %q", tc.status, got, tc.want)
		}
	}
}

func TestSafeMediaTaskErrorRejectsProviderDetails(t *testing.T) {
	if got := SafeMediaTaskError(&model.Task{Error: "https://private.invalid?token=x"}); got != "媒体任务未成功" {
		t.Fatalf("sensitive error leaked: %q", got)
	}
	if got := SafeMediaTaskError(&model.Task{Error: "尺寸不符合要求"}); got != "尺寸不符合要求" {
		t.Fatalf("safe error changed: %q", got)
	}
	if got := SafeMediaTaskError(nil); got != "媒体任务未成功" {
		t.Fatalf("nil task = %q", got)
	}
	if got := SafeMediaTaskError(&model.Task{Error: strings.Repeat("长", 300)}); len([]rune(got)) != 241 {
		t.Fatalf("long error not truncated: %d", len([]rune(got)))
	}
}
