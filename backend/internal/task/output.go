package task

import (
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"yingce/backend/internal/assets"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/task/runtime"
	"yingce/backend/internal/workbench"
)

// ContentModerationErrorCode 是内容审核失败对外的稳定错误码。
const ContentModerationErrorCode = "sensitive_words_detected"

// Summary 是任务列表/会话详情的读模型，不直接复用数据库 Task，避免把
// 渠道模型、供应线路和受保护输入泄露到普通用户接口。
type Summary struct {
	ID                        string                     `json:"id"`
	ClientOperationID         string                     `json:"clientOperationId,omitempty"`
	ProjectID                 string                     `json:"projectId,omitempty"`
	CanvasID                  string                     `json:"canvasId,omitempty"`
	Type                      string                     `json:"type"`
	Status                    model.TaskStatus           `json:"status"`
	Stage                     string                     `json:"stage"`
	MediaStage                string                     `json:"mediaStage,omitempty"`
	CanRecoverMedia           bool                       `json:"canRecoverMedia,omitempty"`
	Progress                  int                        `json:"progress"`
	Prompt                    string                     `json:"prompt"`
	Operation                 string                     `json:"operation,omitempty"`
	Provider                  string                     `json:"provider,omitempty"`
	Model                     string                     `json:"model,omitempty"`
	ProviderRequestID         string                     `json:"providerRequestId,omitempty"`
	ProviderCancelStatus      model.ProviderCancelStatus `json:"providerCancelStatus,omitempty"`
	ProviderCancelError       string                     `json:"providerCancelError,omitempty"`
	ProviderCancelAttempts    int                        `json:"providerCancelAttempts,omitempty"`
	ProviderCancelRequestedAt *time.Time                 `json:"providerCancelRequestedAt,omitempty"`
	ProviderCancelledAt       *time.Time                 `json:"providerCancelledAt,omitempty"`
	ErrorCode                 string                     `json:"errorCode,omitempty"`
	PreviewURL                string                     `json:"previewUrl,omitempty"`
	PreviewKind               string                     `json:"previewKind,omitempty"`
	PreviewPosterURL          string                     `json:"previewPosterUrl,omitempty"`
	Attempts                  int                        `json:"attempts"`
	StartedAt                 *time.Time                 `json:"startedAt"`
	CompletedAt               *time.Time                 `json:"completedAt"`
	CreatedAt                 time.Time                  `json:"createdAt"`
	UpdatedAt                 time.Time                  `json:"updatedAt"`
	Billing                   *BillingSummary            `json:"billing,omitempty"`
	ClientContext             *ClientContext             `json:"clientContext,omitempty"`
}

// ClientContext 是列表恢复页面所需的非敏感关联 ID。
type ClientContext struct {
	NodeID           string `json:"nodeId,omitempty"`
	ConversationID   string `json:"conversationId,omitempty"`
	MessageID        string `json:"messageId,omitempty"`
	BatchID          string `json:"batchId,omitempty"`
	BatchIndex       int    `json:"batchIndex,omitempty"`
	BatchCount       int    `json:"batchCount,omitempty"`
	DomainProjectID  string `json:"domainProjectId,omitempty"`
	ChapterID        string `json:"chapterId,omitempty"`
	ChapterOperation string `json:"chapterOperation,omitempty"`
	ShotID           string `json:"shotId,omitempty"`
	WorkflowStepID   string `json:"workflowStepId,omitempty"`
	ArtifactType     string `json:"artifactType,omitempty"`
}

// BillingSummary 是任务列表展示的计费摘要。冻结额与实收分列：只有已结算订单才有实收。
type BillingSummary struct {
	AmountMicrocredits   int64               `json:"amountMicrocredits"`
	ReservedMicrocredits int64               `json:"reservedMicrocredits"`
	ChargedMicrocredits  *int64              `json:"chargedMicrocredits,omitempty"`
	RefundedMicrocredits int64               `json:"refundedMicrocredits"`
	Status               model.BillingStatus `json:"status"`
}

// BillingSummaryOf 把账务订单收成列表展示口径。
func BillingSummaryOf(order model.BillingOrder) *BillingSummary {
	summary := &BillingSummary{
		AmountMicrocredits: order.AmountMicrocredits, ReservedMicrocredits: order.AmountMicrocredits,
		RefundedMicrocredits: order.RefundedAmountMicrocredits, Status: order.Status,
	}
	if order.Status == model.BillingStatusSettled {
		charged := order.ActualAmountMicrocredits
		summary.ChargedMicrocredits = &charged
	}
	return summary
}

