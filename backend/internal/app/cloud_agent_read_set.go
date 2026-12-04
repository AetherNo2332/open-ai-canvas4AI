package app

import (
	"fmt"
	"sort"
	"strings"

	"yingce/backend/internal/canvas/capability"
	"yingce/backend/internal/canvas/contract"
	"yingce/backend/internal/canvas/relation"
)

// 本文件是「读集哈希」（L1）：把一次画布写入的新鲜度判据从「整张画布」收敛到
// 「这次写入真正依赖了什么」。
//
// 边界：并发安全不由本模块负责，也不由「整画布版号」负责。repository 的 revision CAS
// （UpsertCanvasProject 断言 revision 并自增）断言的版本号是同一把画布写锁内刚读到的值，
// 对更新型写入恒成立——它的作用是串行化与版本号分配，不是新鲜度判据（见
// canvas.CanvasOperationsRequest.BaseRevision 的说明）。真正挡住静默覆盖的是操作自带的
// 基线：字段级 Before / 对象级 Expected，粒度是字段而不是画布。
// 因此本模块只回答「模型这次的决策是否还成立」，放宽它的粒度不会产生静默覆盖。

// 读集投影的口径版本与读账本共用 cloudAgentReadFreshnessVersion（定义在
// cloud_agent_read_ledger.go，那里是本机制的口径权威）：两者是同一个问题的两面，
// 拆成两个版本只会制造第二个修改点。

// 连线敏感度三档。调用方必须显式声明：空值或未知档位一律报错，
// 因为「看起来没变」的假象会让真实改动被放过，这是本模块最危险的失败模式。
const (
	cloudAgentReadSetEdgeNone     = "none"
	cloudAgentReadSetEdgeIncident = "incident"
	cloudAgentReadSetEdgeAll      = "all"
)

// 全局结构敏感度。空串表示不依赖任何全局结构。
const (
	cloudAgentReadSetGlobalNone         = ""
	cloudAgentReadSetGlobalIDUniqueness = "id-uniqueness"
	cloudAgentReadSetGlobalSceneList    = "scene-list"
	cloudAgentReadSetGlobalLayoutAll    = "layout-all"
)

// cloudAgentReadSetSpec 是一次画布写入的读集规范：这次写入真正读了画布里的什么。
//
// 覆盖之外的改动（别的会话改别的节点、拖动或缩放节点、自动保存时间）不影响返回值；
// 覆盖之内的任何改动必然改变返回值。
type cloudAgentReadSetSpec struct {
	// TargetNodeIDs 是会被改写或删除的节点。它们必须存在于当前画布：
	// 缺失说明读取之后画布已被改动，直接判为过期，不回落成「未变化」。
	// 新建节点不属于这里——新建依赖的是 ID 唯一性，用 GlobalScope: id-uniqueness 表达。
	TargetNodeIDs []string
	// TargetFields 是每个目标节点**这次写入会覆盖的字段键**（注册表键，如 title / content）。
	//
	// 有值时对账按字段做：只有这些字段的值变了才判过期，节点内其他字段被别人改不算撞车
	// ——与落库层的粒度对齐（patch_node 的 Before 本来就是字段级）。缺省或某个节点没有条目
	// 时退回节点级投影，那是 media / layout 这类整节点改写该有的粒度。
	//
	// 必须完整：漏一个字段就等于让它绕过对账，所以由 cloudAgentApplyOpsReadSetSpec 直接按
	// patch 键原样填入，不允许手写或抽样。
	TargetFields map[string][]string
	// ReferenceNodeIDs 是只被读取、作为输入或校验依据的节点。
	// 允许不存在：存在与否本身就是这次决策依赖的事实，因此投影里带 exists。
	ReferenceNodeIDs []string
	// EdgeScope 是连线敏感度，取 none / incident / all，见上方常量。
	EdgeScope string
	// GlobalScope 是全局结构敏感度，取 "" / id-uniqueness / scene-list / layout-all。
	GlobalScope string
}

