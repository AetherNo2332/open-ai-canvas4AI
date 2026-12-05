package task

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

func taskTestRepo(t *testing.T) (*repository.Repository, *gorm.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "task.db") + "?_busy_timeout=5000&_journal_mode=WAL"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Task{}, &model.BillingOrder{}, &model.ApiCallLog{}, &model.Project{}, &model.CanvasProject{}, &model.EcommerceProject{}, &model.Resource{}); err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	return repository.New(db), db
}

func taskRow(id, userID string) *model.Task {
	now := time.Now().UTC()
	return &model.Task{
		ID: id, UserID: userID, Type: "text", Status: model.TaskStatusSucceeded,
		Prompt: "p", CreatedAt: now, UpdatedAt: now,
	}
}

func TestQueryScopesToOwner(t *testing.T) {
	repo, db := taskTestRepo(t)
	if err := db.Create(taskRow("task-1", "user-1")).Error; err != nil {
		t.Fatal(err)
	}
	value, err := New(repo).Query(context.Background(), "user-1", "task-1")
	if err != nil || value.ID != "task-1" {
		t.Fatalf("owner read failed: %+v %v", value, err)
	}
	if _, err := New(repo).Query(context.Background(), "user-2", "task-1"); err == nil {
		t.Fatal("cross-user task read must fail")
	}
}

func TestQueryHydratesProviderRequestIDFromOrder(t *testing.T) {
	repo, db := taskTestRepo(t)
	value := taskRow("task-1", "user-1")
	value.BillingOrderID = "order-1"
	if err := db.Create(value).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.BillingOrder{ID: "order-1", UserID: "user-1", TaskID: "task-1", ProviderRequestID: "req-order", Status: model.BillingStatusReserved}).Error; err != nil {
		t.Fatal(err)
	}
	got, err := New(repo).Query(context.Background(), "user-1", "task-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.ProviderRequestID != "req-order" {
		t.Fatalf("provider request id not hydrated: %+v", got)
	}
}

func TestListFiltersOwnerProjectAndActive(t *testing.T) {
	repo, db := taskTestRepo(t)
	now := time.Now().UTC()
	running := taskRow("task-a", "user-1")
	running.ProjectID = "p1"
	running.Status = model.TaskStatusRunning
	running.BillingOrderID = "order-a"
	running.CreatedAt = now
	done := taskRow("task-b", "user-1")
	done.ProjectID = "p2"
	done.Status = model.TaskStatusSucceeded
	done.CreatedAt = now.Add(-time.Hour)
	other := taskRow("task-c", "user-2")
	other.ProjectID = "p1"
	other.Status = model.TaskStatusRunning
	other.CreatedAt = now
	for _, value := range []*model.Task{running, done, other} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.BillingOrder{ID: "order-a", UserID: "user-1", TaskID: "task-a", ProviderRequestID: "req-list", Status: model.BillingStatusReserved}).Error; err != nil {
		t.Fatal(err)
	}
	page, err := New(repo).List(context.Background(), "user-1", ListFilter{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Tasks) != 2 || page.Tasks[0].ID != "task-a" || page.Tasks[1].ID != "task-b" {
		t.Fatalf("owner/project list wrong: %+v", page.Tasks)
	}
	if page.Tasks[0].ProviderRequestID != "req-list" {
		t.Fatalf("list must hydrate provider request id: %+v", page.Tasks[0])
	}
	active, err := New(repo).List(context.Background(), "user-1", ListFilter{Limit: 10, ActiveOnly: true})
	if err != nil || len(active.Tasks) != 1 || active.Tasks[0].ID != "task-a" {
		t.Fatalf("active filter wrong: %+v %v", active.Tasks, err)
	}
	project, err := New(repo).List(context.Background(), "user-1", ListFilter{Limit: 10, ProjectID: "p2"})
	if err != nil || len(project.Tasks) != 1 || project.Tasks[0].ID != "task-b" {
		t.Fatalf("project filter wrong: %+v %v", project.Tasks, err)
	}
}

func TestQueryRequiresRepository(t *testing.T) {
	if _, err := New(nil).Query(context.Background(), "user-1", "task-1"); err == nil {
		t.Fatal("missing repository must fail closed")
	}
}
