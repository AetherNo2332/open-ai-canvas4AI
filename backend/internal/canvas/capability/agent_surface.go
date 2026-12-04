package capability

import "strings"

// AgentFieldSurfaceCategory 是 Agent 暴露面排除的四类封闭集合。类别含义与
// shortplay 的可编辑面等式一致：display（纯展示）、server-owned（服务端持有）、
// source-elsewhere（事实源不在节点）、request-parameter（请求参数偏好）。
type AgentFieldSurfaceCategory string

const (
	AgentSurfaceDisplay          AgentFieldSurfaceCategory = "display"
	AgentSurfaceServerOwned      AgentFieldSurfaceCategory = "server-owned"
	AgentSurfaceSourceElsewhere  AgentFieldSurfaceCategory = "source-elsewhere"
	AgentSurfaceRequestParameter AgentFieldSurfaceCategory = "request-parameter"
)

// AgentFieldExclusion 是一条 Agent 暴露面排除项。Type 为 "*" 表示对所有 Agent
// 可见类型成立；Path 为 "*" 表示整个类型不暴露（VisualOnly）。
type AgentFieldExclusion struct {
	Type     string
	Path     string
	Category AgentFieldSurfaceCategory
	Reason   string
}

// AgentFieldExclusions 是 Agent 暴露面的唯一排除清单。每条都必须能回溯到
// 「前端确实能改它」+「它不该进 Agent 写面」+「为什么」三件事；新增排除项前
// 先判断是字段声明漏了，还是它真的属于这四类之一。
//
// 本清单是 shortplay 的 editableSurfaceExclusions 在 4AI 基座上的重放：
// 原始 PatchFields 保留给前端保存与服务端几何，只有 Agent 视图按这里收窄。
func AgentFieldExclusions() []AgentFieldExclusion {
	return []AgentFieldExclusion{
		// ---- 展示 / 布局：不改变生成结果或业务数据 ----
		{Type: "*", Path: "position.x", Category: AgentSurfaceDisplay,
			Reason: "画布横坐标由服务端几何模块落位与整理，模型只决定语义归类"},
		{Type: "*", Path: "position.y", Category: AgentSurfaceDisplay,
			Reason: "画布纵坐标由服务端几何模块落位与整理，模型只决定语义归类"},
		{Type: "*", Path: "width", Category: AgentSurfaceDisplay,
			Reason: "节点宽度是画布布局，用户拖拽调整，不改变生成结果或业务数据"},
		{Type: "*", Path: "height", Category: AgentSurfaceDisplay,
			Reason: "节点高度是画布布局，用户拖拽调整，不改变生成结果或业务数据"},
		{Type: "*", Path: "metadata.manualSize", Category: AgentSurfaceDisplay,
			Reason: "「用户手动定过尺寸」标记，只用来避让图片按真实比例的自动适配"},
		{Type: "*", Path: "metadata.manualTitle", Category: AgentSurfaceDisplay,
			Reason: "改名标记：标题本身已在写面，标记只决定原位重新生成时是否沿用标题"},
		{Type: "*", Path: "metadata.imageBatchExpanded", Category: AgentSurfaceDisplay,
			Reason: "批量图片组的展开/折叠态，纯视觉状态"},
		{Type: "*", Path: "metadata.fontSize", Category: AgentSurfaceDisplay,
			Reason: "正文字号是排版偏好，不改变正文内容"},
		{Type: "text", Path: "metadata.richText", Category: AgentSurfaceDisplay,
			Reason: "WYSIWYG 本机可视化缓存，真相源是 metadata.content"},
		// ---- 服务端持有：agent 写了会被任务观察者或回写链路覆盖 ----
		{Type: "*", Path: "metadata.locked", Category: AgentSurfaceServerOwned,
			Reason: "节点锁：用户可在画布节点工具栏锁定/解锁，画风等托管节点由程序置位；不进 agent 暴露面，也不开放写面"},
		{Type: "*", Path: "metadata.status", Category: AgentSurfaceServerOwned,
			Reason: "任务观察者写入的生成状态"},
		{Type: "*", Path: "metadata.taskId", Category: AgentSurfaceServerOwned,
			Reason: "生成任务 ID，由任务创建链路写入"},
		{Type: "*", Path: "metadata.errorDetails", Category: AgentSurfaceServerOwned,
			Reason: "生成失败原因，由任务观察者写入"},
		{Type: "*", Path: "metadata.assetId", Category: AgentSurfaceServerOwned,
			Reason: "「保存为素材」后回写的素材 ID，不是用户输入"},
		{Type: "image", Path: "metadata.content", Category: AgentSurfaceServerOwned,
			Reason: "媒体 URL：生成结果回写链路写入；对 Agent 开放的是 metadata.generationSpec.prompt"},
		{Type: "video", Path: "metadata.content", Category: AgentSurfaceServerOwned,
			Reason: "媒体 URL：生成结果回写链路写入；对 Agent 开放的是 metadata.generationSpec.prompt"},
		{Type: "audio", Path: "metadata.content", Category: AgentSurfaceServerOwned,
			Reason: "媒体 URL：生成结果回写链路写入；对 Agent 开放的是 metadata.generationSpec.prompt"},
		{Type: "shortplay-asset", Path: "metadata.shortplayAssetImageResourceId", Category: AgentSurfaceServerOwned,
			Reason: "当前生效参考图资源 ID：由出图链路写入"},
		// ---- 事实源不在节点：节点只是视图或快照，改写会被版本校验或回写覆盖 ----
		{Type: "image", Path: "metadata.composerContent", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "image", Path: "metadata.prompt", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "video", Path: "metadata.composerContent", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "video", Path: "metadata.prompt", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "audio", Path: "metadata.composerContent", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "audio", Path: "metadata.prompt", Category: AgentSurfaceSourceElsewhere,
			Reason: "提示词的历史落库副本；声明路径是 metadata.generationSpec.prompt"},
		{Type: "file", Path: "metadata.content", Category: AgentSurfaceSourceElsewhere,
			Reason: "文件正文经 canvas_read_text 按用户权限分页读取，节点不承载正文"},
		{Type: "shortplay-asset", Path: "metadata.characterAssetId", Category: AgentSurfaceSourceElsewhere,
			Reason: "账号角色资产 ID：角色卡设定随角色资产版本走，节点只是快照"},
		{Type: "shortplay-asset", Path: "metadata.characterVersionId", Category: AgentSurfaceSourceElsewhere,
			Reason: "角色卡快照版本：随角色资产版本变化，节点不持有写面"},
		{Type: "shortplay-asset", Path: "metadata.characterVersionPolicy", Category: AgentSurfaceSourceElsewhere,
			Reason: "角色卡版本策略：由创建链路写入，节点只是快照"},
		// ---- 请求参数：扁平镜像由 generationSpec 派生，不是声明路径 ----
		{Type: "*", Path: "metadata.model", Category: AgentSurfaceRequestParameter,
			Reason: "「下一次生成使用的模型」偏好，由请求参数决定，不改变节点后续默认产出的规则"},
		{Type: "*", Path: "metadata.size", Category: AgentSurfaceRequestParameter,
			Reason: "「下一次生成使用的尺寸」偏好，由请求参数决定（其对节点外观的影响属展示派生）"},
		{Type: "frame", Path: "*", Category: AgentSurfaceSourceElsewhere,
			Reason: "VisualOnly 类型：纯视觉分组容器，对 Agent 完全不存在"},
	}
}

