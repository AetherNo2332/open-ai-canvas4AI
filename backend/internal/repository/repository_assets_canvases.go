// 素材与画布项目的基础读写。
//
// 素材的彻底删除（含引用、Outbox）在 resource_reference.go 的 DeleteAssetsAndResources。

package repository

import (
	"errors"
	"fmt"
	"maps"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"yingce/backend/internal/model"
)

func (r *Repository) Assets(userID string) ([]model.Asset, error) {
	var assets []model.Asset
	err := r.db.Order("updated_at desc").Find(&assets, "user_id = ?", userID).Error
	return assets, err
}

func (r *Repository) AssetSummaries(userID string) ([]model.Asset, error) {
	var assets []model.Asset
	err := r.db.Select("id", "folder_id", "kind", "category", "status", "primary_version_id", "title", "created_at", "updated_at").Order("updated_at desc").Find(&assets, "user_id = ?", userID).Error
	return assets, err
}

func (r *Repository) AssetForUser(userID string, id string) (*model.Asset, error) {
	var asset model.Asset
	if err := r.db.First(&asset, "id = ? AND user_id = ?", id, userID).Error; err != nil {
		return nil, err
	}
	return &asset, nil
}

func (r *Repository) AssetsForUserIDs(userID string, ids []string) ([]model.Asset, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var assets []model.Asset
	err := r.db.Find(&assets, "user_id = ? AND id IN ?", userID, ids).Error
	return assets, err
}

func (r *Repository) UpsertAsset(asset *model.Asset) error {
	result := r.db.Model(&model.Asset{}).
		Where("id = ? AND user_id = ?", asset.ID, asset.UserID).
		Updates(map[string]any{"folder_id": asset.FolderID, "kind": asset.Kind, "category": asset.Category, "status": asset.Status, "primary_version_id": asset.PrimaryVersionID, "title": asset.Title, "payload_json": asset.PayloadJSON, "updated_at": asset.UpdatedAt})
	if result.Error != nil || result.RowsAffected > 0 {
		return result.Error
	}
	return r.db.Create(asset).Error
}

func (r *Repository) DeleteAsset(userID string, id string) error {
	return r.DeleteAssetAndResources(userID, id, nil, nil, false)
}

func (r *Repository) FindExpiredArchivedAssets(cutoff time.Time, limit int) ([]model.Asset, error) {
	var assets []model.Asset
	if limit <= 0 {
		limit = 100
	}
	err := r.db.Where("status = ? AND updated_at <= ?", model.AssetVersionStatusArchived, cutoff).
		Order("updated_at asc, id asc").
		Limit(limit).
		Find(&assets).Error
	return assets, err
}

func (r *Repository) ReplaceAssets(userID string, assets []model.Asset) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Delete(&model.Asset{}, "user_id = ?", userID).Error; err != nil {
			return err
		}
		if len(assets) == 0 {
			return nil
		}
		return tx.Create(&assets).Error
	})
}

func (r *Repository) CanvasProjects(userID string) ([]model.CanvasProject, error) {
	var projects []model.CanvasProject
	err := r.db.Order("updated_at desc").Find(&projects, "user_id = ?", userID).Error
	return projects, err
}

func (r *Repository) CanvasProjectSummaries(userID string) ([]model.CanvasProject, error) {
	var projects []model.CanvasProject
	err := r.db.Select("id", "title", "revision", "created_at", "updated_at").Order("updated_at desc").Find(&projects, "user_id = ?", userID).Error
	return projects, err
}

func (r *Repository) CanvasProjectForUser(userID string, id string) (*model.CanvasProject, error) {
	var project model.CanvasProject
	if err := r.db.First(&project, "id = ? AND user_id = ?", id, userID).Error; err != nil {
		return nil, err
	}
	return &project, nil
}

// UpsertCanvasDocument commits a whole-document create/update onto canvas_projects and S1 field rows.
func (r *Repository) UpsertCanvasDocument(project *model.CanvasProject, doc map[string]any) error {
	return r.upsertCanvasDocumentProjected(project, doc, false)
}

