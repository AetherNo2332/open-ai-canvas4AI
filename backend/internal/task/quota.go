package task

import (
	"fmt"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/platform"
	"yingce/backend/internal/repository"
)

// StructuredBytes 是画布与素材的合计占用。
func StructuredBytes(usage repository.UserStorageUsage) int64 {
	return usage.AssetBytes + usage.CanvasBytes
}

// ValidateStructuredQuota 校验画布/素材总量与数量上限。
func ValidateStructuredQuota(usage repository.UserStorageUsage, kind string, creating bool, deltaBytes int64, policy platform.RuntimeResourcePolicy) error {
	if StructuredBytes(usage)+deltaBytes > kernel.Megabytes(policy.StructuredDataMB) {
		return kernel.QuotaExceeded(fmt.Sprintf("账号画布和素材数据已达到 %dMB 上限，请先删除不需要的内容", policy.StructuredDataMB))
	}
	if !creating {
		return nil
	}
	switch kind {
	case "asset":
		if usage.AssetCount >= policy.AssetCount {
			return kernel.QuotaExceeded(fmt.Sprintf("账号素材数量已达到 %d 个上限", policy.AssetCount))
		}
	case "canvas":
		if usage.CanvasCount >= policy.CanvasCount {
			return kernel.QuotaExceeded(fmt.Sprintf("账号画布数量已达到 %d 个上限", policy.CanvasCount))
		}
	}
	return nil
}

// ValidateTaskQuota 校验任务条数上限与任务历史数据增长。
func ValidateTaskQuota(usage repository.UserStorageUsage, incomingBytes int64, policy platform.RuntimeResourcePolicy) error {
	if usage.TaskCount >= policy.TaskCount {
		return kernel.QuotaExceeded(fmt.Sprintf("账号任务历史已达到 %d 条上限，请联系管理员归档", policy.TaskCount))
	}
	return ValidateTaskDataGrowthQuota(usage, incomingBytes, policy)
}

// ValidateTaskDataGrowthQuota 只校验任务历史数据增长。
func ValidateTaskDataGrowthQuota(usage repository.UserStorageUsage, incomingBytes int64, policy platform.RuntimeResourcePolicy) error {
	if usage.TaskBytes+incomingBytes > kernel.Gigabytes(policy.TaskDataGB) {
		return kernel.QuotaExceeded(fmt.Sprintf("账号任务历史数据已达到 %dGB 上限，请联系管理员归档", policy.TaskDataGB))
	}
	return nil
}

// ValidateAPICallLogQuota 校验上游请求日志条数与数据增长。
func ValidateAPICallLogQuota(usage repository.UserStorageUsage, incomingBytes int64, policy platform.RuntimeResourcePolicy) error {
	if usage.APICallCount >= policy.APICallLogCount {
		return kernel.QuotaExceeded(fmt.Sprintf("账号上游请求日志已达到 %d 条上限，请联系管理员归档", policy.APICallLogCount))
	}
	return ValidateTaskDataGrowthQuota(usage, incomingBytes, policy)
}

// ValidateStructuredReplacementQuota 在覆盖写时按新的总量校验。
func ValidateStructuredReplacementQuota(usage repository.UserStorageUsage, kind string, count int, bytes int64, policy platform.RuntimeResourcePolicy) error {
	deltaBytes := bytes
	switch kind {
	case "asset":
		if int64(count) > policy.AssetCount {
			return kernel.QuotaExceeded(fmt.Sprintf("账号素材数量不能超过 %d 个", policy.AssetCount))
		}
		deltaBytes -= usage.AssetBytes
	case "canvas":
		if int64(count) > policy.CanvasCount {
			return kernel.QuotaExceeded(fmt.Sprintf("账号画布数量不能超过 %d 个", policy.CanvasCount))
		}
		deltaBytes -= usage.CanvasBytes
	}
	return ValidateStructuredQuota(usage, kind, false, deltaBytes, policy)
}