// cloudAgentReadSetHash 按读集规范投影画布并哈希。
//
// 它是纯函数：同一 spec 对同一文档必然返回同一结果，文档在 spec 覆盖之外变化
// 时返回值不变。spec 自身站不住（空读集、目标节点已不存在、投影失败）时返回
// 具体原因并拒绝，绝不静默回落到「当作未变化」或「当作全画布」。
func cloudAgentReadSetHash(doc map[string]any, spec cloudAgentReadSetSpec) (string, error) {
	targetIDs, referenceIDs, err := cloudAgentReadSetNormalize(spec)
	if err != nil {
		return "", err
	}
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		return "", err
	}
	targets := make([]any, 0, len(targetIDs))
	for _, id := range targetIDs {
		node := nodes[id]
		if node == nil {
			return "", creationConflict(fmt.Sprintf("读集目标节点 %s 已不在当前画布，可能被删除", id))
		}
		projection, err := cloudAgentReadSetTargetNode(node)
		if err != nil {
			return "", err
		}
		targets = append(targets, projection)
	}
	references := make([]any, 0, len(referenceIDs))
	for _, id := range referenceIDs {
		projection, err := cloudAgentReadSetReferenceNode(id, nodes[id])
		if err != nil {
			return "", err
		}
		references = append(references, projection)
	}
	endpoints := map[string]bool{}
	for _, id := range targetIDs {
		endpoints[id] = true
	}
	for _, id := range referenceIDs {
		endpoints[id] = true
	}
	edges := cloudAgentReadSetEdges(doc, spec.EdgeScope, endpoints)
	global, err := cloudAgentReadSetGlobal(doc, spec.GlobalScope, nodes)
	if err != nil {
		return "", err
	}
	// 规范本身进哈希：不同档位对同一文档必须给出不同哨兵，避免跨档碰撞。
	// 字段级声明也要进：同一个节点「按整节点比对」与「只比 title」是两个不同的判据，
	// 不进哈希就会让两种口径撞成同一个哨兵。
	targetSet := map[string]bool{}
	for _, id := range targetIDs {
		targetSet[id] = true
	}
	targetFields, err := cloudAgentReadSetTargetFields(spec.TargetFields, targetSet)
	if err != nil {
		return "", err
	}
	return creationHash(map[string]any{
		"version":    cloudAgentReadFreshnessVersion,
		"spec":       map[string]any{"edgeScope": spec.EdgeScope, "globalScope": spec.GlobalScope, "targets": targetIDs, "references": referenceIDs, "targetFields": targetFields},
		"targets":    targets,
		"references": references,
		"edges":      edges,
		"global":     global,
	}), nil
}

