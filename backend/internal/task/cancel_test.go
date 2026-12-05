package task

import (
	"context"
	"errors"
	"testing"
	"time"

	"yingce/backend/internal/model"
)

type cancelStubHost struct {
	refunds   []string
	uncertain []string
	cancelled []string
}

func (h *cancelStubHost) CancelActiveTask(taskID string)                    { h.cancelled = append(h.cancelled, taskID) }
func (h *cancelStubHost) FinalizeTextReplay(string, model.TaskStatus) error { return nil }
func (h *cancelStubHost) Log(string, string, string, string, string) error  { return nil }
func (h *cancelStubHost) RunWorkerTask(func()) bool                         { return true }
func (h *cancelStubHost) RequestProviderCancellation(ctx context.Context, value *model.Task) error {
	return nil
}
func (h *cancelStubHost) RefundBilling(orderID, reason string) error {
	h.refunds = append(h.refunds, orderID)
	return nil
}
func (h *cancelStubHost) MarkBillingUncertain(orderID, reason string) error {
	h.uncertain = append(h.uncertain, orderID)
	return nil
}

func TestCancelRejectsInvalidSourceAndUpstreamSubmitted(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-cancel", "user-1")
	value.Status = model.TaskStatusQueued
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	canceller := NewCanceller(repo, &cancelStubHost{})
	var life *LifecycleError
	if _, err := canceller.Cancel(t.Context(), "user-1", value.ID, model.TaskCancellationIntent{Source: "unknown"}); !errors.As(err, &life) {
		t.Fatalf("invalid source = %v", err)
	}
	value.ProviderRequestID = "req-1"
	if err := db.Save(value).Error; err != nil {
		t.Fatal(err)
	}
	if _, err := canceller.Cancel(t.Context(), "user-1", value.ID, model.TaskCancellationIntent{Source: model.TaskCancellationUserRequest, ActorID: "user-1"}); !errors.As(err, &life) || life.Status != 400 {
		t.Fatalf("upstream submitted cancel = %v", err)
	}
}

func TestCancelQueuedTaskRefundsAndPersistsTerminalState(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-cancel", "user-1")
	value.Status = model.TaskStatusQueued
	value.BillingOrderID = "order-1"
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	host := &cancelStubHost{}
	cancelled, err := NewCanceller(repo, host).Cancel(t.Context(), "user-1", value.ID, model.TaskCancellationIntent{Source: model.TaskCancellationUserRequest, ActorID: "user-1", RequestedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if cancelled.Status != model.TaskStatusCancelled || cancelled.CompletedAt == nil || cancelled.Diagnostic == nil {
		t.Fatalf("cancel terminal state wrong: %+v", cancelled)
	}
	if len(host.refunds) != 1 || host.refunds[0] != "order-1" || len(host.cancelled) != 1 {
		t.Fatalf("host side effects wrong: %+v", host)
	}
	again, err := NewCanceller(repo, host).Cancel(t.Context(), "user-1", value.ID, model.TaskCancellationIntent{Source: model.TaskCancellationUserRequest})
	if err != nil || again.Status != model.TaskStatusCancelled {
		t.Fatalf("cancelled task must be idempotent: %+v %v", again, err)
	}
}
