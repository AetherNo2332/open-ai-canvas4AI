package app

import (
	"fmt"
	"strings"
)

// 本文件是读账本（L1 新鲜度判据的权威来源）：服务端记录「本 run 读取画布时看到了什么」，
// 写入时用本次操作推导读集再与账本对账。
//
// 它不是什么（「账本」这个词已经误导过一次，分类见 request-logs/2026-11-08/
// canvas-versioning-taxonomy.md 的 B1）：
//   - 不是审计日志：只记「我看到了什么」，不记「谁改了什么」——后者是
//     cloud_agent_canvas_mutations（步骤留痕），两者答题互补、无调用关系；
//   - 不是 git、不可扩展成 git：不存内容、不存历史、无父子、无分叉、不合并；
//   - 不留历史：随 run 的 StateJSON 存亡，run 结束即无意义；
//   - 不跨会话：另一个会话看不到这份账本。
//
// 与画布版本机制（快照 / 租约 / 幂等回执 / revision CAS）的唯一接触点是「读时记下
// revision、写时比对」这一个数字，本文件不读也不写其中任何一张表。
//
// 为什么新鲜度令牌不能由模型计算或携带：
//   - 读集哈希 = f(文档, operations)，模型必须先定下 operations 才知道该传什么哈希，
//     而它生成 operations 时手上只有上一次读到的内容 —— 循环依赖，它无从计算。
//   - 把「读取时的版本号」放进读响应让模型回传同样不成立：模型无法验证自己复制得对不对，
//     而判据的失真方向恰好是静默放行（复制错 = 不相等 = 保守拒绝，看似安全；
//     但一旦有人为了「别老误报」而放宽比对，立刻变成静默放行）。判定权威必须只有一个。
//
// 所以权威固定在服务端：读取时记账（revision + 各节点读投影指纹 + 连线拓扑 + 各全局档位指纹），
// 写入时对账。模型只做两件事——读，然后写。
//
// 边界（有意留白，不是遗漏）：账本回答的是「模型读到的版本是否还成立」，不是
// 「模型是否把要改的节点读全了」。后者（读完整性）不做，因为分页、目录读取、focus 邻居
// 都会返回部分字段，「读全了没有」没有可判定的定义；要改的节点内容确实变了才是这个模块
// 负责的失效条件。
//
// 并发安全由落库层的操作基线负责（字段级 Before / 对象级 Expected），本模块只做语义哨兵：
// 放宽它不会产生静默覆盖。revision CAS 不是这一环——它断言的版本号在同一把写锁内刚读到，
// 对更新型写入恒成立（见 canvas.CanvasOperationsRequest.BaseRevision）。

