package app

import (
	"encoding/json"
	"strconv"
	"strings"

	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	taskmod "yingce/backend/internal/task"
	"yingce/backend/internal/workbench"
)

// TaskSummary / TaskClientContext / TaskBillingSummary 由 task 模块定义，
// app 只做别名与适配，响应 JSON 保持逐字段一致。
type TaskSummary = taskmod.Summary

type TaskClientContext = taskmod.ClientContext

type TaskBillingSummary = taskmod.BillingSummary

func taskBillingSummary(order model.BillingOrder) *TaskBillingSummary {
	return taskmod.BillingSummaryOf(order)
}

func taskSummariesForOutput(tasks []model.Task) []TaskSummary {
	return taskmod.Summaries(tasks)
}

func taskSummariesForOutputWithBilling(tasks []model.Task, orders map[string]model.BillingOrder) []TaskSummary {
	return taskmod.SummariesWithBilling(tasks, orders)
}

func taskSummaryForOutput(task model.Task) TaskSummary {
	return taskmod.SummaryOf(task)
}

func taskClientContext(raw string) *TaskClientContext {
	return taskmod.ClientContextOf(raw)
}

func taskMediaPreview(raw string, taskType string) (string, string) {
	return taskmod.MediaPreview(raw, taskType)
}

func taskMediaPreviewWithPoster(raw string, taskType string) (string, string, string) {
	return taskmod.MediaPreviewWithPoster(raw, taskType)
}

func truncateRunes(value string, limit int) string {
	return kernel.TruncateRunes(value, limit)
}

func taskForOutput(task model.Task) *model.Task {
	task.ClientOperationID = taskInputClientOperationID(task.InputJSON)
	task.CanRecoverMedia = task.MediaRecoveryJSON != "" && task.Status == model.TaskStatusFailed
	task.Diagnostic = taskExecutionDiagnostic(&task)
	task.InputJSON = publicTaskInputJSON(task.InputJSON)
	// Task.Error 可能来自历史记录中的“前置原因；上游：原文”。
	// 普通用户任务接口只返回可行动提示，完整上游诊断留在后台请求日志。
	if strings.TrimSpace(task.Error) != "" {
		task.Error = userFacingTaskError(task.Error)
	}
	task.ProviderCancelError = sanitizeUserVisibleError(task.ProviderCancelError)
	// 普通任务接口只暴露前台模型身份；渠道模型和供应线路属于管理员内部信息。
	task.LogicalModelRevisionID = ""
	task.RouteID = ""
	task.ChannelModelID = ""
	return &task
}

func publicTaskInputJSON(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(raw), &input); err != nil {
		return ""
	}
	public := map[string]any{}
	// 任务完成后仍需依靠这些非敏感 ID 恢复项目产物归属；密钥等配置继续被过滤。
	for _, key := range []string{"mode", "metadata", "workflowStepId", "domainProjectId", "assetVersionId", "resourceId", "mediaType", "role"} {
		if value, ok := input[key]; ok {
			public[key] = value
		}
	}
	if len(public) == 0 {
		return ""
	}
	if workbench := publicWorkbenchInput(input); workbench != nil {
		public["workbench"] = workbench
	}
	data, _ := json.Marshal(public)
	return string(data)
}

func publicWorkbenchInput(input map[string]any) map[string]any {
	metadata, ok := input["metadata"].(map[string]any)
	if !ok || metadata["source"] != "workbench" {
		return nil
	}
	kind := strings.TrimSpace(stringValue(metadata["workbenchKind"]))
	if kind != model.WorkbenchKindImage && kind != model.WorkbenchKindVideo {
		return nil
	}
	snapshot, _ := metadata["workbench"].(map[string]any)
	result := map[string]any{
		"kind":       kind,
		"parameters": publicWorkbenchParameters(kind, snapshot, input),
	}
	if toolID := strings.TrimSpace(stringValue(metadata["workbenchToolId"])); toolID != "" {
		result["toolId"] = toolID
	}
	if presetID := strings.TrimSpace(stringValue(metadata["workbenchPresetId"])); presetID != "" {
		result["presetId"] = presetID
	}
	result["references"] = publicWorkbenchReferences(snapshot["references"], input)
	if batch, ok := snapshot["batch"].(map[string]any); ok {
		id := strings.TrimSpace(stringValue(batch["id"]))
		index, indexOK := workbenchBatchInteger(batch["index"])
		count, countOK := workbenchBatchInteger(batch["count"])
		if indexOK && countOK && workbench.ValidTaskBatch(id, index, count) {
			result["batch"] = map[string]any{"id": id, "index": index, "count": count}
		}
	}
	return result
}

// 批次序号从 0 开始，不能复用 workbenchInteger（它要求 >= 1）。
func workbenchBatchInteger(value any) (int, bool) {
	switch number := value.(type) {
	case float64:
		parsed := int(number)
		return parsed, float64(parsed) == number
	case int:
		return number, true
	case int64:
		parsed := int(number)
		return parsed, int64(parsed) == number
	case json.Number:
		parsed, err := strconv.Atoi(number.String())
		return parsed, err == nil
	default:
		return 0, false
	}
}

