package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"yingce/backend/internal/assets"
	"yingce/backend/internal/model"
	"yingce/backend/internal/platform"
	"yingce/backend/internal/repository"
)

// MediaAssetHost 是媒体产物登记需要的宿主能力；检查点解密与项目链接留在 app。
type MediaAssetHost interface {
	DecodeCheckpoint(value *model.Task) (*MediaCheckpoint, error)
	ResourcePolicy() (platform.RuntimeResourcePolicy, error)
	LinkAssetToProject(asset *model.Asset, projectID string, now time.Time) error
}

// MediaTaskProject 解析任务产物应归属的项目；已删除画布/项目不得被旧下载任务复活。
func MediaTaskProject(repo *repository.Repository, value *model.Task) (string, error) {
	id := value.ProjectID
	if id == "" {
		return "", nil
	}
	canvas, err := repo.CanvasProjectForUser(value.UserID, id)
	if err == nil {
		id = canvas.ProjectID
		if id == "" {
			return "", nil
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}
	project, err := repo.ProjectForUser(value.UserID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 电商任务的 projectId 是电商项目 ID：作品只进素材库，不挂业务项目素材库。
		if _, ecommerceErr := repo.EcommerceProject(value.UserID, id); ecommerceErr == nil {
			return "", nil
		} else if !errors.Is(ecommerceErr, gorm.ErrRecordNotFound) {
			return "", ecommerceErr
		}
		return "", &LifecycleError{Status: 404, Code: 404, Message: "任务所属画布或项目已不存在"}
	}
	if err != nil {
		return "", err
	}
	if project.Status == model.ProjectStatusArchived {
		return "", lifecycleReject("项目已归档，无法恢复作品")
	}
	return project.ID, nil
}

// AudioOutputDuration 返回首个已保存音频产物的实测时长；缺失时长必须进入费用核对，
// 不能静默按 0 计费。
func AudioOutputDuration(repo *repository.Repository, value model.Task) (int64, error) {
	if CapabilityFromTaskType(value.Type) != "audio" {
		return 0, nil
	}
	resourceID, _ := OutputResource(value.ResultJSON, value.Type)
	if resourceID == "" {
		return 0, errors.New("音频结果缺少已保存的资源")
	}
	resource, err := repo.ResourceForUser(value.UserID, resourceID)
	if err != nil {
		return 0, err
	}
	if resource.DurationMs <= 0 {
		return 0, errors.New("音频结果缺少有效时长")
	}
	return resource.DurationMs, nil
}

// RegisterRecoveredMediaAssets 按检查点把已保存资源登记为素材；确定性 ID 保证重放幂等。
func RegisterRecoveredMediaAssets(repo *repository.Repository, host MediaAssetHost, value model.Task) error {
	if repo == nil || host == nil {
		return errors.New("media asset service unavailable")
	}
	projectID, err := MediaTaskProject(repo, &value)
	if err != nil {
		return err
	}
	checkpoint, err := host.DecodeCheckpoint(&value)
	if err != nil {
		return err
	}
	representations, err := repo.AssetRepresentationsForTask(value.ID)
	if err != nil {
		return err
	}
	policy, err := host.ResourcePolicy()
	if err != nil {
		return err
	}
	for index, item := range checkpoint.Items {
		if err := registerRecoveredMediaItem(repo, host, &value, checkpoint.Mode, item, index, projectID, representations, policy); err != nil {
			return err
		}
	}
	return nil
}

func registerRecoveredMediaItem(repo *repository.Repository, host MediaAssetHost, value *model.Task, mode string, item MediaCheckpointItem, index int, projectID string, representations []model.AssetRepresentation, policy platform.RuntimeResourcePolicy) error {
	registered := false
	for _, representation := range representations {
		if representation.ResourceID == item.ResourceID && representation.AssetVersionID != "" {
			registered = true
			break
		}
	}
	if registered {
		return nil
	}
	resource, err := repo.ResourceForUser(value.UserID, item.ResourceID)
	if err != nil {
		return err
	}
	if resource.Status != model.ResourceStatusReady {
		return errors.New("作品文件尚未保存完成")
	}
	effectKey := fmt.Sprintf("materialize:%s:%d", value.ID, index)
	assetID := GenerationMediaAssetID(value.ID, index)
	// Preserve existing user edits on replay; the deterministic key is unique.
	if _, err := repo.AssetForUser(value.UserID, assetID); err == nil {
		return nil
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	now := time.Now()
	url := assets.FileURL(resource.ID)
	data := map[string]any{"storageKey": "resource:" + resource.ID, "mimeType": resource.MimeType, "bytes": resource.Size, "width": resource.Width, "height": resource.Height, "durationMs": resource.DurationMs}
	if mode == "image" {
		data["dataUrl"] = url
	} else {
		data["url"] = url
	}
	title := map[string]string{"image": "生成图片", "video": "生成视频", "audio": "生成音频"}[mode]
	metadata := map[string]any{"source": "generation-task", "generationEffectKey": effectKey, "taskId": value.ID, "outputIndex": index}
	if projectID != "" {
		metadata["projectIds"] = []string{projectID}
	}
	payload, err := json.Marshal(map[string]any{"id": assetID, "kind": mode, "category": model.AssetCategoryMaterial, "status": model.AssetVersionStatusConfirmed, "source": "生成任务", "title": title, "coverUrl": url, "tags": []string{"生成"}, "createdAt": now.UTC().Format(time.RFC3339Nano), "updatedAt": now.UTC().Format(time.RFC3339Nano), "data": data, "metadata": metadata})
	if err != nil {
		return err
	}
	usage, err := repo.UserStorageUsage(value.UserID)
	if err != nil {
		return err
	}
	if err := ValidateStructuredQuota(usage, "asset", true, int64(len(payload)), policy); err != nil {
		return err
	}
	asset := &model.Asset{ID: assetID, UserID: value.UserID, Kind: mode, Category: model.AssetCategoryMaterial, Status: model.AssetVersionStatusConfirmed, Title: title, PayloadJSON: string(payload), CreatedAt: now, UpdatedAt: now}
	if err := repo.UpsertAsset(asset); err != nil {
		return err
	}
	if projectID != "" {
		return host.LinkAssetToProject(asset, projectID, now)
	}
	return nil
}
