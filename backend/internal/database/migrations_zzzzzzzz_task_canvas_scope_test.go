package database

import (
	"path/filepath"
	"testing"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"yingce/backend/internal/model"
)

func TestTaskCanvasScopeBackfillsBindingsAndLegacyProject(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "task-scope.db") + "?_busy_timeout=5000"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&model.Task{}, &model.CanvasTaskBinding{}, &model.CanvasProject{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.CanvasProject{ID: "canvas-1", UserID: "u"}).Error; err != nil {
		t.Fatal(err)
	}
	legacy := &model.Task{ID: "legacy", UserID: "u", Type: "canvas_text", Status: model.TaskStatusSucceeded, ProjectID: "canvas-1"}
	bound := &model.Task{ID: "bound", UserID: "u", Type: "canvas_text", Status: model.TaskStatusQueued, ProjectID: "project-2"}
	for _, value := range []*model.Task{legacy, bound} {
		if err := db.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Create(&model.CanvasTaskBinding{TaskID: "bound", OwnerID: "u", CanvasID: "canvas-2", Epoch: "e", ActorID: "u", ClientID: "c", OperationID: "o"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateTaskCanvasScope(db); err != nil {
		t.Fatal(err)
	}
	var values []model.Task
	if err := db.Order("id ASC").Find(&values).Error; err != nil {
		t.Fatal(err)
	}
	if values[0].CanvasID != "canvas-2" || values[0].ProjectID != "project-2" {
		t.Fatalf("binding backfill = %+v", values[0])
	}
	if values[1].CanvasID != "canvas-1" || values[1].ProjectID != "canvas-1" {
		t.Fatalf("legacy backfill = %+v", values[1])
	}
	if err := migrateTaskCanvasScope(db); err != nil {
		t.Fatalf("repeat migration must be idempotent: %v", err)
	}
	if CurrentSchemaVersion != 117 {
		t.Fatalf("schema version = %d", CurrentSchemaVersion)
	}
}