// cloudAgentReadFreshnessVersion 是"读新鲜度"机制的单一口径版本：读账本格式（落库）与
// 读集投影（进哈希，见 cloud_agent_read_set.go）共用它。口径变更只递增这一处，走 fresh
// cutover——整体切换并让已发出的哨兵与账本自然失效，不为旧口径保留读取分支。
//
// 历史：读集投影与读账本曾各持一个版本号（cloudAgentReadSetVersion=1 /
// cloudAgentReadLedgerVersion=2）。两者回答的是同一个问题（"模型读到的版本是否还成立"），
// 拆成两个版本只会制造第二个修改点，故合并。
//
// v3：合并读集投影版本与账本版本；投影口径沿用 v2 的 Globals（全局档位指纹）与
// 扩到"是否参与排版"的 layout-all 判定输入。
//
// v4：目标节点增加**写面字段级**指纹（TargetFields）。v3 及以前只有节点级指纹，
// 「同一节点的两个不同字段被两个会话各改一个」会被判成撞车——而落库层的判据本来就是
// 字段级（patch_node 的 Before），账本比它粗一档。v4 让账本与写入粒度对齐：
// update_node 只比这次 patch 覆盖的字段，media 等整节点改写仍按节点比对。
//
// v6：连线行改为「字段来源 + 端点 + handle」。旧行键 fromPort/toPort/role 在本仓已无
// 写入者，同一对端点换 handle 会塌成一行；字段声明新增成员也必须可见（F4 之后
// connections 不再持久化）。行格式变了，旧账本整份失效，走 fresh cutover。
//
// v5：记账迁到类 bash 读面（`cat` / `head` / `tail`）。v4 只有一个记账入口
// （canvas_get_state 的整份快照），读面换成命令之后，「读过画布」的判断必须跟着读面走，
// 否则模型用 cat 读了正文、写入却被告知「还没读过画布」。v5 的规则：
//   - cat / head / tail 记**它真正完整交付的那些节点级字段**，行范围与输出截断都算在内；
//     半截字段一律不记——多记一条就是静默放行。记账口径跟着呈现形态走：JSON 结构视图
//     （cat -j / 非正文位节点的裸 cat）按 canvasShellDeliveredKeys 的字段块算；正文形态
//     （正文位节点裸 cat 吐 content）按 canvasShellValueDeliveredKeys 的字段值行算——两者
//     都产出「content」这个写面键，所以呈现换成正文不会让字段级 CAS 失去指纹；
//   - 这类账本一律 Partial：它没有覆盖整张画布，不能走「revision 相等即全部成立」的快路径；
//   - ls / grep / wc / find 不记账：目录与命中片段不交付字段内容；
//   - 整份快照（canvas_get_state）仍是唯一能推进 Revision 的入口。
const cloudAgentReadFreshnessVersion = 6

// cloudAgentCanvasReadLedger 是一次画布读取的账本。
type cloudAgentCanvasReadLedger struct {
	Version int64 `json:"version"`
	// Revision 是记账时的画布版本号：两者相等即画布一个字节都没动，可直接放行。
	//
	// 它的含义是「**所有**档位都来自这一版」，因此只有整份快照读取（canvas_get_state）
	// 才推进它；局部记账（见 cloudAgentReadLedgerMergeSceneList）只刷新自己交付的那一档，
	// 不碰这个字段。
	Revision int64 `json:"revision"`
	// Partial 表示这份账本只覆盖部分档位——它是从一次「不返回整张画布」的读取建立的
	// （目前只有 previs_scene_read 的目录分支）。这类账本不能走 Revision 快路径：
	// 快路径的结论是「所以所有档位都成立」，而它恰恰没有记录全部档位。
	//
	// 零值为 false，与本次改动之前落库的账本（全部是整份快照）一致，无需迁移。
	Partial bool `json:"partial,omitempty"`
	// Targets / References 是各节点按读集口径算出的投影指纹（nodeID -> 指纹）。
	// 两种口径分开记，因为它们回答的问题不同：目标投影额外含占用状态（这次写入会不会
	// 覆盖别人的产出），参考投影只看「它还被当作输入」这件事。合成一个口径会让
	// 「别人在端点节点上提交了一次生成」把不相关的连线也判成过期。
	//
	// 值可能是空串：表示该节点在记账时投影就失败了。对账时按「无法确认版本」拒绝，
	// 只影响真正依赖这个坏节点的写入，不会因为画布上存在一个坏节点就让所有写入都被拒。
	Targets map[string]string `json:"targets,omitempty"`
	// TargetFields 是目标节点**写面字段**的独立指纹（nodeID -> 字段键 -> 指纹，见
	// cloudAgentReadSetFieldHash）。两种粒度并存，选哪种由写入形态决定：
	// update_node 只覆盖 patch 点名的字段，按字段比对；media / 排版这类整节点改写没有
	// 「只动哪几个字段」可言，仍按节点比对。
	//
	// 只记写面字段：那是 update_node 唯一能改的面，记全量字段等于为改不了的字段付读取成本。
	TargetFields map[string]map[string]string `json:"targetFields,omitempty"`

	References map[string]string `json:"references,omitempty"`
	// Edges 是记账时的全量连线拓扑（未过滤）。「哪些连线算相关」取决于这次写什么，
	// 读取时还不知道，所以只能记全量，写入时按本次操作的端点过滤后再比。
	Edges []map[string]any `json:"edges,omitempty"`
	// Globals 是各全局档位在记账时的投影指纹（档位 -> 指纹）。整版排版（layout-all）
	// 与新建预演场景（scene-list）依赖的是画布级结构视图，没有「目标/参考节点」可言，
	// 只能按整档指纹比对。仍然全记而不是按需记：这次写入依赖哪一档由写入时的操作决定。
	Globals map[string]string `json:"globals,omitempty"`
}

