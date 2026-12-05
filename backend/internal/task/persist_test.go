package task

import (
	"errors"
	"strings"
	"testing"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

type persistStubHost struct {
	createErr  error
	existing   *model.Task
	activities int
	logs       int
	protected  bool
}

func (h *persistStubHost) ProtectSecrets(input map[string]any) error {
	h.protected = true
	metadata, _ := input["metadata"].(map[string]any)
	if metadata != nil && metadata["secret"] != nil {
		delete(metadata, "secret")
	}
	return nil
}
func (h *persistStubHost) CreateTaskWithinQuota(value *model.Task, order *model.BillingOrder, after repository.TaskCreateHook) error {
	if h.createErr != nil {
		return h.createErr
	}
	if after != nil {
		_ = after(nil, value)
	}
	return nil
}
func (h *persistStubHost) AdmissionTaskForID(string, string) *model.Task { return h.existing }
func (h *persistStubHost) RecordActivity(string, string, int)            { h.activities++ }
func (h *persistStubHost) Log(string, string, string, string, string) error {
	h.logs++
	return nil
}

func TestPersistAdmittedSerializesAndRecords(t *testing.T) {
	host := &persistStubHost{}
	value := &model.Task{ID: "task-1", UserID: "user-1"}
	called := false
	taskValue, err := PersistAdmitted(host, PersistRequest{
		UserID: "user-1", Task: value, Input: map[string]any{"metadata": map[string]any{"secret": "x"}},
		Order: &model.BillingOrder{ID: "order-1"}, ClientOperationID: "client-1", ActiveTaskLimit: 5,
		AfterCreate: func(_ *repository.Repository, created *model.Task) error { called = true; return nil },
	})
	if err != nil || taskValue == nil {
		t.Fatalf("persist = %+v %v", taskValue, err)
	}
	if !called || !host.protected || host.activities != 1 || host.logs != 1 {
		t.Fatalf("host side effects = %+v", host)
	}
	if taskValue.BillingOrderID != "order-1" || !strings.Contains(taskValue.InputJSON, "client-1") {
		t.Fatalf("persisted task = %+v", taskValue)
	}
	if strings.Contains(taskValue.InputJSON, "secret") {
		t.Fatalf("protect secrets not applied: %s", taskValue.InputJSON)
	}
}

func TestPersistAdmittedMapsQuotaErrorsAndReplaysAdmission(t *testing.T) {
	host := &persistStubHost{createErr: repository.ErrActiveTaskLimit}
	_, err := PersistAdmitted(host, PersistRequest{Task: &model.Task{ID: "task-1"}, ActiveTaskLimit: 3})
	var life *LifecycleError
	if !errors.As(err, &life) || life.Status != 400 || !strings.Contains(life.Message, "3") {
		t.Fatalf("active limit = %v", err)
	}
	host = &persistStubHost{createErr: errors.New("checkpoint missing"), existing: &model.Task{ID: "task-1"}}
	value, err := PersistAdmitted(host, PersistRequest{Task: &model.Task{ID: "task-1"}})
	if err != nil || value.ID != "task-1" {
		t.Fatalf("admission replay = %+v %v", value, err)
	}
}
