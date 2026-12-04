package app

import (
	"sort"
	"strings"
)

// cloudAgentCanvasOpsStalenessTolerant 判断一组画布操作能否在过期快照下安全执行：
// 纯 add_node / connect_nodes 的全部约束（ID 空闲、端点存在、连线能力、重复连线）
// 都在 applyCloudAgentCanvasPlan 里基于当前画布就地校验，兄弟并发写入不触碰这些
// 操作的目标，不因画布别处被改而连坐拒绝。update_node 的 patch 是照着模型读到的
// 内容改字段的，过期快照有覆盖他人写入的风险：它不在可以被推进的这批操作里，
// 准入改由读账本按读集对账（见 cloudAgentReadLedgerVerifyCanvasOps）。
func cloudAgentCanvasOpsStalenessTolerant(ops []agentCanvasOp) bool {
	if len(ops) == 0 {
		return false
	}
	for _, op := range ops {
		if op.Type != "add_node" && op.Type != "connect_nodes" {
			return false
		}
	}
	return true
}

// cloudAgentApplyOpsReadSetSpec 把一批画布操作翻译成它们共同的读集。
//
// 每种操作真正依赖的画布事实不同，进读集的方式也因此不同：
//   - update_node：patch 是照着目标节点的现有内容改的，目标进 TargetNodeIDs，**patch 的键
//     同时进 TargetFields**——这次写入只覆盖这几个字段，对账就只比这几个字段，节点内别的
//     字段被别人改不算撞车（与落库层 patch_node 的字段级 Before 同粒度）。
//     目标已被删除时 cloudAgentReadSetHash 直接报错，不会松成「当作没变」。
//   - connect_nodes：只看两端是否存在且可连，不看端点内容，因此端点进 ReferenceNodeIDs
//     （存在性本身就是这次决策依赖的事实），并由 EdgeScope 决定是否把端点上的连线拓扑
//     纳入读集。
//   - add_node：节点还不存在，不能进 TargetNodeIDs；它依赖的是「这个 ID 还空着」，
//     用 GlobalScope: id-uniqueness 表达。
//
// 批量操作必须在这里先合并去重：同一批 ops 里 update_node 与 connect_nodes 经常指向
// 同一个节点，而 cloudAgentReadSetHash 刻意拒绝重复 ID —— 重复意味着调用方没有想清楚
// 这次写入读了什么，去重是这里必须做的功课，不能靠哈希层静默吸收。
func cloudAgentApplyOpsReadSetSpec(ops []agentCanvasOp) cloudAgentReadSetSpec {
	targets := map[string]bool{}
	targetFields := map[string][]string{}
	references := map[string]bool{}
	adds := false
	edgeScope := cloudAgentReadSetEdgeNone
	for _, op := range ops {
		switch op.Type {
		case "add_node":
			adds = true
		case "connect_nodes":
			references[op.FromNodeID] = true
			references[op.ToNodeID] = true
			edgeScope = cloudAgentReadSetEdgeIncident
		case "update_node":
			targets[op.NodeID] = true
			// 按 patch 键原样填：update_node 只改这些字段，对账就只比这些字段。
			// 漏填一个键等于让它绕过对账，所以不接受手写、不接受抽样。
			for key := range op.Patch {
				if !containsString(targetFields[op.NodeID], key) {
					targetFields[op.NodeID] = append(targetFields[op.NodeID], key)
				}
			}
			if cloudAgentPatchUsesConnections(op.Patch) {
				edgeScope = cloudAgentReadSetEdgeIncident
			}
		}
	}
	// 同一节点既是被改写的目标又是只读参考时目标优先：两处投影口径不同，
	// 目标投影额外带占用状态，不能把它降级成参考去重以外的第二种解释。
	for id := range targets {
		delete(references, id)
	}
	for id, keys := range targetFields {
		sort.Strings(keys)
		targetFields[id] = keys
	}
	spec := cloudAgentReadSetSpec{
		TargetNodeIDs:    cloudAgentSortedReadSetIDs(targets),
		TargetFields:     targetFields,
		ReferenceNodeIDs: cloudAgentSortedReadSetIDs(references),
		EdgeScope:        edgeScope,
	}
	if adds {
		spec.GlobalScope = cloudAgentReadSetGlobalIDUniqueness
	}
	return spec
}

// cloudAgentPatchUsesConnections 判断 update_node 的 patch 是否含引用/连接语义，
// 来决定这次写入是否要把 incident 连线纳入读集。
//
// 只改节点自身的名字与正文/提示词内容时不看连线：入边怎么变都不影响这些字段该
// 改成什么。patch 一旦指向别的节点（如视频首尾帧绑节点），入边就决定了「什么喂给我」，
// 必须纳入。判不了归属的键一律按「有连接语义」处理 —— 漏看连线的后果是放过一次过期
// 决策，比多看一层拓扑严重。
func cloudAgentPatchUsesConnections(patch map[string]any) bool {
	for key := range patch {
		if cloudAgentLocalUpdatePatchKeys[key] {
			continue
		}
		return true
	}
	return false
}

// cloudAgentLocalUpdatePatchKeys 是 update_node 里与连线无关的自有字段：声明为可写、
// 但没有任何类型把它标成 Reference（值指向另一个节点）的键。清单从能力声明派生——
// 谁会牵动拓扑由 Field.Reference 说了算，这里不再维护第二份键名列表。
var cloudAgentLocalUpdatePatchKeys = cloudAgentDeclaredTopologyFreePatchKeys()

// cloudAgentDeclaredTopologyFreePatchKeys 汇总全部类型的可写面：任何一个类型把某键声明
// 成引用，该键就不能再被当作「改了也不影响入边」。宁严勿松——漏看连线的代价是放过
// 一次基于过期拓扑的决策。
func cloudAgentDeclaredTopologyFreePatchKeys() map[string]bool {
	writable := map[string]bool{}
	reference := map[string]bool{}
	for _, descriptor := range canvasCapabilityRegistry.AgentList() {
		for key, field := range descriptor.Fields.Writable() {
			writable[key] = true
			if field.Reference {
				reference[key] = true
			}
		}
	}
	out := make(map[string]bool, len(writable))
	for key := range writable {
		if !reference[key] {
			out[key] = true
		}
	}
	return out
}

// cloudAgentSortedReadSetIDs 把去重后的 ID 集合转成稳定有序的列表：声明顺序不是语义，
// 排序保证同一批操作在任何顺序下都得到同一个哨兵。
func cloudAgentSortedReadSetIDs(set map[string]bool) []string {
	ids := make([]string, 0, len(set))
	for id := range set {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}
