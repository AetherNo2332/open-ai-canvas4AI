package database

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"yingce/backend/internal/model"
)

// TestTaskCanvasScopePostgresBackfill 在真实 Postgres 上验证 v117 回填 SQL；
// 没有配置测试库时跳过，不把 SQLite 结果当作 Postgres 证明。
func TestTaskCanvasScopePostgresBackfill(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_AGENT_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("TEST_AGENT_POSTGRES_DSN is not set")
	}
	db, err := Open(Config{Driver: "postgres", DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer func() { _ = tx.Rollback().Error }()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	legacyCanvas := "canvas-legacy-" + suffix
	boundCanvas := "canvas-bound-" + suffix
	if err := tx.AutoMigrate(&model.Task{}, &model.CanvasTaskBinding{}, &model.CanvasProject{}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Create(&model.CanvasProject{ID: legacyCanvas, UserID: "u-" + suffix}).Error; err != nil {
		t.Fatal(err)
	}
	legacy := &model.Task{ID: "legacy-" + suffix, UserID: "u-" + suffix, Type: "canvas_text", Status: model.TaskStatusSucceeded, ProjectID: legacyCanvas}
	bound := &model.Task{ID: "bound-" + suffix, UserID: "u-" + suffix, Type: "canvas_text", Status: model.TaskStatusQueued, ProjectID: "project-" + suffix}
	for _, value := range []*model.Task{legacy, bound} {
		if err := tx.Create(value).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Create(&model.CanvasTaskBinding{TaskID: bound.ID, OwnerID: bound.UserID, CanvasID: boundCanvas, Epoch: "e", ActorID: bound.UserID, ClientID: "c", OperationID: "o"}).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateTaskCanvasScope(tx); err != nil {
		t.Fatal(err)
	}
	var storedLegacy, storedBound model.Task
	if err := tx.First(&storedLegacy, "id = ?", legacy.ID).Error; err != nil {
		t.Fatal(err)
	}
	if err := tx.First(&storedBound, "id = ?", bound.ID).Error; err != nil {
		t.Fatal(err)
	}
	if storedLegacy.CanvasID != legacyCanvas {
		t.Fatalf("legacy canvas_id = %q", storedLegacy.CanvasID)
	}
	if storedBound.CanvasID != boundCanvas {
		t.Fatalf("bound canvas_id = %q", storedBound.CanvasID)
	}
}