// cloudAgentReadLedgerCapture 在读取画布时就地记账。
//
// 它刻意不返回 error：记账是读取的附带动作，账本建立不起来时只让后续写入按「没读过」拒绝
// （fail-closed），绝不让一次成功的读取因为记账问题而失败——那样会让用户的画布变成
// Agent 读不了的状态。
func cloudAgentReadLedgerCapture(doc map[string]any, revision int64) *cloudAgentCanvasReadLedger {
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		return nil
	}
	ledger := &cloudAgentCanvasReadLedger{
		Version:      cloudAgentReadFreshnessVersion,
		Revision:     revision,
		Targets:      make(map[string]string, len(nodes)),
		TargetFields: make(map[string]map[string]string, len(nodes)),
		References:   make(map[string]string, len(nodes)),
	}
	for id, node := range nodes {
		ledger.Targets[id], _ = cloudAgentReadSetTargetHash(node)
		ledger.TargetFields[id] = cloudAgentReadSetTargetFieldHashes(node)
		ledger.References[id], _ = cloudAgentReadSetReferenceHash(id, node)
	}
	ledger.Edges = cloudAgentReadSetEdgeRows(doc)
	ledger.Globals = make(map[string]string, len(cloudAgentReadSetGlobalScopes))
	for _, scope := range cloudAgentReadSetGlobalScopes {
		ledger.Globals[scope], _ = cloudAgentReadSetGlobalHash(doc, scope, nodes)
	}
	return ledger
}

// cloudAgentReadLedgerMergeSceneList 把「预演场景目录」这一档并入账本。
//
// 为什么需要单独一个记账入口：doc.previsScenes 是节点图之外的第二套数据面，
// canvas_get_state 一个字节都不返回它，唯一能返回它的是 previs_scene_read 的目录分支。
// 而 previs_scene_create 校验的正是 scene-list 档位——若不在这里记账，模型「只读了目录
// 就建场景」会被判成没读过画布。
//
// 为什么是合并而不是整份快照：整份替换会把节点指纹一并刷新到此刻，而模型这次并没有
// 重看节点——账本会比模型的认知更新，写入时静默放行基于过期节点内容的决策。
// 记账的唯一原则是「只记这次读取真正交付的那部分」。
//
// 已有的整份账本保持 Revision 不变：它代表节点指纹们来自哪一版，不能被一次局部读取推进。
// 新建的局部账本带 Revision=本次读取版本但标记 Partial，让快路径失效、逐档比对照常工作。
func cloudAgentReadLedgerMergeSceneList(ledger *cloudAgentCanvasReadLedger, doc map[string]any, revision int64) *cloudAgentCanvasReadLedger {
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		// 文档结构坏到连节点都抽不出来时，保留原账本（可能是 nil）：后续写入按
		// 「没读过」拒绝，与 cloudAgentReadLedgerCapture 的 fail-closed 口径一致。
		return ledger
	}
	hash, err := cloudAgentReadSetGlobalHash(doc, cloudAgentReadSetGlobalSceneList, nodes)
	if err != nil {
		return ledger
	}
	if ledger == nil {
		ledger = &cloudAgentCanvasReadLedger{
			Version:  cloudAgentReadFreshnessVersion,
			Revision: revision,
			Partial:  true,
		}
	}
	if ledger.Globals == nil {
		ledger.Globals = map[string]string{}
	}
	ledger.Globals[cloudAgentReadSetGlobalSceneList] = hash
	return ledger
}

