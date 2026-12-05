package task

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	cp "yingce/backend/internal/creationplatform"
)

// MaxIdempotencyKeyRunes 是任务提交幂等键的长度上限。
const MaxIdempotencyKeyRunes = 160

// SubmissionKey 解析提交幂等键：显式键优先，其次请求级，最后 metadata。
// 只做归一化与长度校验，不读取数据库。
func SubmissionKey(explicit, clientOperationID string, input map[string]any) (string, error) {
	key := strings.TrimSpace(explicit)
	if key == "" {
		key = strings.TrimSpace(clientOperationID)
	}
	if key == "" && input != nil {
		if metadata, ok := input["metadata"].(map[string]any); ok {
			key = strings.TrimSpace(stringValue(metadata["clientOperationId"]))
		}
	}
	if len(key) > MaxIdempotencyKeyRunes {
		return "", cp.NewError(cp.CodeInvalidRequest, "幂等键不能超过 160 个字符")
	}
	return key, nil
}

// FingerprintInput 是幂等指纹的稳定输入；Input 必须是已归一化的任务输入。
type FingerprintInput struct {
	ProjectID      string
	Type           string
	Operation      string
	Prompt         string
	Provider       string
	Model          string
	LogicalModelID string
	RouteKind      string
	Input          map[string]any
}

// Fingerprint 生成同键异内容判定用的稳定指纹。
func Fingerprint(value FingerprintInput) (string, error) {
	encoded, err := json.Marshal([]any{
		strings.TrimSpace(value.ProjectID),
		strings.TrimSpace(value.Type),
		strings.TrimSpace(value.Operation),
		strings.TrimSpace(value.Prompt),
		strings.TrimSpace(value.Provider),
		strings.TrimSpace(value.Model),
		strings.TrimSpace(value.LogicalModelID),
		strings.ToLower(strings.TrimSpace(value.RouteKind)),
		value.Input,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:]), nil
}

// EnsureInputClientOperationID 把请求级客户端操作 ID 补进 metadata；
// 已有值优先，不覆盖调用方显式写入的键。
func EnsureInputClientOperationID(input map[string]any, clientOperationID string) {
	id := strings.TrimSpace(clientOperationID)
	if id == "" || input == nil {
		return
	}
	metadata, _ := input["metadata"].(map[string]any)
	if metadata == nil {
		metadata = map[string]any{}
		input["metadata"] = metadata
	}
	if stringValue(metadata["clientOperationId"]) == "" {
		metadata["clientOperationId"] = id
	}
}
