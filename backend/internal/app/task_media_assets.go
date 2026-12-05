package app

import (
	"time"

	"yingce/backend/internal/model"
	taskmod "yingce/backend/internal/task"
)

func generationMediaAssetID(taskID string, index int) string {
	return taskmod.GenerationMediaAssetID(taskID, index)
}

func (s *Service) mediaTaskProject(task *model.Task) (string, error) {
	value, err := taskmod.MediaTaskProject(s.repo, task)
	return value, taskRuleError(err)
}

func (s *Service) AudioOutputDurationMs(task model.Task) (int64, error) {
	return taskmod.AudioOutputDuration(s.repo, task)
}

func (s *Service) registerRecoveredMediaAssets(task model.Task) error {
	return taskRuleError(taskmod.RegisterRecoveredMediaAssets(s.repo, mediaAssetHost{service: s}, task))
}

// mediaAssetHost 把检查点解密、资源策略与项目链接接到 task 的媒体素材端口。
type mediaAssetHost struct{ service *Service }

func (h mediaAssetHost) DecodeCheckpoint(value *model.Task) (*taskmod.MediaCheckpoint, error) {
	return h.service.decodeMediaCheckpoint(value)
}

func (h mediaAssetHost) ResourcePolicy() (RuntimeResourcePolicy, error) {
	policy, err := h.service.RuntimePolicy()
	return policy.Resource, err
}

func (h mediaAssetHost) LinkAssetToProject(asset *model.Asset, projectID string, now time.Time) error {
	return h.service.linkAssetToProject(asset, projectID, now)
}

func (s *Service) linkAssetToProject(asset *model.Asset, projectID string, now time.Time) error {
	position, err := s.repo.NextProjectAssetPosition(projectID, "")
	if err != nil {
		return err
	}
	_, err = s.repo.LinkProjectAsset(asset, nil, &model.ProjectAssetLink{ID: newID(), ProjectID: projectID, AssetID: asset.ID, Position: position, CreatedAt: now})
	return err
}