// cloudAgentReadLedgerRecordFields 由类 bash 读面记账：这次读取完整交付了某节点的这些字段。
//
// 与 cloudAgentReadLedgerCapture 的分工是「整份」与「局部」：capture 只在整份快照读取时用，
// 会一并记下连线拓扑与全部全局档位并推进 Revision；本函数只记一份节点字段指纹，产出的
// 账本恒为 Partial——它没有覆盖整张画布，不能声称「Revision 相等就全部成立」。
//
// keys 由读面按**实际交付范围**给出（行范围 + 输出截断都算在内，见 canvasShellDeliveredKeys）。
// 这里的职责边界是：只按 keys 取指纹，绝不自行扩大范围——扩大 = 声称模型看过它没看过的内容，
// 而该机制的失真方向恰好是静默放行。
//
// 合并规则（三条，都为了不制造「账本比模型认知更新」）：
//   - 没有账本、或账本格式是旧口径 → 新建一份 Partial 账本（旧口径本来就会被对账拒绝）；
//   - 已有账本的 Revision 与本次读取不同 → 标记 Partial：这份账本里有些事实来自更早的版本，
//     整份快路径不再成立，逐档比对照常工作；
//   - 只覆盖被读取的那个节点的那些字段，其它节点、连线、全局档位一律不动。
func cloudAgentReadLedgerRecordFields(ledger *cloudAgentCanvasReadLedger, node map[string]any, revision int64, keys []string) *cloudAgentCanvasReadLedger {
	if len(keys) == 0 || node == nil {
		return ledger
	}
	if strings.TrimSpace(stringValue(node["id"])) == "" {
		return ledger
	}
	hashes := cloudAgentReadSetTargetFieldHashes(node)
	if len(hashes) == 0 {
		// 类型未注册能力或没有写面：无从算指纹，按「没读过」处理（fail-closed）。
		return ledger
	}
	if ledger == nil || ledger.Version != cloudAgentReadFreshnessVersion {
		ledger = &cloudAgentCanvasReadLedger{
			Version:  cloudAgentReadFreshnessVersion,
			Revision: revision,
			Partial:  true,
		}
	}
	if ledger.Revision != revision {
		ledger.Partial = true
	}
	if ledger.TargetFields == nil {
		ledger.TargetFields = map[string]map[string]string{}
	}
	id := strings.TrimSpace(stringValue(node["id"]))
	recorded := ledger.TargetFields[id]
	if recorded == nil {
		recorded = map[string]string{}
		ledger.TargetFields[id] = recorded
	}
	for _, key := range keys {
		if hash, ok := hashes[key]; ok {
			recorded[key] = hash
		}
	}
	return ledger
}

// cloudAgentReadLedgerVerifyCanvasOps 用账本核对一批画布操作依据的版本是否还成立。
//
// 返回 nil 表示可以写入；否则返回带具体差异的参数错误（模型据此自愈，不必盲目整份重读）。
func cloudAgentReadLedgerVerifyCanvasOps(ledger *cloudAgentCanvasReadLedger, doc map[string]any, revision int64, ops []agentCanvasOp) error {
	// 不依赖读到的内容的批次不查账本，也不要求先读过画布：纯 add_node / connect_nodes 的
	// 全部约束（ID 是否空闲、端点是否存在且可连、是否重复）都由 applyCloudAgentCanvasPlan
	// 基于当前画布就地校验。判据与「同轮推进」共用同一个谓词（cloudAgentCanvasOpsStalenessTolerant），
	// 两者不会各自漂移：能被推进的批次，就是这里不查账本的批次。
	if cloudAgentCanvasOpsStalenessTolerant(ops) {
		return nil
	}
	return cloudAgentReadLedgerVerifySpec(ledger, doc, revision, cloudAgentApplyOpsReadSetSpec(ops), "ops")
}

