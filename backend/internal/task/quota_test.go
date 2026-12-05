package task

import (
	"testing"

	"yingce/backend/internal/platform"
	"yingce/backend/internal/repository"
)

func TestStructuredQuotaChecksBytesAndCounts(t *testing.T) {
	policy := platform.RuntimeResourcePolicy{StructuredDataMB: 10, AssetCount: 2, CanvasCount: 1}
	usage := repository.UserStorageUsage{AssetBytes: 11 * 1024 * 1024}
	if err := ValidateStructuredQuota(usage, "asset", true, 0, policy); err == nil {
		t.Fatal("structured bytes over limit accepted")
	}
	usage = repository.UserStorageUsage{AssetCount: 2}
	if err := ValidateStructuredQuota(usage, "asset", true, 0, policy); err == nil {
		t.Fatal("asset count over limit accepted")
	}
	usage = repository.UserStorageUsage{CanvasCount: 1}
	if err := ValidateStructuredQuota(usage, "canvas", true, 0, policy); err == nil {
		t.Fatal("canvas count over limit accepted")
	}
	if err := ValidateStructuredQuota(repository.UserStorageUsage{}, "asset", true, 0, policy); err != nil {
		t.Fatalf("empty usage rejected: %v", err)
	}
}

func TestTaskQuotaChecksCountAndGrowth(t *testing.T) {
	policy := platform.RuntimeResourcePolicy{TaskCount: 2, TaskDataGB: 1}
	if err := ValidateTaskQuota(repository.UserStorageUsage{TaskCount: 2}, 0, policy); err == nil {
		t.Fatal("task count over limit accepted")
	}
	if err := ValidateTaskQuota(repository.UserStorageUsage{TaskCount: 1, TaskBytes: 1024 * 1024 * 1024}, 1, policy); err == nil {
		t.Fatal("task data over limit accepted")
	}
	if err := ValidateTaskDataGrowthQuota(repository.UserStorageUsage{}, 1, policy); err != nil {
		t.Fatal(err)
	}
	if err := ValidateAPICallLogQuota(repository.UserStorageUsage{APICallCount: 3}, 0, platform.RuntimeResourcePolicy{APICallLogCount: 3, TaskDataGB: 1}); err == nil {
		t.Fatal("api call log count over limit accepted")
	}
}

func TestStructuredReplacementQuotaUsesNewTotals(t *testing.T) {
	policy := platform.RuntimeResourcePolicy{StructuredDataMB: 10, AssetCount: 3}
	if err := ValidateStructuredReplacementQuota(repository.UserStorageUsage{AssetCount: 3, AssetBytes: 1024}, "asset", 2, 0, policy); err != nil {
		t.Fatalf("replacement under limit rejected: %v", err)
	}
	if err := ValidateStructuredReplacementQuota(repository.UserStorageUsage{}, "asset", 4, 0, policy); err == nil {
		t.Fatal("replacement count over limit accepted")
	}
}
