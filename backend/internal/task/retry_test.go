package task

import (
	"errors"
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

type retryStubHost struct {
	draining bool
	features error
}

func (h retryStubHost) Draining() bool { return h.draining }
func (h retryStubHost) DecryptInput(string) (string, error) {
	return "{}", nil
}
func (h retryStubHost) RequireTaskFeatures(string, string, string, string, string, map[string]any) error {
	return h.features
}
func (h retryStubHost) PrepareLogicalRetry(*model.Task, map[string]any) error { return nil }
func (h retryStubHost) RequireCustomChannels(map[string]any) error            { return nil }
func (h retryStubHost) CappedRetryBillingOrder(string, *model.Task, map[string]any) (*model.BillingOrder, error) {
	return nil, nil
}
func (h retryStubHost) ActiveTaskLimit() (int, error)                    { return 10, nil }
func (h retryStubHost) EnsureProjectActive(string, string) error         { return nil }
func (h retryStubHost) CheckRetryEligibility(string) error               { return nil }
func (h retryStubHost) Log(string, string, string, string, string) error { return nil }

func TestRetryRejectsDrainingAndAgentOrigin(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-agent", "user-1")
	value.Status = model.TaskStatusFailed
	value.InputJSON = `{"metadata":{"source":"cloud_agent"}}`
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	_, err := NewRetryer(repo, retryStubHost{}).Retry("user-1", value.ID)
	var life *LifecycleError
	if !errors.As(err, &life) || life.Status != 400 || life.Message == "" {
		t.Fatalf("agent origin retry = %v", err)
	}
	_, err = NewRetryer(repo, retryStubHost{draining: true}).Retry("user-1", value.ID)
	if !errors.As(err, &life) || life.Status != 503 || !life.Retryable {
		t.Fatalf("draining retry = %v", err)
	}
}

func TestValidateRetryStateRejectsTerminalAndCreativeConflicts(t *testing.T) {
	creationID := "submission-1"
	cases := []struct {
		value  *model.Task
		status int
	}{
		{&model.Task{Status: model.TaskStatusSucceeded}, 0},
		{&model.Task{Status: model.TaskStatusFailed, CreationSubmissionID: &creationID}, 409},
		{&model.Task{Status: model.TaskStatusFailed, ProviderCancelStatus: model.ProviderCancelStatusRequested}, 400},
		{&model.Task{Status: model.TaskStatusFailed, MediaRecoveryJSON: "{}"}, 400},
	}
	for _, tc := range cases {
		err := ValidateRetryState(tc.value)
		if tc.status == 0 {
			if err == nil || !containsMessage(err, "only failed") {
				t.Fatalf("terminal task must be rejected: %v", err)
			}
			continue
		}
		var life *LifecycleError
		if !errors.As(err, &life) || life.Status != tc.status {
			t.Fatalf("state %+v = %v", tc.value, err)
		}
	}
}

func containsMessage(err error, want string) bool {
	return err != nil && strings.Contains(err.Error(), want)
}