// cloudAgentReadLedgerVerifySpec 用账本核对一份显式读集规范。
//
// 返回 nil 表示可以写入；否则返回带具体差异的参数错误（模型据此自愈，不必盲目整份重读）。
//
// field 是模型可见的参数名，用来指出「哪个入参是错的」：canvas_apply_ops 传 "ops"；
// 已去掉版本参数的写工具传空串——它们的更正动作是「重新读取画布」，不对应任何入参，
// 硬指一个字段只会把模型引向一个并不存在的参数。
func cloudAgentReadLedgerVerifySpec(ledger *cloudAgentCanvasReadLedger, doc map[string]any, revision int64, spec cloudAgentReadSetSpec, field string) error {
	// 兜底：读集为空（理论上只有未知操作类型会落在这里）。没有可对账的内容，交给
	// applyCloudAgentCanvasPlan 报出真实的「不支持的画布写操作」。
	if len(spec.TargetNodeIDs) == 0 && len(spec.ReferenceNodeIDs) == 0 && spec.EdgeScope == cloudAgentReadSetEdgeNone && spec.GlobalScope == cloudAgentReadSetGlobalNone {
		return nil
	}
	// 到这里说明本次写入依赖读到的内容：必须先读过画布，否则无从对账（fail-closed）。
	if ledger == nil || ledger.Version == 0 {
		return cloudAgentStaleReadError(field, "本会话还没有读取过画布，无法确认这次修改依据的是哪一版；"+cloudAgentReadSetReadAction(spec))
	}
	if ledger.Version != cloudAgentReadFreshnessVersion {
		return cloudAgentStaleReadError(field, "画布读取记录的格式已更新，这次修改无法与读取时对账；"+cloudAgentReadSetReadAction(spec))
	}
	// 快路径：版本号相等说明画布自读取以来一个字节都没变（每次成功写入都会推进 revision），
	// 账本视图必然与当前一致，无需逐节点比对。
	//
	// 它只在整份快照账本上成立：局部账本（Partial）没有记录所有档位，
	// 「revision 没变」推不出「本次写入依赖的那些没记录的东西也没变」。
	if !ledger.Partial && ledger.Revision == revision {
		return nil
	}
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		return err
	}
	// 目标节点：patch 是照着读到的内容写的，必须与读取时一致（呈现态已由投影排除，
	// 别人挪动位置不会连坐）。节点不存在时按「读取之后被删除」拒绝，不回落成「未变化」。
	//
	// 粒度跟着写入形态走：声明了 TargetFields 的节点只比这次 patch 覆盖的字段——同一节点上
	// 别的字段被别人改，不会覆盖掉任何东西，判成撞车只会让模型白重读一遍；没声明的
	// （media / 排版这类整节点改写）仍比整节点指纹。
	for _, id := range spec.TargetNodeIDs {
		node := nodes[id]
		if node == nil {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 在你读取之后被删除，本次未写入", id))
		}
		if keys := spec.TargetFields[id]; len(keys) > 0 {
			if err := cloudAgentReadLedgerVerifyTargetFields(ledger, node, id, keys, field); err != nil {
				return err
			}
			continue
		}
		recorded, seen := ledger.Targets[id]
		if !seen {
			return cloudAgentStaleReadError(field, fmt.Sprintf("本次要修改的节点 %s 不在你读取画布的范围内", id))
		}
		if recorded == "" {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的生成参数在读取时就已经无效，无法确认版本", id))
		}
		current, err := cloudAgentReadSetTargetHash(node)
		if err != nil {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的生成参数无效，无法确认版本：%s", id, err.Error()))
		}
		if current != recorded {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的内容在你读取之后被修改过，本次未写入", id))
		}
	}
	// 参考节点（连线端点）：只依赖「它存在、类型没变、生成输入与产出资源没换」，
	// 不投影节点级占用/呈现标记（如顶层 locked、position）——别人在端点节点上打标记或
	// 挪动位置，不该让本次连线失败。
	for _, id := range spec.ReferenceNodeIDs {
		recorded, seen := ledger.References[id]
		current := nodes[id]
		if !seen {
			// 读取时不存在。现在仍不存在说明「它不存在」这个事实没变——同一批 add_node
			// 新建出来的端点正落在这里（连到本批刚创建的节点，不能因为账本里没有它就拒绝）。
			if current == nil {
				continue
			}
			return cloudAgentStaleReadError(field, fmt.Sprintf("连线端点 %s 在你读取画布之后才出现，本次未写入", id))
		}
		if recorded == "" {
			return cloudAgentStaleReadError(field, fmt.Sprintf("连线端点 %s 的生成参数在读取时就已经无效，无法确认版本", id))
		}
		currentHash, err := cloudAgentReadSetReferenceHash(id, current)
		if err != nil {
			return cloudAgentStaleReadError(field, fmt.Sprintf("连线端点 %s 的生成参数无效，无法确认版本：%s", id, err.Error()))
		}
		if currentHash != recorded {
			return cloudAgentStaleReadError(field, fmt.Sprintf("连线端点 %s 在你读取之后发生了变化，本次未写入", id))
		}
	}
	// 端点上的连线拓扑：入边决定「什么喂给我」，出边决定「我的产出被谁接着」。
	endpoints := map[string]bool{}
	for _, id := range spec.TargetNodeIDs {
		endpoints[id] = true
	}
	for _, id := range spec.ReferenceNodeIDs {
		endpoints[id] = true
	}
	if spec.EdgeScope != cloudAgentReadSetEdgeNone {
		recorded := cloudAgentReadSetEdgesFromRows(ledger.Edges, spec.EdgeScope, endpoints)
		if creationHash(recorded) != creationHash(cloudAgentReadSetEdges(doc, spec.EdgeScope, endpoints)) {
			return cloudAgentStaleReadError(field, "与本批操作端点相关的连线在你读取之后发生了变化，本次未写入")
		}
	}
	// 全局档位：整版排版（layout-all）与预演场景目录（scene-list）没有「目标/参考节点」，
	// 依赖的是画布级结构视图，只能拿记账时的整档指纹比对。
	if spec.GlobalScope != cloudAgentReadSetGlobalNone {
		label := cloudAgentReadSetGlobalLabel(spec.GlobalScope)
		recorded, seen := ledger.Globals[spec.GlobalScope]
		if !seen || recorded == "" {
			return cloudAgentStaleReadError(field, fmt.Sprintf("这次读取没有记录%s，无法确认本次修改依据的版本；%s", label, cloudAgentReadSetReadAction(spec)))
		}
		current, err := cloudAgentReadSetGlobalHash(doc, spec.GlobalScope, nodes)
		if err != nil {
			return cloudAgentStaleReadError(field, fmt.Sprintf("%s无法确认版本：%s", label, err.Error()))
		}
		if current != recorded {
			return cloudAgentStaleReadError(field, cloudAgentReadSetGlobalChangedMessage(spec.GlobalScope))
		}
	}
	// 新建节点的 ID 不在这里查：账本记的是「节点在读取时存不存在」，而 ID 真正被占用的
	// 判据是当前画布本身（applyCloudAgentCanvasPlan 的「新增节点ID重复」），拿读取时的
	// 存在性去卡只会把「别的会话建了同名 ID 又删掉」这类无关注销成假冲突。
	return nil
}

