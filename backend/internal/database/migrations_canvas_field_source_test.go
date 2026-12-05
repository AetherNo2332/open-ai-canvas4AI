package database

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"gorm.io/gorm"
	"yingce/backend/internal/canvas/fieldsource"
	"yingce/backend/internal/model"
)

func TestMigrationV115BackfillsStructuredCanvasFieldSource(t *testing.T) {
	db, err := Open(Config{Driver: "sqlite", DSN: "file:migration-canvas-field-source-v115?mode=memory&cache=shared"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	testCanvasFieldSourceUpgrade(t, db)
}

func TestPostgresMigrationV115BackfillsStructuredCanvasFieldSource(t *testing.T) {
	dsn := os.Getenv("CANVAS_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("CANVAS_TEST_POSTGRES_DSN is not configured")
	}
	base, err := Open(Config{Driver: "postgres", DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	baseSQL, _ := base.DB()
	t.Cleanup(func() { _ = baseSQL.Close() })
	schema := fmt.Sprintf("canvas_fields_v115_%d", time.Now().UnixNano())
	if err := base.Exec(`CREATE SCHEMA "` + schema + `"`).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := base.Exec(`DROP SCHEMA "` + schema + `" CASCADE`).Error; err != nil {
			t.Error(err)
		}
	})
	scoped, err := postgresDSNWithSearchPath(dsn, schema)
	if err != nil {
		t.Fatal(err)
	}
	db, err := Open(Config{Driver: "postgres", DSN: scoped})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	testCanvasFieldSourceUpgrade(t, db)
}

func testCanvasFieldSourceUpgrade(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []any{&model.CanvasField{}, &model.CanvasEntity{}} {
		if err := db.Migrator().DropTable(table); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("version >= ?", 115).Delete(&schemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&model.CanvasProject{}, "payload_json") {
		if err := db.Exec(`ALTER TABLE canvas_projects ADD COLUMN payload_json TEXT NOT NULL DEFAULT ''`).Error; err != nil {
			t.Fatal(err)
		}
	}

	now := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	withEpochPayload := `{"id":"canvas-with-epoch","title":"已有纪元","nodes":[{"id":"n1","type":"text","metadata":{"content":"你好"}},{"id":"n2","type":"image","metadata":{"model":"seedream"}}],"connections":[{"id":"c1","fromNodeId":"n1","toNodeId":"n2"}]}`
	legacyPayload := `{"id":"canvas-legacy","title":"纯旧浏览器画布","viewport":{"x":10,"y":20,"zoom":1},"nodes":[{"id":"n3","type":"text","metadata":{"content":"旧节点"}}],"connections":[]}`

	if err := db.Exec(`INSERT INTO canvas_projects (id, user_id, title, payload_json, revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, "canvas-with-epoch", "owner-1", "已有纪元", withEpochPayload, 7, now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(`INSERT INTO canvas_projects (id, user_id, title, payload_json, revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, "canvas-legacy", "owner-1", "纯旧浏览器画布", legacyPayload, 3, now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.CanvasDocumentEpoch{CanvasID: "canvas-with-epoch", OwnerID: "owner-1", Epoch: "epoch-existing", EventSeq: 9, Deleted: false, UpdatedAt: now}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create([]model.CanvasEntityVersion{
		{CanvasID: "canvas-with-epoch", Epoch: "epoch-existing", EntityKey: "node:n1", Version: 6, Generation: 4, Deleted: false},
		{CanvasID: "canvas-with-epoch", Epoch: "epoch-existing", EntityKey: "node:deleted-legacy", Version: 5, Generation: 2, Deleted: true},
	}).Error; err != nil {
		t.Fatal(err)
	}

	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	status, err := ReadSchemaStatus(db)
	if err != nil {
		t.Fatal(err)
	}
	if !status.Ready || status.Current != CurrentSchemaVersion {
		t.Fatalf("unexpected schema status after v115: %+v", status)
	}

	// Verify canvas with pre-existing epoch preserved its epoch and entity generation/tombstone.
	var n1Entity model.CanvasEntity
	if err := db.Where("canvas_id = ? AND epoch = ? AND entity_key = ?", "canvas-with-epoch", "epoch-existing", "node:n1").First(&n1Entity).Error; err != nil {
		t.Fatal(err)
	}
	if n1Entity.Generation != 4 || n1Entity.Version != 7 || n1Entity.CommitRevision != 7 {
		t.Fatalf("expected node:n1 generation=4 version=7 commit_revision=7, got %+v", n1Entity)
	}
	var deletedEntity model.CanvasEntity
	if err := db.Where("canvas_id = ? AND epoch = ? AND entity_key = ?", "canvas-with-epoch", "epoch-existing", "node:deleted-legacy").First(&deletedEntity).Error; err != nil {
		t.Fatal(err)
	}
	if !deletedEntity.Deleted || deletedEntity.Generation != 2 {
		t.Fatalf("expected deleted entity tombstone preserved with generation=2, got %+v", deletedEntity)
	}

	// Verify legacy canvas got a generated epoch and lossless field assemble.
	var legacyEpoch model.CanvasDocumentEpoch
	if err := db.Where("owner_id = ? AND canvas_id = ?", "owner-1", "canvas-legacy").First(&legacyEpoch).Error; err != nil || legacyEpoch.Epoch == "" {
		t.Fatalf("expected v115 to seed epoch for legacy canvas: %+v err=%v", legacyEpoch, err)
	}
	for _, tc := range []struct {
		canvasID string
		epoch    string
		rawJSON  string
	}{
		{canvasID: "canvas-with-epoch", epoch: "epoch-existing", rawJSON: withEpochPayload},
		{canvasID: "canvas-legacy", epoch: legacyEpoch.Epoch, rawJSON: legacyPayload},
	} {
		var entities []model.CanvasEntity
		if err := db.Where("canvas_id = ? AND epoch = ?", tc.canvasID, tc.epoch).Find(&entities).Error; err != nil {
			t.Fatal(err)
		}
		var fields []model.CanvasField
		if err := db.Where("canvas_id = ? AND epoch = ? AND deleted = ?", tc.canvasID, tc.epoch, false).Find(&fields).Error; err != nil {
			t.Fatal(err)
		}
		assembled, err := fieldsource.AssembleDocument(entities, fields)
		if err != nil {
			t.Fatal(err)
		}
		var want map[string]any
		if err := json.Unmarshal([]byte(tc.rawJSON), &want); err != nil {
			t.Fatal(err)
		}
		equal, err := fieldsource.JSONEqualDocuments(want, assembled)
		if err != nil || !equal {
			t.Fatalf("canvas %s assembled mismatch: equal=%v err=%v", tc.canvasID, equal, err)
		}
	}
	if db.Migrator().HasColumn(&model.CanvasProject{}, "payload_json") {
		t.Fatal("expected v116 migration to physically drop canvas_projects.payload_json column")
	}
}

func TestMigrationV115FailsClosedOnCorruptPayload(t *testing.T) {
	db, err := Open(Config{Driver: "sqlite", DSN: "file:migration-v115-failclosed?mode=memory&cache=shared"})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	t.Cleanup(func() { _ = sqlDB.Close() })
	if err := MigrateSchema(db); err != nil {
		t.Fatal(err)
	}
	for _, table := range []any{&model.CanvasField{}, &model.CanvasEntity{}} {
		if err := db.Migrator().DropTable(table); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.Where("version >= ?", 115).Delete(&schemaMigration{}).Error; err != nil {
		t.Fatal(err)
	}
	if !db.Migrator().HasColumn(&model.CanvasProject{}, "payload_json") {
		if err := db.Exec(`ALTER TABLE canvas_projects ADD COLUMN payload_json TEXT NOT NULL DEFAULT ''`).Error; err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	if err := db.Exec(`INSERT INTO canvas_projects (id, user_id, title, payload_json, revision, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`, "broken-canvas", "u1", "bad", "{not-json", 1, now, now).Error; err != nil {
		t.Fatal(err)
	}
	if err := MigrateSchema(db); err == nil {
		t.Fatal("expected v115 migration to fail closed on corrupt payload_json")
	}
	status, err := ReadSchemaStatus(db)
	if err != nil {
		t.Fatal(err)
	}
	if status.Current != 114 || status.Ready {
		t.Fatalf("expected rolled back status at 114 after failed v115, got %+v", status)
	}
}