// Summaries 是不带账务行的列表投影。
func Summaries(tasks []model.Task) []Summary {
	return SummariesWithBilling(tasks, nil)
}

// SummariesWithBilling 按任务顺序生成摘要，并把账务订单并入对应任务。
func SummariesWithBilling(tasks []model.Task, orders map[string]model.BillingOrder) []Summary {
	result := make([]Summary, 0, len(tasks))
	for _, value := range tasks {
		summary := SummaryOf(value)
		if order, ok := orders[value.ID]; ok {
			summary.Billing = BillingSummaryOf(order)
			if summary.ProviderRequestID == "" {
				summary.ProviderRequestID = order.ProviderRequestID
			}
		}
		result = append(result, summary)
	}
	return result
}

// SummaryOf 把一条任务行投影成用户可见摘要。
func SummaryOf(value model.Task) Summary {
	errorCode := ""
	if IsContentModerationFailure(value.Error) {
		errorCode = ContentModerationErrorCode
	}
	previewURL, previewKind, previewPosterURL := MediaPreviewWithPoster(value.ResultJSON, value.Type)
	return Summary{
		ID:                        value.ID,
		ClientOperationID:         InputClientOperationID(value.InputJSON),
		ProjectID:                 value.ProjectID,
		CanvasID:                  value.CanvasID,
		Type:                      value.Type,
		Status:                    value.Status,
		Stage:                     value.Stage,
		MediaStage:                value.MediaStage,
		CanRecoverMedia:           value.MediaRecoveryJSON != "" && value.Status == model.TaskStatusFailed,
		Progress:                  value.Progress,
		Prompt:                    kernel.TruncateRunes(value.Prompt, 500),
		Operation:                 value.Operation,
		Provider:                  value.Provider,
		Model:                     value.Model,
		ProviderRequestID:         value.ProviderRequestID,
		ProviderCancelStatus:      value.ProviderCancelStatus,
		ProviderCancelError:       SanitizeUserVisibleError(value.ProviderCancelError),
		ProviderCancelAttempts:    value.ProviderCancelAttempts,
		ProviderCancelRequestedAt: value.ProviderCancelRequestedAt,
		ProviderCancelledAt:       value.ProviderCancelledAt,
		ErrorCode:                 errorCode,
		PreviewURL:                previewURL,
		PreviewKind:               previewKind,
		PreviewPosterURL:          previewPosterURL,
		Attempts:                  value.Attempts,
		StartedAt:                 value.StartedAt,
		CompletedAt:               value.CompletedAt,
		CreatedAt:                 value.CreatedAt,
		UpdatedAt:                 value.UpdatedAt,
		ClientContext:             ClientContextOf(value.InputJSON),
	}
}