// cloudAgentReadLedgerVerifyTargetFields 按字段对账：只比这次写入会覆盖的那几个字段。
//
// 三条 fail-closed 底线，都不允许松成「当作没变」：
//   - 账本里没有该节点的字段指纹（格式前的旧账本，或记账时该字段还不在写面）→ 拒绝；
//   - 字段键已不在当前注册表写面（声明漂移）→ 拒绝；
//   - 指纹不等 → 报出**是哪个字段**变了，模型据此只重读该节点，不必整份重读。
func cloudAgentReadLedgerVerifyTargetFields(ledger *cloudAgentCanvasReadLedger, node map[string]any, nodeID string, keys []string, field string) error {
	recorded := ledger.TargetFields[nodeID]
	for _, key := range keys {
		snapshot, seen := recorded[key]
		if !seen || snapshot == "" {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的字段 %s 在读取时没有记录版本，无法确认本次修改依据的内容", nodeID, key))
		}
		current, declared := cloudAgentReadSetFieldHash(node, key)
		if !declared {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的字段 %s 已不在当前字段声明里，无法确认版本", nodeID, key))
		}
		if current != snapshot {
			return cloudAgentStaleReadError(field, fmt.Sprintf("节点 %s 的字段 %s 在你读取之后被其他写入修改过，本次未写入", nodeID, key))
		}
	}
	return nil
}