func publicWorkbenchParameters(kind string, snapshot, input map[string]any) map[string]any {
	parameters, _ := snapshot["parameters"].(map[string]any)
	config, _ := input["config"].(map[string]any)
	result := map[string]any{}
	if kind == model.WorkbenchKindImage {
		copyWorkbenchTextParameter(result, "size", parameters["size"])
		copyWorkbenchTextParameter(result, "quality", parameters["quality"])
		copyWorkbenchTextParameter(result, "imageResolution", parameters["imageResolution"])
		if result["size"] == nil {
			copyWorkbenchTextParameter(result, "size", config["size"])
		}
		if result["quality"] == nil {
			copyWorkbenchTextParameter(result, "quality", config["quality"])
		}
		if result["imageResolution"] == nil {
			copyWorkbenchTextParameter(result, "imageResolution", config["imageResolution"])
		}
		if value, ok := workbenchInteger(parameters["count"], 20); ok {
			result["count"] = value
		} else if value, ok := workbenchInteger(config["count"], 20); ok {
			result["count"] = value
		}
		return result
	}
	if value, ok := workbenchInteger(parameters["seconds"], 3600); ok {
		result["seconds"] = value
	} else if value, ok := workbenchInteger(config["videoSeconds"], 3600); ok {
		result["seconds"] = value
	}
	copyWorkbenchTextParameter(result, "ratio", firstWorkbenchValue(parameters["ratio"], config["size"]))
	copyWorkbenchTextParameter(result, "resolution", firstWorkbenchValue(parameters["resolution"], config["vquality"]))
	if value, ok := workbenchBoolean(firstWorkbenchValue(parameters["generateAudio"], config["videoGenerateAudio"])); ok {
		result["generateAudio"] = value
	}
	if value, ok := workbenchBoolean(firstWorkbenchValue(parameters["watermark"], config["videoWatermark"])); ok {
		result["watermark"] = value
	}
	return result
}

func firstWorkbenchValue(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}

func copyWorkbenchTextParameter(target map[string]any, key string, value any) {
	text, ok := value.(string)
	text = strings.TrimSpace(text)
	if ok && text != "" && len(text) <= 64 && !strings.Contains(text, "://") && !strings.HasPrefix(strings.ToLower(text), "data:") {
		target[key] = text
	}
}

func workbenchInteger(value any, max int) (int, bool) {
	var parsed int
	switch number := value.(type) {
	case float64:
		parsed = int(number)
		if float64(parsed) != number {
			return 0, false
		}
	case int:
		parsed = number
	case int64:
		parsed = int(number)
		if int64(parsed) != number {
			return 0, false
		}
	case json.Number:
		var err error
		parsed, err = strconv.Atoi(number.String())
		if err != nil {
			return 0, false
		}
	case string:
		var err error
		parsed, err = strconv.Atoi(strings.TrimSpace(number))
		if err != nil {
			return 0, false
		}
	default:
		return 0, false
	}
	return parsed, parsed >= 1 && parsed <= max
}

func workbenchBoolean(value any) (bool, bool) {
	switch flag := value.(type) {
	case bool:
		return flag, true
	case string:
		if strings.EqualFold(flag, "true") {
			return true, true
		}
		if strings.EqualFold(flag, "false") {
			return false, true
		}
	}
	return false, false
}

func publicWorkbenchReferences(snapshotReferences any, input map[string]any) []map[string]any {
	result := make([]map[string]any, 0, 20)
	appendReference := func(value map[string]any, fallbackKind string) {
		if len(result) >= 20 {
			return
		}
		resourceID := strings.TrimSpace(stringValue(value["resourceId"]))
		if resourceID == "" {
			storageKey := strings.TrimSpace(stringValue(value["storageKey"]))
			if strings.HasPrefix(storageKey, "resource:") {
				resourceID = strings.TrimPrefix(storageKey, "resource:")
			}
		}
		if resourceID == "" || strings.ContainsAny(resourceID, "/\\?#") {
			return
		}
		kind := strings.TrimSpace(stringValue(value["kind"]))
		if kind != "image" && kind != "video" && kind != "audio" {
			kind = fallbackKind
		}
		if kind != "image" && kind != "video" && kind != "audio" {
			return
		}
		item := map[string]any{"resourceId": resourceID, "kind": kind}
		role := strings.TrimSpace(stringValue(value["role"]))
		if role == "reference" || role == "first_frame" || role == "last_frame" {
			item["role"] = role
		}
		if slotKey := safeWorkbenchSlotKey(stringValue(value["slotKey"])); slotKey != "" {
			item["slotKey"] = slotKey
		}
		result = append(result, item)
	}
	if values, ok := snapshotReferences.([]any); ok {
		for _, value := range values {
			if item, ok := value.(map[string]any); ok {
				appendReference(item, "")
			}
		}
	}
	if len(result) > 0 {
		return result
	}
	for _, group := range []struct{ key, kind string }{{"referenceImages", "image"}, {"referenceVideos", "video"}, {"referenceAudios", "audio"}} {
		values, _ := input[group.key].([]any)
		for _, value := range values {
			if item, ok := value.(map[string]any); ok {
				appendReference(item, group.kind)
			}
		}
	}
	return result
}

func safeWorkbenchSlotKey(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || len(value) > 64 {
		return ""
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9') || character == '_' || character == '-' {
			continue
		}
		return ""
	}
	return value
}