// ClientContextOf 只暴露页面恢复所需的非敏感关联 ID，不下发完整任务输入。
func ClientContextOf(raw string) *ClientContext {
	var input struct {
		Metadata struct {
			Source          string `json:"source"`
			NodeID          string `json:"nodeId"`
			ConversationID  string `json:"conversationId"`
			MessageID       string `json:"messageId"`
			BatchIndex      int    `json:"batchIndex"`
			BatchCount      int    `json:"batchCount"`
			DomainProjectID string `json:"domainProjectId"`
			ChapterID       string `json:"chapterId"`
			Operation       string `json:"operation"`
			ShotID          string `json:"shotId"`
			WorkflowStepID  string `json:"workflowStepId"`
			ArtifactType    string `json:"artifactType"`
			Workbench       struct {
				Batch struct {
					ID    string `json:"id"`
					Index int    `json:"index"`
					Count int    `json:"count"`
				} `json:"batch"`
			} `json:"workbench"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(raw), &input) != nil {
		return nil
	}
	metadata := input.Metadata
	context := &ClientContext{NodeID: metadata.NodeID}
	if metadata.Source == "create-page" && metadata.ConversationID != "" && metadata.MessageID != "" {
		context.ConversationID = metadata.ConversationID
		context.MessageID = metadata.MessageID
		context.BatchIndex = metadata.BatchIndex
		context.BatchCount = metadata.BatchCount
		return context
	}
	if batch := metadata.Workbench.Batch; metadata.Source == "workbench" && workbench.ValidTaskBatch(batch.ID, batch.Index, batch.Count) {
		context.BatchID = batch.ID
		context.BatchIndex = batch.Index
		context.BatchCount = batch.Count
		return context
	}
	if metadata.ShotID != "" && metadata.WorkflowStepID != "" {
		context.DomainProjectID = metadata.DomainProjectID
		context.ShotID = metadata.ShotID
		context.WorkflowStepID = metadata.WorkflowStepID
		context.ArtifactType = metadata.ArtifactType
		return context
	}
	chapterOperation := ""
	if metadata.Operation == "chapter_character_breakdown" {
		chapterOperation = "characters"
	} else if metadata.Source == "short-drama-chapter-storyboard" {
		chapterOperation = "storyboard"
	}
	if chapterOperation == "" || metadata.DomainProjectID == "" || metadata.ChapterID == "" {
		if context.NodeID == "" {
			return nil
		}
		return context
	}
	context.DomainProjectID = metadata.DomainProjectID
	context.ChapterID = metadata.ChapterID
	context.ChapterOperation = chapterOperation
	return context
}

// InputClientOperationID 读取幂等键；只认 metadata 下的显式字段。
func InputClientOperationID(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	var input struct {
		Metadata struct {
			ClientOperationID string `json:"clientOperationId"`
		} `json:"metadata"`
	}
	if json.Unmarshal([]byte(raw), &input) != nil {
		return ""
	}
	return strings.TrimSpace(input.Metadata.ClientOperationID)
}

var userVisibleTaskID = regexp.MustCompile("(?i)\\btask[_-][a-z0-9][a-z0-9_-]{2,}\\b")

// SanitizeUserVisibleError 隐藏任务标识与上游地址，保留可行动原因。
func SanitizeUserVisibleError(value string) string {
	return userVisibleTaskID.ReplaceAllString(taskruntime.RedactUpstreamAddress(value), "[任务标识已隐藏]")
}

// IsContentModerationFailure 判断错误文本是否命中内容审核稳定错误码。
func IsContentModerationFailure(value string) bool {
	return strings.Contains(strings.ToLower(value), ContentModerationErrorCode)
}

func MediaPreview(raw string, taskType string) (string, string) {
	previewURL, previewKind, _ := MediaPreviewWithPoster(raw, taskType)
	return previewURL, previewKind
}

func MediaPreviewWithPoster(raw string, taskType string) (string, string, string) {
	if strings.TrimSpace(raw) == "" {
		return "", "", ""
	}
	var payload any
	if json.Unmarshal([]byte(raw), &payload) != nil {
		return "", "", ""
	}
	defaultKind := "image"
	if strings.Contains(strings.ToLower(taskType), "video") {
		defaultKind = "video"
	}
	previewURL, previewKind := findMediaPreview(payload, defaultKind)
	posterURL := findMediaPoster(payload)
	if previewKind == "image" && posterURL == "" {
		posterURL = previewURL
	}
	return previewURL, previewKind, posterURL
}

func findMediaPoster(value any) string {
	switch item := value.(type) {
	case []any:
		for _, child := range item {
			if posterURL := findMediaPoster(child); posterURL != "" {
				return posterURL
			}
		}
	case map[string]any:
		for _, key := range []string{"posterUrl", "posterURL", "thumbnailUrl", "thumbnailURL", "coverUrl", "coverURL", "poster", "thumbnail", "cover"} {
			child, exists := item[key]
			if !exists {
				continue
			}
			if previewURL, previewKind := findMediaPreview(child, "image"); previewURL != "" && previewKind == "image" {
				return previewURL
			}
		}
		for _, child := range item {
			if posterURL := findMediaPoster(child); posterURL != "" {
				return posterURL
			}
		}
	}
	return ""
}

func findMediaPreview(value any, hint string) (string, string) {
	switch item := value.(type) {
	case string:
		text := strings.TrimSpace(item)
		if !assets.IsFileURL(text) && !strings.HasPrefix(text, "http://") && !strings.HasPrefix(text, "https://") {
			return "", ""
		}
		kind := hint
		lower := strings.ToLower(text)
		if strings.Contains(lower, ".mp4") || strings.Contains(lower, ".webm") || strings.Contains(lower, ".mov") {
			kind = "video"
		} else if kind != "video" {
			kind = "image"
		}
		return text, kind
	case []any:
		for _, child := range item {
			if previewURL, previewKind := findMediaPreview(child, hint); previewURL != "" {
				return previewURL, previewKind
			}
		}
	case map[string]any:
		for _, key := range []string{"images", "image", "video", "dataUrl", "url", "resultUrl", "outputUrl"} {
			child, exists := item[key]
			if !exists {
				continue
			}
			childHint := hint
			if key == "video" {
				childHint = "video"
			} else if key == "images" || key == "image" {
				childHint = "image"
			}
			if previewURL, previewKind := findMediaPreview(child, childHint); previewURL != "" {
				return previewURL, previewKind
			}
		}
	}
	return "", ""
}
