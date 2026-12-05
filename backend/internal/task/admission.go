package task

import (
	"errors"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/platform"
)

// AdmissionHost 提供任务准入需要的外部判定：电商项目归属与功能开关。
type AdmissionHost interface {
	EcommerceProjectOwned(userID, projectID, ecommerceID string) (bool, error)
	RequireFeature(name string) error
}

// IsVideoTaskType 统一视频任务前缀判定。
func IsVideoTaskType(taskType string) bool {
	return strings.HasPrefix(taskType, "canvas_video") || strings.HasPrefix(taskType, "video_")
}

// RequireGenerationFeatures 使用服务端工作台身份与已归属的电商项目做准入；
// 客户端 metadata 只能把门槛调得更严，不能授予豁免。
func RequireGenerationFeatures(host AdmissionHost, userID, projectID, taskType, operation, workbenchKind string, input map[string]any) error {
	if host == nil {
		return errors.New("task admission host unavailable")
	}
	metadata, _ := input["metadata"].(map[string]any)
	ecommerce, err := host.EcommerceProjectOwned(userID, projectID, strings.TrimSpace(stringValue(metadata["ecommerceProjectId"])))
	if err != nil {
		return err
	}
	if stringValue(metadata["source"]) == "ecommerce-agent" && !ecommerce {
		return lifecycleReject("电商任务必须关联当前用户的电商项目")
	}
	if ecommerce {
		if err := host.RequireFeature(platform.FeatureEcommerce); err != nil {
			return err
		}
	}
	if workbenchKind == "" {
		workbenchKind = WorkbenchKind(input, taskType)
	}
	if !ecommerce && workbenchKind == "" {
		return nil
	}
	// provider 按 mode 分派；type 与持久化 kind 是额外证据，防止错配请求削弱媒体准入。
	if IsVideoTaskType(taskType) || stringValue(input["mode"]) == "video" || workbenchKind == model.WorkbenchKindVideo {
		if ecommerce {
			if err := host.RequireFeature(platform.FeatureEcommerceVideo); err != nil {
				return err
			}
		}
		return host.RequireFeature(platform.FeatureVideoWorkbench)
	}
	if taskType == "canvas_image" || stringValue(input["mode"]) == "image" || workbenchKind == model.WorkbenchKindImage {
		return host.RequireFeature(platform.FeatureImageWorkbench)
	}
	return nil
}
