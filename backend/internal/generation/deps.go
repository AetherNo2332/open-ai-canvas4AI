package generation

import (
	"context"
	"net/http"
	"time"

	"yingce/backend/internal/generation/polling"
	"yingce/backend/internal/protocol"
)

// MediaResolver 把画布上的参考素材水合为签名 URL 或内联 data URL。
type MediaResolver interface {
	HydrateGenerationMedia(userID string, input *Input, preferURL bool) error
}

// TaskProgress 更新上游生成进度并追加任务执行日志。
type TaskProgress interface {
	SyncProviderTaskProgress(taskID string, responseBody []byte)
	Log(userID, taskID, level, message, payload string) error
}

// BillingHooks 提供计费核对、结算与退款端口，保证终态判定边界单向。
type BillingHooks interface {
	MarkBillingUncertain(taskID, reason string) error
	Settle(taskID string) error
	Refund(taskID, reason string) error
	RestoreRefunded(taskID, reason string) error
}

// ChannelLimiter 提供渠道级并发槽位与失败反馈端口。
type ChannelLimiter interface {
	AcquireChannelSlot(ctx context.Context, channelID string) (release func(), err error)
	RecordChannelResult(channelID string, success bool)
}

// MediaPersister 把生成结果中的临时媒体转存为持久资源并回填输出结构。
type MediaPersister interface {
	PersistGeneratedMediaResult(ctx context.Context, userID, taskID string, result map[string]interface{}) (map[string]interface{}, error)
}

// Transport 是 generation 执行出站 HTTP 与二进制下载的宿主边界（含 SSRF、熔断、限流与审计）。
type Transport interface {
	Do(ctx context.Context, req *http.Request) ([]byte, string, error)
	DoWithConsumer(ctx context.Context, req *http.Request, onChunk func(string, []byte)) ([]byte, string, error)
	DownloadExternal(ctx context.Context, config Config, rawURL string) ([]byte, string, error)
	DownloadBinary(ctx context.Context, config Config, path string) ([]byte, string, error)
}

// TaskLifecycleHook 提供协议执行期间的幂等键、恢复 ID、分离式回查入队与终态失败通知。
type TaskLifecycleHook interface {
	ResumedProviderRequestID(ctx context.Context) string
	SubmissionKey(ctx context.Context) string
	RecordDetachedProviderTask(ctx context.Context, providerTaskID string, nextPollAt time.Time) error
	RecordTerminalFailure(ctx context.Context, err TerminalError)
	RecoverProtocolMedia(ctx context.Context, config Config, mode string, references []protocol.MediaReference) (map[string]interface{}, bool, error)
	DefaultVideoPollPolicy() polling.Policy
}

// ExecutionHost 承载提示词编译、渠道解析、流式发布、工作流与遗留模式回退。
type ExecutionHost interface {
	PreparePrompt(userID string, input *Input) (promptTemplateOperation string, err error)
	ResolveConfig(config Config) (Config, error)
	IsWorkflowInterface(interfaceType string) bool
	ConfigureTextStreaming(ctx context.Context, taskType string, userID string, input *Input) (cleanup func(), err error)
	RunWorkflow(ctx context.Context, userID string, input Input) (map[string]interface{}, error)
	ApplyStyleProfile(userID string, projectID string, input *Input) error
	ValidateCapabilityAndAssets(ctx context.Context, userID string, input *Input, skipHydration bool) error
	HydrateAndPrepareMedia(ctx context.Context, userID string, input *Input, policy MediaHydrationPolicy) error
	ExecuteProtocolTextCreate(ctx context.Context, input Input, spec protocol.RequestSpec) ([]byte, *protocol.Result, error)
	ShouldUseLegacyMode(ctx context.Context, input Input) bool
	RunLegacyMode(ctx context.Context, userID string, input Input, promptTemplateOperation string) (map[string]interface{}, error)
	PostProcessTextResult(userID string, input Input, promptTemplateOperation string, result map[string]interface{}) error
}

// Deps 汇集 generation 域需要的全部窄端口依赖；本包不持有 Service，也不回环到 internal/service 或 internal/app。
type Deps struct {
	Media      MediaResolver
	Progress   TaskProgress
	Billing    BillingHooks
	Channel    ChannelLimiter
	Persist    MediaPersister
	Transport  Transport
	Lifecycle  TaskLifecycleHook
	Host       ExecutionHost
	Registry   *protocol.Registry
	RegistryFn func() *protocol.Registry
}
