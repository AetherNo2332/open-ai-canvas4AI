// Package canvascommand 是 canvas 命令的计划/编排/门面层。
//
// 本包只声明窄接口与公共值类型，不 import internal/app：命令表、词法编译、
// 文件系统与 4AI 原子操作全部由 app 侧 adapter 经端口注入。这样模块侧不会
// 长出第二套命令语义，也不会把 4AI 原子函数反向依赖进编排层。
package canvascommand

import (
	"context"
	"encoding/json"
)

// Class 是编译出口的命令分类；分类结果决定走只读通道、写通道还是直接拒绝。
type Class uint8

const (
	ClassRead Class = iota
	ClassWrite
	ClassDestructive
	ClassUnsupported
)

func (c Class) String() string {
	switch c {
	case ClassRead:
		return "read"
	case ClassWrite:
		return "write"
	case ClassDestructive:
		return "destructive"
	default:
		return "unsupported"
	}
}

// Call 是门面接收的工具调用。Arguments 里只允许 command；revision /
// snapshotHash 之类版本令牌永远由服务端账本提供，不接受模型传入。
type Call struct {
	ID        string          `json:"id"`
	Tool      string          `json:"tool"`
	Command   string          `json:"command"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Freshness 完全来自服务端账本。模型永不传 revision / snapshotHash。
type Freshness struct {
	Version  int64 `json:"version"`
	Revision int64 `json:"revision"`
	Partial  bool  `json:"partial,omitempty"`
}

// Context 是单次门面调用的运行上下文；Freshness 由 app adapter 从读账本填入。
type Context struct {
	UserID         string
	CanvasID       string
	PermissionMode string
	Freshness      *Freshness
}

// PreviewItem / Preview 是与审批预览同形的窄数据，不含版本令牌。
// OpID 是稳定 op-N 身份，只供 UI 逐项决策，不进模型回执 / schema / prompt。
type PreviewItem struct {
	OpID      string   `json:"opId,omitempty"`
	Operation string   `json:"operation"`
	NodeID    string   `json:"nodeId,omitempty"`
	NodeTitle string   `json:"nodeTitle,omitempty"`
	Summary   string   `json:"summary,omitempty"`
	Details   []string `json:"details,omitempty"`
	Fields    []string `json:"fields,omitempty"`
}

type Preview struct {
	Kind        string        `json:"kind"`
	Title       string        `json:"title"`
	Description string        `json:"description"`
	Items       []PreviewItem `json:"items,omitempty"`
}

// 连接符与效果的口径与 4AI canvasCommand 命令面一致，避免两套字符串常量。
const (
	ConnectorNone      = ""
	ConnectorAnd       = "&&"
	ConnectorOr        = "||"
	ConnectorSemicolon = ";"
)

const (
	EffectNone        = "none"
	EffectDataWrite   = "dataWrite"
	EffectDestructive = "destructive"
	EffectGenerate    = "generate"
	EffectFilter      = "filter"
)

// CompiledStep 是编译器的窄 DTO，不含 app 层类型。Pipeline 是过滤段，
// 第一段为主体；Body 是 heredoc 正文（4AI 编译时单独切出）。
type CompiledStep struct {
	Name      string   `json:"name"`
	Args      []string `json:"args,omitempty"`
	Source    string   `json:"source"`
	Body      string   `json:"body,omitempty"`
	Connector string   `json:"connector,omitempty"`
	// Number 是 4AI 词法层从 -n 抽出的行号标志；过滤器需要它才能正确
	// 兑现 `cat -n | head` / `grep -n` 的语义。
	Number bool `json:"number,omitempty"`
	// BindPrev 标记编译器展开出的 run @new：它引用同一计划内紧邻前序
	// new op 运行期产出的真实 nodeID。该引用只在执行器内存态解析。
	BindPrev bool           `json:"bindPrev,omitempty"`
	Pipeline []CompiledStep `json:"pipeline,omitempty"`
}

// CompilerPort 复用 4AI 的 canvasCommandCompileStatements，模块不持有第二套词法。
type CompilerPort interface {
	Compile(command string) ([]CompiledStep, error)
}

// CatalogPort 复用 4AI 的 canvasCommandSpecs，模块不持有第二套命令表。
type CatalogPort interface {
	Known(name string) bool
	Sensitive(name string) bool
	Destructive(name string) bool
	ReadNames() []string
	Action(name string) string
}

// FreshnessPort 复用 4AI 的读账本与画布修订口径。
type FreshnessPort interface {
	Ledger(ctx context.Context, userID, canvasID string) (*Freshness, error)
	CurrentRevision(ctx context.Context, userID, canvasID string) (int64, error)
}

// WriteValidationPort checks the dependencies of the complete command against
// the server read ledger before any operation can change business data.
type WriteValidationPort interface {
	ValidateWrite(ctx context.Context, runtime Context, call Call) error
}

// ReadPort 复用 4AI 的 canvasCommandHandleRead。
type ReadPort interface {
	Read(ctx context.Context, call Call) (any, error)
}

// WritePort 复用 4AI 的 applyCloudAgentCanvasCommandWithLedger / canvasCommandExecWrite。
type WritePort interface {
	Write(ctx context.Context, runtime Context, call Call) (any, error)
}

// PreviewPort 复用 4AI 的 resolveCloudAgentCanvasCommandApproval。
type PreviewPort interface {
	Prepare(ctx context.Context, runtime Context, call Call) (Preview, error)
}

// GeneratePreview 是生成 op 的审批卡细节：条目数、模型名、规格与预估报价。
// 它只补 Details；卡片的 Summary / opId / 审批状态机仍由 gate 决定。
type GeneratePreview struct {
	Details []string
}

// GeneratePort 把 run op 接到 4AI 既有媒体批次状态机。Prepare 只做不扣费的
// 准入与报价；Submit 在批准后（或 auto 模式）才开始提交批次。ref 是展开出的
// run @new 绑定的前序 new op（独立 run 时为 nil）。
type GeneratePort interface {
	PrepareGenerate(ctx context.Context, runtime Context, call Call, ref *Call) (GeneratePreview, error)
	SubmitGenerate(ctx context.Context, runtime Context, call Call, ref *Call) (any, error)
}

// NodeRefPort 报告前序 new op 在本次执行里真实产出的 nodeID。它只存在于单次
// Execute 的内存态，绝不进入 PlanState / StateJSON / 持久化 DB；恢复场景下
// 按 new 的声明在画布上重新定位同一个节点，不持久化任何 ID 绑定。
type NodeRefPort interface {
	CreatedNodeID(callID string) string
	ResolveCreatedNode(ctx context.Context, runtime Context, call Call) (string, error)
}

// FilterPort 让 Pipeline 过滤段仍按 4AI 的文本工具口径执行（head/tail/grep/wc）。
// source 是过滤段的命令原文，input 是上一段交付的文本。
type FilterPort interface {
	Filter(ctx context.Context, name string, args []string, numbered bool, source, input string) (string, error)
}

// ReadFootprintPort 从一次只读原子回执里提取「真正完整交付」的字段级足迹
// （nodeID -> capability 写面字段键）。提取不了就返回空，绝不扩大范围。
type ReadFootprintPort interface {
	Footprint(ctx context.Context, call Call, output string) map[string][]string
}

// ReadLedgerPort 把字段级足迹并进服务端读账本；账本缺失或格式过期时由 4AI
// 侧 fail-closed 重建，读取本身不因记账失败而报错。
type ReadLedgerPort interface {
	RecordFields(ctx context.Context, userID, canvasID string, revision int64, footprints map[string][]string) error
}
