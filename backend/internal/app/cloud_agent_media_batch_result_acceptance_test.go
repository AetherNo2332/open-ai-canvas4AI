package app

import (
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// canvasVideoTaskCounts 只统计画布媒体任务及其计费单，避免把 Agent 模型步的订单算进批次额度。
func canvasVideoTaskCounts(t *testing.T, db *gorm.DB) (int64, int64) {
	t.Helper()
	var tasks, orders int64
	if err := db.Model(&model.Task{}).Where("type = ?", "canvas_video").Count(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).
		Where("task_id IN (?)", db.Model(&model.Task{}).Select("id").Where("type = ?", "canvas_video")).
		Count(&orders).Error; err != nil {
		t.Fatal(err)
	}
	return tasks, orders
}

func TestCloudAgentAdmissionMediaQuoteOverBudgetCreatesNoTaskOrCharge(t *testing.T) {
	s, db, args := agentMediaFixture(t)
	run, state := agentMediaPiRun(t, s, db, args, "auto")
	orders, err := s.repo.BillingOrdersByTaskIDs("user", state.TaskIDs)
	if err != nil {
		t.Fatal(err)
	}
	var spent int64
	for _, order := range orders {
		spent += order.AmountMicrocredits
	}
	state.Request.Budget.MaxCredits = float64(spent+1) / float64(CreditScale)
	if err := s.repo.MutateCloudAgent("user", run.ID, run.Revision, func(current *model.CloudAgentExecution, _ *repository.Repository) error {
		return cloudAgentSave(current, &state)
	}); err != nil {
		t.Fatal(err)
	}

	var beforeOrders int64
	if err := db.Model(&model.BillingOrder{}).Count(&beforeOrders).Error; err != nil {
		t.Fatal(err)
	}
	if err := agentPiExecuteCallForTest(t, s, run.ID, "media-call"); err != nil {
		t.Fatal(err)
	}
	latest, after := agentInterjectionState(t, s, run.ID)
	if latest.Status == "failed" {
		t.Fatalf("correctable over-budget admission should not fail the run: %s", latest.FailureMessage)
	}
	if after.MediaTaskID != "" || len(after.PendingGenerations) != 0 {
		t.Fatalf("rejected media call registered work: task=%q pending=%d", after.MediaTaskID, len(after.PendingGenerations))
	}
	message := cloudAgentToolMessageForTest(t, after, "media-call")
	if !strings.Contains(message, "积分上限") && !strings.Contains(message, "积分预算") {
		t.Fatalf("over-budget receipt missing actionable reason: %s", message)
	}
	if tasks, _ := canvasVideoTaskCounts(t, db); tasks != 0 {
		t.Fatalf("over-budget media created %d tasks", tasks)
	}
	var afterOrders int64
	if err := db.Model(&model.BillingOrder{}).Count(&afterOrders).Error; err != nil {
		t.Fatal(err)
	}
	if afterOrders != beforeOrders {
		t.Fatalf("over-budget media changed billing orders: %d -> %d", beforeOrders, afterOrders)
	}
}
