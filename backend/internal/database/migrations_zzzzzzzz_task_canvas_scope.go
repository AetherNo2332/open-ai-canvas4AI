package database

import (
	"fmt"

	"gorm.io/gorm"

	"yingce/backend/internal/model"
)

// CurrentSchemaVersion adds tasks.canvas_id (v117) and backfills it from
// canvas_task_bindings / legacy canvas-as-project rows. project_id remains for
// the dual-read migration window and is not rewritten here.
const CurrentSchemaVersion int64 = 117

const taskCanvasScopeChecksum = "sha256:task-canvas-scope-v117-20261205"

func init() {
	schemaMigrations = append(schemaMigrations, migration{
		version:  CurrentSchemaVersion,
		name:     "task_canvas_scope",
		checksum: taskCanvasScopeChecksum,
		apply:    migrateTaskCanvasScope,
	})
}

func migrateTaskCanvasScope(tx *gorm.DB) error {
	if err := tx.AutoMigrate(&model.Task{}); err != nil {
		return fmt.Errorf("add tasks.canvas_id: %w", err)
	}
	// 1. 优先使用画布任务绑定里的真实 canvas id。
	bindingBackfill := `UPDATE tasks SET canvas_id = (
		SELECT b.canvas_id FROM canvas_task_bindings b WHERE b.task_id = tasks.id
	) WHERE COALESCE(canvas_id, '') = '' AND EXISTS (
		SELECT 1 FROM canvas_task_bindings b WHERE b.task_id = tasks.id AND COALESCE(b.canvas_id, '') <> ''
	)`
	if err := tx.Exec(bindingBackfill).Error; err != nil {
		return fmt.Errorf("backfill tasks.canvas_id from canvas bindings: %w", err)
	}
	// 2. 迁移期旧数据把 canvas id 写在 project_id；只认同一用户名下的画布。
	legacyBackfill := `UPDATE tasks SET canvas_id = project_id
		WHERE COALESCE(canvas_id, '') = '' AND COALESCE(project_id, '') <> '' AND EXISTS (
			SELECT 1 FROM canvas_projects c WHERE c.id = tasks.project_id AND c.user_id = tasks.user_id
		)`
	if err := tx.Exec(legacyBackfill).Error; err != nil {
		return fmt.Errorf("backfill legacy canvas-as-project task scope: %w", err)
	}
	return nil
}