func (r *Repository) upsertCanvasDocumentProjected(project *model.CanvasProject, doc map[string]any, reset bool) error {
	if doc == nil {
		doc = map[string]any{"nodes": []any{}, "connections": []any{}}
	}
	return r.Transaction(func(tx *Repository) error {
		var before *model.CanvasProject
		var beforeDoc map[string]any
		if project.Revision > 0 {
			if err := tx.LockCanvasMutation(project.UserID, project.ID); err != nil {
				return err
			}
			current, err := tx.CanvasProjectForUser(project.UserID, project.ID)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrCanvasRevisionConflict
			}
			if err != nil {
				return err
			}
			beforeDoc, _, err = tx.CanvasDocumentForProject(current)
			if err != nil {
				return err
			}
			if err := tx.CheckCanvasEditLeasesDocs(current.UserID, current.ID, beforeDoc, doc, browserLeaseHolder); err != nil {
				return err
			}
			before = current
		}
		if err := tx.upsertCanvasRow(project); err != nil {
			return err
		}
		return tx.syncLegacyCanvasDocWrite(before, beforeDoc, project, doc, reset)
	})
}

func (r *Repository) upsertCanvasRow(project *model.CanvasProject) error {
	expected := project.Revision
	if expected < 0 {
		return ErrCanvasRevisionConflict
	}
	if expected == 0 {
		created := *project
		created.Revision = 1
		result := r.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&created)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrCanvasRevisionConflict
		}
		project.Revision = 1
		r.canvasRevisionChanged(project.UserID, project.ID, project.Revision, CanvasChangeActorBrowser)
		return nil
	}
	// The revision predicate and increment must be in the same SQL statement.
	// A missing row is a conflict, never an invitation to recreate a deleted canvas.
	result := r.db.Model(&model.CanvasProject{}).
		Where("id = ? AND user_id = ? AND revision = ?", project.ID, project.UserID, expected).
		Updates(map[string]any{"project_id": project.ProjectID, "title": project.Title, "updated_at": project.UpdatedAt, "revision": expected + 1})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrCanvasRevisionConflict
	}
	project.Revision = expected + 1
	r.canvasRevisionChanged(project.UserID, project.ID, project.Revision, CanvasChangeActorBrowser)
	return nil
}

func (r *Repository) DeleteCanvasProject(userID string, id string) error {
	return r.Transaction(func(repo *Repository) error {
		tx := repo.db
		// Serialize deletion with saves before reading the history IDs to remove.
		if err := tx.Model(&model.CanvasProject{}).Where("user_id = ? AND id = ?", userID, id).UpdateColumn("revision", gorm.Expr("revision")).Error; err != nil {
			return err
		}
		var snapshotIDs []string
		before, err := New(tx).CanvasProjectForUser(userID, id)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		document, _, docErr := repo.CanvasDocumentForProject(before)
		if docErr != nil {
			return docErr
		}
		if err := repo.CheckCanvasEditLeasesDocs(before.UserID, before.ID, document, nil, browserLeaseHolder); err != nil {
			return err
		}
		// 删除也投影为 Agent 命令流里的墓碑事件与实体版本，让在途命令看到画布已删除。
		deletedDoc := maps.Clone(document)
		deletedDoc["_deleted"] = true
		tombstone := *before
		tombstone.Revision++
		if err := repo.syncLegacyCanvasDocWrite(before, document, &tombstone, deletedDoc, false); err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND canvas_id = ?", userID, id).Delete(&model.CanvasEditLease{}).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.CanvasSnapshot{}).Where("user_id = ? AND canvas_id = ?", userID, id).Pluck("id", &snapshotIDs).Error; err != nil {
			return err
		}
		if err := deleteCanvasSnapshots(tx, snapshotIDs); err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND project_id = ?", userID, id).Delete(&model.CanvasShare{}).Error; err != nil {
			return err
		}
		if err := tx.Where("canvas_id = ?", id).Delete(&model.CanvasUnitLink{}).Error; err != nil {
			return err
		}
		// 任务和会话是审计记录，不随独立画布实体保留归属 ID，避免删除后继续挂住画布上下文。
		// 旧任务把画布 ID 写在 project_id；新任务同时写 project_id（迁移期兼容）和 canvas_id。
		if err := tx.Model(&model.Task{}).Where("user_id = ? AND project_id = ?", userID, id).Update("project_id", "").Error; err != nil {
			return err
		}
		if err := tx.Model(&model.Task{}).Where("user_id = ? AND canvas_id = ?", userID, id).Update("canvas_id", "").Error; err != nil {
			return err
		}
		if err := tx.Delete(&model.CanvasProject{}, "id = ? AND user_id = ?", id, userID).Error; err != nil {
			return err
		}
		repo.canvasChanged(userID, id)
		return nil
	})
}

