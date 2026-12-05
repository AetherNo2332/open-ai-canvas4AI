package task

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"yingce/backend/internal/protocol"
)

// MediaCheckpoint 是媒体任务中断恢复的持久检查点；加密存储由调用方负责。
type MediaCheckpoint struct {
	Mode           string                `json:"mode"`
	Items          []MediaCheckpointItem `json:"items"`
	StartedAt      time.Time             `json:"startedAt"`
	Attempts       int                   `json:"attempts"`
	ManualAttempts int                   `json:"manualAttempts"`
	LastManualAt   time.Time             `json:"lastManualAt"`
	// RefundedBilling 是管理员恢复已退款订单时的计费决定：charge 补扣，waive 免除。
	// 为空时，已退款订单交付成功后也不会自动补扣。
	RefundedBilling string `json:"refundedBilling,omitempty"`
}

// MediaCheckpointItem 是单个媒体产物的下载/保存进度。
type MediaCheckpointItem struct {
	Reference  protocol.MediaReference `json:"reference"`
	TempName   string                  `json:"tempName,omitempty"`
	MIMEType   string                  `json:"mimeType,omitempty"`
	ResourceID string                  `json:"resourceId,omitempty"`
}

const (
	RefundedBillingCharge = "charge"
	RefundedBillingWaive  = "waive"
)

// GenerationMediaAssetID 与浏览器物化使用同一确定性键，重连画布不会重复建素材。
func GenerationMediaAssetID(taskID string, index int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("materialize:%s:%d", taskID, index)))
	return "generation_" + hex.EncodeToString(sum[:])
}