// cloudAgentReadSetNormalize 校验并归一化读集规范。规范由调用方声明，属于作者契约：
// 站不住就报具体原因并拒绝，不静默补默认值、不静默去重、不猜测档位。
func cloudAgentReadSetNormalize(spec cloudAgentReadSetSpec) ([]string, []string, error) {
	switch spec.EdgeScope {
	case cloudAgentReadSetEdgeNone, cloudAgentReadSetEdgeIncident, cloudAgentReadSetEdgeAll:
	default:
		return nil, nil, BadAuthRequest(fmt.Sprintf("读集 edgeScope=%q 无效；必须是 none、incident 或 all 之一，请在构造读集时显式声明本次写入对连线的依赖", spec.EdgeScope))
	}
	switch spec.GlobalScope {
	case cloudAgentReadSetGlobalNone, cloudAgentReadSetGlobalIDUniqueness, cloudAgentReadSetGlobalSceneList, cloudAgentReadSetGlobalLayoutAll:
	default:
		return nil, nil, BadAuthRequest(fmt.Sprintf("读集 globalScope=%q 无效；必须是空串、id-uniqueness、scene-list 或 layout-all 之一，请在构造读集时显式声明本次写入对全局结构的依赖", spec.GlobalScope))
	}
	targetIDs, _, err := cloudAgentReadSetIDs(spec.TargetNodeIDs, "targetNodeIds")
	if err != nil {
		return nil, nil, err
	}
	referenceIDs, references, err := cloudAgentReadSetIDs(spec.ReferenceNodeIDs, "referenceNodeIds")
	if err != nil {
		return nil, nil, err
	}
	for _, id := range targetIDs {
		if references[id] {
			return nil, nil, BadAuthRequest(fmt.Sprintf("节点 %s 同时出现在读集的 targetNodeIds 与 referenceNodeIds；两者投影口径不同（目标额外含占用状态），请只声明一处", id))
		}
	}
	targetSet := map[string]bool{}
	for _, id := range targetIDs {
		targetSet[id] = true
	}
	// 字段级对账只对本次改写的节点成立：给参考节点或全空列表声明都是作者错误，
	// 静默忽略会让调用方以为粒度已经收窄（实际仍在按整节点比对）。
	if _, err := cloudAgentReadSetTargetFields(spec.TargetFields, targetSet); err != nil {
		return nil, nil, err
	}
	// 空读集会放过一切画布改动，是最危险的默认值：宁可拒绝，也不给一个恒定的哨兵。
	if len(targetIDs) == 0 && len(referenceIDs) == 0 && spec.GlobalScope == cloudAgentReadSetGlobalNone && spec.EdgeScope != cloudAgentReadSetEdgeAll {
		return nil, nil, BadAuthRequest("读集为空：既没有目标/参考节点，也没有全局范围，连线范围也不是 all；空读集会放过一切画布改动，请显式声明本次写入依赖了什么（新建节点请用 globalScope=id-uniqueness）")
	}
	return targetIDs, referenceIDs, nil
}

// cloudAgentReadSetIDs 归一化节点 ID 列表：去空白、拒绝空值与重复，并排序保证
// 声明顺序不影响哨兵（顺序不是语义）。
// cloudAgentReadSetTargetFields 归一化「目标节点 → 本次写入覆盖的字段键」。
//
// 作者契约：只能给 targetNodeIds 里的节点声明（参考节点不被改写，声明它没有意义），
// 列表非空且无重复。归一化后按键排序，声明顺序不影响哨兵（顺序不是语义）。
func cloudAgentReadSetTargetFields(raw map[string][]string, targets map[string]bool) (map[string][]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string][]string, len(raw))
	ids := make([]string, 0, len(raw))
	for id := range raw {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if !targets[id] {
			return nil, BadAuthRequest(fmt.Sprintf("读集 targetFields 指定了节点 %s，但它不在 targetNodeIds 里；字段级对账只对本次改写的节点成立", id))
		}
		keys := make([]string, 0, len(raw[id]))
		seen := map[string]bool{}
		for _, key := range raw[id] {
			key = strings.TrimSpace(key)
			if key == "" {
				return nil, BadAuthRequest(fmt.Sprintf("读集 targetFields[%s] 含有空字段键；请只声明本次写入真正覆盖的字段", id))
			}
			if seen[key] {
				return nil, BadAuthRequest(fmt.Sprintf("读集 targetFields[%s] 含有重复字段 %s；请去重后重试", id, key))
			}
			seen[key] = true
			keys = append(keys, key)
		}
		if len(keys) == 0 {
			return nil, BadAuthRequest(fmt.Sprintf("读集 targetFields[%s] 为空；声明字段级对账就必须列出本次写入覆盖的全部字段", id))
		}
		sort.Strings(keys)
		out[id] = keys
	}
	return out, nil
}