func (r *Repository) AssignCanvasToProject(userID string, canvasID string, projectID string) error {
	return r.Transaction(func(tx *Repository) error {
		if err := tx.LockCanvasMutation(userID, canvasID); err != nil {
			return err
		}
		before, err := tx.CanvasProjectForUser(userID, canvasID)
		if err != nil {
			return err
		}
		payload, _, err := tx.CanvasDocumentForProject(before)
		if err != nil {
			return err
		}
		if payload == nil {
			return fmt.Errorf("canvas document is null")
		}
		// 关系列与同步快照里的 projectId 必须一致，否则浏览器下次整份保存会把旧归属写回。
		now := time.Now()
		next := maps.Clone(payload)
		next["projectId"] = projectID
		next["updatedAt"] = now.Format(time.RFC3339Nano)
		after := *before
		after.ProjectID = projectID
		after.Revision = before.Revision
		after.UpdatedAt = now
		return tx.writeCanvasProjectAssociation(before.ProjectID, &after, payload, next)
	})
}

func (r *Repository) UnassignCanvasFromProject(userID string, projectID string, canvasID string, updatedAt time.Time, revision int64) error {
	return r.Transaction(func(tx *Repository) error {
		if err := tx.db.Where("project_id = ? AND canvas_id = ?", projectID, canvasID).Delete(&model.CanvasUnitLink{}).Error; err != nil {
			return err
		}
		after := model.CanvasProject{ID: canvasID, UserID: userID, Revision: revision, UpdatedAt: updatedAt}
		if err := tx.writeCanvasProjectAssociation(projectID, &after, nil, nil); err != nil {
			return err
		}
		return tx.db.Model(&model.Project{}).Where("id = ?", projectID).Updates(map[string]any{"revision": gorm.Expr("revision + 1"), "updated_at": updatedAt}).Error
	})
}

// writeCanvasProjectAssociation 必须在事务内调用：锁画布、按期望项目与 revision 做 CAS，
// 再把归属变化投影为 Agent 命令事件与实体版本。after.Revision 为调用方读到的 revision，
// 成功后更新为新 revision。
func (r *Repository) writeCanvasProjectAssociation(expectedProjectID string, after *model.CanvasProject, oldDoc, nextDoc map[string]any) error {
	if err := r.LockCanvasMutation(after.UserID, after.ID); err != nil {
		return err
	}
	before, err := r.CanvasProjectForUser(after.UserID, after.ID)
	if err != nil {
		return err
	}
	expected := after.Revision
	if before.ProjectID != expectedProjectID || before.Revision != expected {
		return gorm.ErrRecordNotFound
	}
	oldDoc, nextDoc, err = r.prepareAssociationDocs(before, after, oldDoc, nextDoc)
	if err != nil {
		return err
	}
	if err := r.CheckCanvasEditLeasesDocs(before.UserID, before.ID, oldDoc, nextDoc, browserLeaseHolder); err != nil {
		return err
	}
	result := r.db.Model(&model.CanvasProject{}).
		Where("id = ? AND user_id = ? AND project_id = ? AND revision = ?", after.ID, after.UserID, expectedProjectID, expected).
		Updates(map[string]any{"project_id": after.ProjectID, "updated_at": after.UpdatedAt, "revision": expected + 1})
	if result.Error != nil || result.RowsAffected != 1 {
		if result.Error != nil {
			return result.Error
		}
		return gorm.ErrRecordNotFound
	}
	after.Title, after.Revision = before.Title, expected+1
	r.canvasRevisionChanged(after.UserID, after.ID, after.Revision, CanvasChangeActorBrowser)
	return r.syncLegacyCanvasDocWrite(before, oldDoc, after, nextDoc, false)
}

func (r *Repository) prepareAssociationDocs(before, after *model.CanvasProject, oldDoc, nextDoc map[string]any) (map[string]any, map[string]any, error) {
	var err error
	if oldDoc == nil {
		if oldDoc, _, err = r.CanvasDocumentForProject(before); err != nil {
			return nil, nil, err
		}
	}
	if nextDoc == nil {
		nextDoc = maps.Clone(oldDoc)
		if after.ProjectID == "" {
			delete(nextDoc, "projectId")
		} else {
			nextDoc["projectId"] = after.ProjectID
		}
		nextDoc["updatedAt"] = after.UpdatedAt.Format(time.RFC3339Nano)
	}
	return oldDoc, nextDoc, nil
}