// cloudAgentStaleReadError 构造「依据的版本已不成立」的参数错误。
//
// 仍归到 Issue=stale_snapshot：前端按 errorClass 渲染、模型按可自愈处理都依赖这个标记，
// 变化的是文案从「被修改过」变成具体指出哪部分变了。field 由调用方给出：有入参可指的
// 工具（canvas_apply_ops）写参数名，已经不需要版本参数的工具传空串。
func cloudAgentStaleReadError(field, message string) error {
	return &cloudAgentFieldArgumentError{
		error: &cloudAgentArgumentError{creationConflict(message)},
		Field: field,
		Issue: "stale_snapshot",
	}
}

// cloudAgentReadSetReadAction 给出「要让这份读集站得住，模型该先调哪个读工具」。
//
// 场景目录不由 canvas_get_state 交付（它只返回节点图），整版排版读的是画布布局，
// 其余读集都靠逐节点精读。指错工具会让模型白跑一趟：读取本身不便宜，
// 而失败文案是它自愈的唯一依据。
func cloudAgentReadSetReadAction(spec cloudAgentReadSetSpec) string {
	if len(spec.TargetNodeIDs) == 0 && len(spec.ReferenceNodeIDs) == 0 {
		switch spec.GlobalScope {
		case cloudAgentReadSetGlobalSceneList:
			return "请先用 previs_scene_read 读取场景目录"
		case cloudAgentReadSetGlobalLayoutAll:
			return "请先重新读取画布"
		}
	}
	return "请先用 canvas_get_state 读取要改的节点"
}

// cloudAgentReadSetGlobalLabel 把全局档位说成人能读懂的名字，用于「哪部分变了」的报错。
func cloudAgentReadSetGlobalLabel(scope string) string {
	switch scope {
	case cloudAgentReadSetGlobalIDUniqueness:
		return "节点 ID 集合"
	case cloudAgentReadSetGlobalSceneList:
		return "预演场景目录"
	case cloudAgentReadSetGlobalLayoutAll:
		return "全画布布局"
	}
	return scope
}

// cloudAgentReadSetGlobalChangedMessage 按档位给出「变了什么、下一步做什么」。
//
// 说不出变在哪，模型只能整份重读一遍——这正是这次修改要消掉的浪费。
func cloudAgentReadSetGlobalChangedMessage(scope string) string {
	switch scope {
	case cloudAgentReadSetGlobalSceneList:
		return "预演场景目录在你读取之后发生了变化（有场景被新增或删除），本次未创建场景"
	case cloudAgentReadSetGlobalLayoutAll:
		return "画布布局在你读取之后被改动过（有节点被移动、缩放、锁定或收进容器），本次未整理"
	case cloudAgentReadSetGlobalIDUniqueness:
		return "画布的节点集合在你读取之后发生了变化，本次未写入"
	}
	return fmt.Sprintf("%s在你读取之后发生了变化，本次未写入", cloudAgentReadSetGlobalLabel(scope))
}