func cloudAgentReadSetIDs(raw []string, field string) ([]string, map[string]bool, error) {
	set := map[string]bool{}
	ids := make([]string, 0, len(raw))
	for _, id := range raw {
		id = strings.TrimSpace(id)
		if id == "" {
			return nil, nil, BadAuthRequest(fmt.Sprintf("读集 %s 含有空节点 ID；请只传入画布上真实存在的节点 ID", field))
		}
		if set[id] {
			return nil, nil, BadAuthRequest(fmt.Sprintf("读集 %s 含有重复节点 ID %s；请去重后重试", field, id))
		}
		set[id] = true
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids, set, nil
}

// cloudAgentReadSetSkippedNodeKeys 是节点顶层被排除的键。
//
// position/width/height 是画布呈现态，createdAt/updatedAt 是自动保存账目：
// 别人挪动或缩放节点不该让本次写入失效。
// metadata 单独走生成/资源投影，因为元数据里混有同名的呈现态键，
// 由 contract.NodeGenerationProjection 过滤。
var cloudAgentReadSetSkippedNodeKeys = map[string]bool{
	"position": true, "width": true, "height": true, "createdAt": true, "updatedAt": true, "metadata": true,
}

// cloudAgentReadSetTargetNode 投影一个目标节点：呈现态之外的全部内容 + 占用状态 + 产出资源。
//
// 目标节点会被改写，因此内容侧是 fail-closed 的：未知字段一律进投影
// （contract.NodeGenerationProjection 把未知元数据收进 extensions），
// 只排除呈现态，保证「覆盖之内的任何改动必然改变返回值」。
func cloudAgentReadSetTargetNode(node map[string]any) (map[string]any, error) {
	id := stringValue(node["id"])
	metadata, _ := node["metadata"].(map[string]any)
	generation, err := contract.NodeGenerationProjection(metadata)
	if err != nil {
		return nil, BadAuthRequest(fmt.Sprintf("节点 %s 的生成依赖字段无效：%s；请修正该节点的生成参数后重新读取画布", id, err.Error()))
	}
	// 占用状态决定这次写入会不会覆盖别人的产出，与节点内容无关，
	// 生成投影不覆盖这几个键，所以单独投影。
	occupancy := map[string]any{}
	for _, key := range []string{"locked", "taskId", "generationTaskId", "agentDraftRunId", "status"} {
		occupancy[key] = metadata[key]
	}
	fields := map[string]any{}
	for key, value := range node {
		if cloudAgentReadSetSkippedNodeKeys[key] {
			continue
		}
		fields[key] = value
	}
	return map[string]any{
		"id":         id,
		"type":       stringValue(node["type"]),
		"locked":     node["locked"],
		"fields":     fields,
		"generation": generation,
		"resource":   cloudAgentReadSetResource(metadata),
		"occupancy":  occupancy,
	}, nil
}

// cloudAgentReadSetSurfaceFields 返回节点的作者可写面：Writable ∪ Editable。
//
// 与 capability.EditableSurfaceDigest、前端合并清单共用同一份派生集合：
// update_node 只能改 Writable，canvas_edit_text 只能改 Editable，两者都会覆盖对应字段，
// 按字段对账必须同时覆盖到两者。同名键只保留一份（两处声明共用同一个 Field 与 Path）。
func cloudAgentReadSetSurfaceFields(descriptor capability.Descriptor) capability.Fields {
	writable := descriptor.Fields.Writable()
	editable := descriptor.Fields.Editable()
	if len(editable) == 0 {
		return writable
	}
	fields := make(capability.Fields, len(writable)+len(editable))
	for key, field := range writable {
		fields[key] = field
	}
	for key, field := range editable {
		if _, exists := fields[key]; exists {
			continue
		}
		fields[key] = field
	}
	return fields
}

// cloudAgentReadSetFieldHash 投影一个**作者可写面字段**的当前值，算出一个独立指纹。
//
// 与 cloudAgentReadSetTargetNode 的关系：那边是「整个节点一个指纹」，这里把同一节点的写面字段
// 各自算一个。update_node 的 patch 键全部来自注册表可写面（未知键在 applyCloudAgentCanvasPlan 里
// 先被拒），所以「这次要覆盖的字段」总能找到对应指纹，按字段对账不会漏项。
//
// 读与写共用 Field.Value / Field.Path（含 Read 覆盖），它回答的正是「我要覆盖的那个值还是我
// 看到的那个吗」，对节点内其他字段、占用状态与产出资源的变化都不敏感——那些不是这次写入会
// 覆盖的东西，不该连坐。
func cloudAgentReadSetFieldHash(node map[string]any, key string) (string, bool) {
	descriptor, ok := cloudAgentNodeCapabilityForNode(node)
	if !ok {
		return "", false
	}
	field, declared := cloudAgentReadSetSurfaceFields(descriptor)[key]
	if !declared {
		return "", false
	}
	return cloudAgentReadSetFieldValueHash(field, node), true
}

// cloudAgentReadSetTargetFieldHashes 记下一个节点**作者可写面**各字段的指纹，供按字段对账。
//
// 只记写面：update_node / canvas_edit_text 只能改这些键，所以「这次要写的字段」必然在这里
// 有指纹，按字段对账不会漏项；记全量字段只是为改不了的字段付读取成本。
func cloudAgentReadSetTargetFieldHashes(node map[string]any) map[string]string {
	descriptor, ok := cloudAgentNodeCapabilityForNode(node)
	if !ok {
		return nil
	}
	fields := cloudAgentReadSetSurfaceFields(descriptor)
	if len(fields) == 0 {
		return nil
	}
	hashes := make(map[string]string, len(fields))
	for key, field := range fields {
		hashes[key] = cloudAgentReadSetFieldValueHash(field, node)
	}
	return hashes
}

// cloudAgentReadSetFieldValueHash 是字段指纹的唯一算法：值 + 存在性 + Path。
//
// Path 进哈希是为了让「同一个键换了落点」也算变化（注册表部署间漂移时不会误判为未变）；
// 存在性单独记，因为「字段还没写过」与「写成了空串」对覆盖判定是两件事。
func cloudAgentReadSetFieldValueHash(field capability.Field, node map[string]any) string {
	value, exists := field.Value(node)
	return creationHash(map[string]any{"path": field.Path, "exists": exists, "value": value})
}

// cloudAgentReadSetReferenceNode 投影一个参考节点：id/存在性/类型 + 生成输入 + 资源投影。
//
// 与目标的有意差异：参考节点不被改写，因此不读**节点顶层**的占用/呈现字段（locked、position 等）——
// 别人在端点节点上打占用标记或挪位置不该让本次连线失败。占用与资源可用性另有
// admission 阶段的引用校验（cloudAgentReference / outputReference）负责；节点标题也不影响
// 「它被当作输入」这件事。
//
// 注意 metadata 一侧是 fail-closed 的：NodeGenerationProjection 把未注册的 metadata 键收进
// extensions，所以 metadata 里的 taskId / status 等**仍会**改变参考指纹。这是有意的取舍——
// metadata 混着正文与生成参数，漏看一次内容变化会让本次写入基于过期的输入；
// 要真正忽略 metadata 侧占用，得先在投影层显式剔除这些键（尚未做，见盘点文档 §9）。
func cloudAgentReadSetReferenceNode(id string, node map[string]any) (map[string]any, error) {
	binding := map[string]any{"id": id, "exists": node != nil}
	if node == nil {
		return binding, nil
	}
	metadata, _ := node["metadata"].(map[string]any)
	generation, err := contract.NodeGenerationProjection(metadata)
	if err != nil {
		return nil, BadAuthRequest(fmt.Sprintf("参考节点 %s 的生成依赖字段无效：%s；请修正该节点的生成参数后重新读取画布", id, err.Error()))
	}
	binding["type"] = stringValue(node["type"])
	binding["generation"] = generation
	binding["resource"] = cloudAgentReadSetResource(metadata)
	return binding, nil
}

// cloudAgentReadSetResource 是资源白名单投影：引用的资源换了（新的 storageKey /
// assetId / etag / 尺寸 / 时长 / 角色资产版本）必须让本次写入失效，
// 而节点上其它业务字段的改动是对方自己的事。
//
// 白名单沿用 cloudAgentMediaDependencyHash.resourceProjection 的口径：
// width/height/durationMs 在媒体元数据里是产出物的固有尺寸与时长，不是画布呈现尺寸
// （画布呈现尺寸在节点顶层，已被排除）。
func cloudAgentReadSetResource(metadata map[string]any) map[string]any {
	resource := map[string]any{}
	for _, key := range []string{"storageKey", "assetId", "resourceId", "generationTaskId", "outputReference", "status", "mimeType", "naturalWidth", "naturalHeight", "width", "height", "durationMs", "etag", "characterAssetId", "characterVersionId", "characterVersionPolicy"} {
		if value, exists := metadata[key]; exists {
			resource[key] = value
		}
	}
	return resource
}

// cloudAgentReadSetEdgeRows 抽取全量连线拓扑行（未过滤、未排序）。
//
// 读账本按它记录「读取时的连线视图」，写入时再用 cloudAgentReadSetEdgesFromRows 按本次
// 操作的端点过滤——「哪些连线算相关」取决于这次写什么，读取时还不知道，所以账本只能记全量。
// 两侧共用同一份抽取口径，不会出现记录与比对各取一套字段。
//
// 行只有一类来源：节点字段投影。端点 + 产出它的字段（referenceNodeIds / 帧字段 / 文本族）
// 就是一条事实，同一对端点换字段是不同事实。带 handle 的结构边没有字段归属，随 Q-07
// 一起退役；这里不扫描文档里的任何存量边，读取面也就没有第二份拓扑。
func cloudAgentReadSetEdgeRows(doc map[string]any) []map[string]any {
	nodes := creationMaps(doc["nodes"])
	rows := make([]map[string]any, 0, len(nodes))
	for _, edge := range relation.ProjectConsumedWith(canvasCapabilityRegistry, nodes) {
		rows = append(rows, map[string]any{
			"source":     "field",
			"fromNodeId": edge.FromNodeID,
			"toNodeId":   edge.ToNodeID,
			"field":      edge.Field,
		})
	}
	return rows
}

// cloudAgentReadSetEdgesFromRows 按连线敏感度过滤并排序拓扑行。
//
// 只取拓扑身份（来源类别、两端、字段 / handle），不取连线 id：writer 重建连线时会
// 重新生成 id，取 id 会把「语义未变」的重写误判为改动。结果排序保证与画布上的连线
// 顺序无关。
func cloudAgentReadSetEdgesFromRows(rows []map[string]any, scope string, endpoints map[string]bool) []any {
	if scope == cloudAgentReadSetEdgeNone {
		return []any{}
	}
	filtered := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if scope == cloudAgentReadSetEdgeIncident {
			// incident 是双向的：入边决定「什么喂给我」，出边决定「我的产出被谁接着」，
			// 两端任一落在读集端点上，它的变化都可能改变本次决策。
			if !endpoints[stringValue(row["fromNodeId"])] && !endpoints[stringValue(row["toNodeId"])] {
				continue
			}
		}
		filtered = append(filtered, row)
	}
	sort.Slice(filtered, func(i, j int) bool {
		for _, field := range []string{"fromNodeId", "toNodeId", "field", "source"} {
			left, right := stringValue(filtered[i][field]), stringValue(filtered[j][field])
			if left != right {
				return left < right
			}
		}
		return false
	})
	edges := make([]any, 0, len(filtered))
	for _, row := range filtered {
		edges = append(edges, row)
	}
	return edges
}

