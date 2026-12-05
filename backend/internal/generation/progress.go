package generation

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
)

var progressKeys = []string{"progress", "progresspercent", "progresspercentage", "percent", "percentage", "completion", "completionpercent"}

var progressContainers = []string{"data", "result", "task", "output", "operation", "response", "meta", "metadata"}

// ProgressFromResponse 从上游响应 JSON 中提取标准化百分比进度（0-100）。
func ProgressFromResponse(responseBody []byte) (int, bool) {
	if len(responseBody) == 0 {
		return 0, false
	}
	var payload any
	if err := json.Unmarshal(responseBody, &payload); err != nil {
		return 0, false
	}
	return findProgress(payload, 0)
}

// SyncProgress 提取上游进度并通过 TaskProgress 端口写入任务。
func (e *Engine) SyncProgress(taskID string, responseBody []byte) {
	if e == nil || e.deps.Progress == nil || strings.TrimSpace(taskID) == "" {
		return
	}
	if _, ok := ProgressFromResponse(responseBody); !ok {
		return
	}
	e.deps.Progress.SyncProviderTaskProgress(taskID, responseBody)
}

func findProgress(value any, depth int) (int, bool) {
	if depth > 8 {
		return 0, false
	}
	switch current := value.(type) {
	case map[string]any:
		if progress, ok := findProgressInMap(current, depth); ok {
			return progress, true
		}
	case []any:
		for _, nested := range current {
			if progress, ok := findProgress(nested, depth+1); ok {
				return progress, true
			}
		}
	}
	return 0, false
}

func findProgressInMap(current map[string]any, depth int) (int, bool) {
	for _, wantedKey := range progressKeys {
		for key, candidate := range current {
			if normalizeProgressKey(key) != wantedKey {
				continue
			}
			if progress, ok := normalizeProgressValue(candidate); ok {
				return progress, true
			}
		}
	}
	for _, wantedContainer := range progressContainers {
		for key, nested := range current {
			if normalizeProgressKey(key) != wantedContainer {
				continue
			}
			if progress, ok := findProgress(nested, depth+1); ok {
				return progress, true
			}
		}
	}
	return 0, false
}

func normalizeProgressValue(value any) (int, bool) {
	var number float64
	explicitPercent := false
	switch current := value.(type) {
	case float64:
		number = current
	case string:
		text := strings.TrimSpace(current)
		if text == "" {
			return 0, false
		}
		explicitPercent = strings.HasSuffix(text, "%")
		text = strings.TrimSpace(strings.TrimSuffix(text, "%"))
		parsed, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return 0, false
		}
		number = parsed
	default:
		return 0, false
	}
	if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 || number > 100 {
		return 0, false
	}
	if !explicitPercent && number > 0 && number < 1 {
		number *= 100
	}
	return int(math.Round(number)), true
}

func normalizeProgressKey(value string) string {
	return strings.NewReplacer("_", "", "-", "", ".", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(value)))
}
