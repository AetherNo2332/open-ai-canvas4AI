package app

import (
	"errors"

	"yingce/backend/internal/canvas/layout"
)

// errCloudAgentSnapshotConflict 标记"画布在模型读取之后变了"这一可恢复结果。
//
// 合并说明：这个辅助函数原本定义在我们的 cloud_agent_runtime.go 里，而合并把云端 Agent
// 主链路整体取上游（上游没有布局工具，改用 cloudAgentMediaAdmissionError 表达媒体准入冲突）。
// 现在它服务于画布写入链路的过期快照判定：画布写入不属于媒体准入，用同一个 409 语义能让
// 运行期把"画布已变化"作为工具结果交回模型（可恢复），而不是判死整轮。
var errCloudAgentSnapshotConflict = errors.New("canvas snapshot conflict")

func cloudAgentSnapshotConflictError(message string) error {
	return &AppError{Status: 409, Code: 409, Message: message, Cause: errCloudAgentSnapshotConflict}
}

func cloudAgentSnapshotConflict(err error) bool {
	return errors.Is(err, errCloudAgentSnapshotConflict)
}

// cloudAgentLayoutLane 把节点类型映射到整理泳道（与前端 canvasLayoutLane 的语义一致：
// 视频 / 音频 / 图片 / 文本，其余类型归文本泳道）。第二个返回值表示该类型是否参与整理。
func cloudAgentLayoutLane(nodeType string) (string, bool) {
	return layout.Lane(nodeType)
}

// cloudAgentLayoutNodes 把画布文档投影成排布输入。parentID 用于判断顶层节点。
func cloudAgentLayoutNodes(doc map[string]any) []layout.Node {
	return layout.ParseDocument(doc).Nodes()
}

// cloudAgentArrangeAddNodePosition 给"没给坐标"的新节点找一个有序的落位：优先采用
// 模型显式给出的单个坐标轴，否则按泳道追加到同类节点之后。连线不再由 Agent 创建，
// 因此这里不再按同批连线推断相对位置。
func cloudAgentArrangeAddNodePosition(doc map[string]any, pending []layout.Node, op agentCanvasOp, hint *layout.Position) (layout.Position, bool) {
	width, height := cloudAgentAddedNodeSize(op.NodeType)
	return layout.ParseDocument(doc).PlaceNode(pending, op.NodeType, width, height, hint)
}

func findLayoutNode(nodes []layout.Node, id string) (layout.Node, bool) {
	return layout.FindNode(nodes, id)
}

func cloudAgentAddedNodeSize(nodeType string) (float64, float64) {
	if capability, ok := cloudAgentNodeCapabilityForType(nodeType); ok {
		return capability.DefaultWidth, capability.DefaultHeight
	}
	return 340, 240
}