// cloudAgentReadSetEdges 按读集规范投影连线（= 抽行 + 按档位过滤）。
func cloudAgentReadSetEdges(doc map[string]any, scope string, endpoints map[string]bool) []any {
	return cloudAgentReadSetEdgesFromRows(cloudAgentReadSetEdgeRows(doc), scope, endpoints)
}

// cloudAgentReadSetTargetHash / cloudAgentReadSetReferenceHash 是单个节点的读投影指纹。
//
// 读账本用它记录「模型读取时看到的节点」，写入时用同一个函数重算当前值再比对：
// 记录端与比对端共用同一个投影函数，不会出现两边各算一套导致恒定不等。
func cloudAgentReadSetTargetHash(node map[string]any) (string, error) {
	projection, err := cloudAgentReadSetTargetNode(node)
	if err != nil {
		return "", err
	}
	return creationHash(projection), nil
}

func cloudAgentReadSetReferenceHash(id string, node map[string]any) (string, error) {
	projection, err := cloudAgentReadSetReferenceNode(id, node)
	if err != nil {
		return "", err
	}
	return creationHash(projection), nil
}

// cloudAgentReadSetGlobal 投影全局结构。每一档只投影该档真正要守卫的东西：
//
//   - id-uniqueness：节点 ID 集合。新建节点依赖「这个 ID 还空着」，与节点内容无关。
//   - scene-list：预演场景目录的标识集合。新建场景依赖「这个 sceneId 没被占用」与容量。
//   - layout-all：全画布节点的位置与尺寸。整版排版工具读的就是这个，别的都不看。
func cloudAgentReadSetGlobal(doc map[string]any, scope string, nodes map[string]map[string]any) (any, error) {
	switch scope {
	case cloudAgentReadSetGlobalNone:
		return nil, nil
	case cloudAgentReadSetGlobalIDUniqueness:
		ids := make([]string, 0, len(nodes))
		for id := range nodes {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		return map[string]any{"nodeIds": ids}, nil
	case cloudAgentReadSetGlobalSceneList:
		ids := []string{}
		for _, scene := range creationMaps(doc["previsScenes"]) {
			if id := stringValue(scene["id"]); id != "" {
				ids = append(ids, id)
			}
		}
		sort.Strings(ids)
		return map[string]any{"sceneIds": ids}, nil
	case cloudAgentReadSetGlobalLayoutAll:
		// 整版排版读的是「每个节点的位置与尺寸，以及它是否参与排版」。后者由类型
		// （是否落在支持的泳道内）、锁定与容器归属共同决定（canvas_node_rank 的
		// 可整理判定）。只投影位置与尺寸会让「期间有人锁了一个节点、或把它收进容器」
		// 被当成没变化，而选中集合变了、排版结果就变了。
		items := make([]any, 0, len(nodes))
		for id, node := range nodes {
			metadata, _ := node["metadata"].(map[string]any)
			items = append(items, map[string]any{
				"id":       id,
				"type":     stringValue(node["type"]),
				"position": node["position"],
				"width":    node["width"],
				"height":   node["height"],
				"locked":   metadata["locked"],
				"parentId": stringValue(node["parentId"]),
			})
		}
		sort.Slice(items, func(i, j int) bool {
			return items[i].(map[string]any)["id"].(string) < items[j].(map[string]any)["id"].(string)
		})
		return map[string]any{"layout": items}, nil
	default:
		// cloudAgentReadSetNormalize 已经拒绝未知档位，这里只防止新增档位时漏实现。
		return nil, BadAuthRequest(fmt.Sprintf("读集 globalScope=%q 没有实现投影；请补充投影或改用已支持的档位", scope))
	}
}

// cloudAgentReadSetGlobalScopes 是读取时要一并记账的全部全局档位。
//
// 账本必须把每一档都记下来，而不是只记「当前关心的那一档」：这次写入依赖哪一档由写入时的
// 操作决定，读取时还不知道。三档投影都只是对小对象的遍历，代价与既有的逐节点记账同阶。
var cloudAgentReadSetGlobalScopes = []string{
	cloudAgentReadSetGlobalIDUniqueness,
	cloudAgentReadSetGlobalSceneList,
	cloudAgentReadSetGlobalLayoutAll,
}

// cloudAgentReadSetGlobalHash 投影并哈希一个全局档位。记账端与比对端共用它，
// 不会出现两边各算一套导致恒定不等。
func cloudAgentReadSetGlobalHash(doc map[string]any, scope string, nodes map[string]map[string]any) (string, error) {
	projection, err := cloudAgentReadSetGlobal(doc, scope, nodes)
	if err != nil {
		return "", err
	}
	return creationHash(projection), nil
}