func agentExclusionsForType(nodeType string) []AgentFieldExclusion {
	nodeType = normalizeType(nodeType)
	out := make([]AgentFieldExclusion, 0, 4)
	for _, exclusion := range AgentFieldExclusions() {
		if exclusion.Type == "*" || normalizeType(exclusion.Type) == nodeType {
			out = append(out, exclusion)
		}
	}
	return out
}

func agentPathExcluded(nodeType, path string) bool {
	for _, exclusion := range agentExclusionsForType(nodeType) {
		if exclusion.Path == "*" || exclusion.Path == path {
			return true
		}
	}
	return false
}

// AgentDescriptor 返回只含 Agent 可见字段的描述符副本。原始 PatchFields / Fields
// 仍由前端保存、服务端几何和命令引擎使用；这里是唯一收窄点，调用方不得自行
// 维护第二份字段黑名单。
func AgentDescriptor(descriptor Descriptor) Descriptor {
	agent := cloneDescriptor(descriptor)
	if len(agentExclusionsForType(agent.Type)) == 0 {
		return agent
	}
	for key, field := range agent.PatchFields {
		if agentPathExcluded(agent.Type, field.Path) {
			delete(agent.PatchFields, key)
		}
	}
	for key, field := range agent.Fields {
		if agentPathExcluded(agent.Type, field.Path) {
			delete(agent.Fields, key)
		}
	}
	agent.SummaryFields = agentVisibleFieldKeys(agent.SummaryFields, agent)
	agent.DetailFields = agentVisibleFieldKeys(agent.DetailFields, agent)
	return agent
}

// agentVisibleFieldKeys 过滤摘要 / 详情投影的字段键。DetailFields 里还允许
// 「folder.style」这类去掉 metadata. 前缀的路径式写法，而 composerContent 这类
// 键对应的 PatchFields 键可能是 content，所以三种写法都归一到路径后按同一份
// 排除清单判定，不维护第二份键名黑名单。
func agentVisibleFieldKeys(keys []string, descriptor Descriptor) []string {
	out := make([]string, 0, len(keys))
	for _, key := range keys {
		path := "metadata." + key
		if field, ok := descriptor.Fields[key]; ok {
			path = field.Path
		} else if field, ok := descriptor.PatchFields[key]; ok {
			path = field.Path
		} else if strings.Contains(key, ".") {
			path = "metadata." + key
		}
		if agentPathExcluded(descriptor.Type, path) {
			continue
		}
		out = append(out, key)
	}
	return out
}

// AgentResolve / AgentResolveNode 是 Agent 面解析描述符的唯一入口：只收窄字段，
// 不按 VisualOnly 拒绝。VisualOnly 只意味着「不发现、不创建」（AgentList / AgentTypes
// 的口径），已有节点仍要能被读取、引用、删除，batch-table 等专用工具也依赖按类型解析。
func (r *Registry) AgentResolve(nodeType string) (Descriptor, bool) {
	descriptor, ok := r.Resolve(nodeType)
	if !ok {
		return Descriptor{}, false
	}
	return AgentDescriptor(descriptor), true
}

func (r *Registry) AgentResolveNode(nodeType, workflowKind string) (Descriptor, bool) {
	descriptor, ok := r.ResolveNode(nodeType, workflowKind)
	if !ok {
		return Descriptor{}, false
	}
	return AgentDescriptor(descriptor), true
}
