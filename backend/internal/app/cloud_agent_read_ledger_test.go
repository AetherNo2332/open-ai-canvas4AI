package app

import (
	"errors"
	"strings"
	"testing"
)

// 本文件钉住读账本的判定语义：判定权威在服务端，模型只「读 → 写」两件事。
// 夹具复用 cloud_agent_read_set_test.go 的 4 节点 3 连线小画布
// （n1=目标，n2=参考，n3/n4=无关；c1 挂在 n2->n1，c2 挂在 n3->n2，c3 完全无关）。

// cloudAgentReadLedgerFor 在给定文档与版本号上建账本。
func cloudAgentReadLedgerFor(t *testing.T, doc map[string]any, revision int64) *cloudAgentCanvasReadLedger {
	t.Helper()
	ledger := cloudAgentReadLedgerCapture(doc, revision)
	if ledger == nil {
		t.Fatal("读取账本建立失败：测试画布结构不合法")
	}
	return ledger
}

func cloudAgentReadLedgerClone(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	return cloudAgentReadSetClone(t, doc)
}

func cloudAgentReadLedgerRequireStale(t *testing.T, name string, err error) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s：应被拒绝，却放行了", name)
	}
	if !cloudAgentIsStaleSnapshotError(err) {
		t.Fatalf("%s：拒绝原因不是 stale_snapshot：%v", name, err)
	}
}

func cloudAgentReadLedgerRequirePass(t *testing.T, name string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s：应放行，却被拒绝：%v", name, err)
	}
}

// cloudAgentReadLedgerMixedOps 是一批「依赖读到内容」的操作：含 update_node 才会真正
// 进入逐节点对账（纯 add/connect 会在准入早期直接放行，不查账本）。
// 目标节点 n1；连线端点 n2 / n4 进参考集；incident 档覆盖端点上的连线。
func cloudAgentReadLedgerMixedOps() []agentCanvasOp {
	return []agentCanvasOp{
		{Type: "connect_nodes", FromNodeID: "n2", ToNodeID: "n4"},
		{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}},
	}
}

// 版本号相等即画布一个字节都没动：直接放行，连逐节点比对都不做。
func TestCloudAgentReadLedgerFastPathOnUnchangedRevision(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	// 故意传一份内容已被改过的文档 + 相同的版本号：快路径只看版本号。
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["metadata"].(map[string]any)["prompt"] = "一只狗"
	cloudAgentReadLedgerRequirePass(t, "版本号相等应走快路径", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 5, ops))
}

// 本模块存在的理由：别的会话改无关节点，不该让本次写入失效。
func TestCloudAgentReadLedgerIgnoresUnrelatedNodeChange(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n3")["metadata"].(map[string]any)["content"] = "被别人改过"
	cloudAgentReadLedgerRequirePass(t, "无关节点改动不该连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops))
}

// 目标节点上「本次 patch 点名的字段」被改了就拒绝，并点名是哪个字段。
func TestCloudAgentReadLedgerRejectsChangedTargetField(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["title"] = "被别的会话改过的标题"
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "目标字段被改过", err)
	if !strings.Contains(err.Error(), "n1") || !strings.Contains(err.Error(), "title") {
		t.Fatalf("拒绝原因应点名节点与字段：%v", err)
	}
}

// 目标节点上「本次不写的字段」被改了必须放行：这次 patch 覆盖不到它，拒了只会让模型白重读。
// 粒度与落库层 patch_node 的字段级 Before 对齐。
func TestCloudAgentReadLedgerIgnoresOtherFieldsOfTarget(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["metadata"].(map[string]any)["prompt"] = "一只狗"
	cloudAgentReadLedgerRequirePass(t, "目标节点的其他字段改动不该连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops))
}

// 目标节点被删除：报「读取之后被删除」，不回落成「未变化」。
func TestCloudAgentReadLedgerRejectsDeletedTarget(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetDropNode(changed, "n1")
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "目标被删除", err)
	if !strings.Contains(err.Error(), "被删除") {
		t.Fatalf("拒绝原因应说明节点已被删除：%v", err)
	}
}

// 呈现态（位置/尺寸）不进目标投影：别人挪动或缩放节点不连坐。
func TestCloudAgentReadLedgerIgnoresTargetPresentationChange(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["position"] = map[string]any{"x": float64(999), "y": float64(999)}
	cloudAgentReadSetNode(t, changed, "n1")["width"] = float64(1024)
	cloudAgentReadLedgerRequirePass(t, "目标呈现态改动不该连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops))
}

// 参考端点（连线另一端）的节点级占用/呈现标记不连坐：参考投影只看
// 存在性 / 类型 / 生成输入 / 资源签名，不读节点顶层字段。
func TestCloudAgentReadLedgerIgnoresReferenceNodeLevelFlags(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	changed := cloudAgentReadLedgerClone(t, doc)
	endpoint := cloudAgentReadSetNode(t, changed, "n2")
	endpoint["locked"] = true
	endpoint["position"] = map[string]any{"x": float64(999), "y": float64(999)}
	cloudAgentReadLedgerRequirePass(t, "端点节点级标记不该连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, cloudAgentReadLedgerMixedOps()))
}

// 参考端点的生成输入变了就拒绝：它被当作输入这件事的依据变了。
func TestCloudAgentReadLedgerRejectsChangedReference(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n2")["metadata"].(map[string]any)["storageKey"] = "resource:r2"
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, cloudAgentReadLedgerMixedOps())
	cloudAgentReadLedgerRequireStale(t, "参考端点资源被替换", err)
	if !strings.Contains(err.Error(), "n2") {
		t.Fatalf("拒绝原因应点名是哪个端点变了：%v", err)
	}
}

// 连线拓扑（incident 档）变了就拒绝：入边决定「什么喂给我」。
func TestCloudAgentReadLedgerRejectsChangedIncidentEdge(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := cloudAgentReadLedgerMixedOps()
	// 控制组：拓扑不变时放行（n1/n2/n4 内容没动）。
	cloudAgentReadLedgerRequirePass(t, "拓扑不变", cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 6, ops))
	changed := cloudAgentReadLedgerClone(t, doc)
	// n4 声明了文本来源 n3，n4 是本批的端点 → 属于 incident，必须纳入比对。
	cloudAgentReadSetDropDeclaredEdge(t, changed, "n4", "n3", "referenceTextNodeIds")
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "端点上的连线被删", err)
	if !strings.Contains(err.Error(), "连线") {
		t.Fatalf("拒绝原因应指向连线拓扑：%v", err)
	}
}

// 与本次端点无关的连线变化不连坐：别的会话在画布别处连线不该让本次写入失效。
func TestCloudAgentReadLedgerIgnoresUnrelatedEdgeChange(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	changed := cloudAgentReadLedgerClone(t, doc)
	// n5/n6 不在本批读集里，它们之间的字段关系与本次写入无关。
	changed["nodes"] = append(cloudAgentReadSetToList(changed, "nodes"),
		map[string]any{"id": "n5", "type": "image", "metadata": map[string]any{}},
		map[string]any{"id": "n6", "type": "video", "metadata": map[string]any{"referenceNodeIds": []any{"n5"}}},
	)
	cloudAgentReadLedgerRequirePass(t, "无关连线改动不该连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, cloudAgentReadLedgerMixedOps()))
}

// 同批「新建节点 + 连到它」：端点在新画布里还不存在，账本里也没有，
// 但「它不存在」这个事实没变，必须放行（否则新建即连线永远被误杀）。
func TestCloudAgentReadLedgerAllowsSameBatchNewNodeEndpoint(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{
		{Type: "add_node", NodeType: "text", Title: stringPtr("新节点"), Content: stringPtr("正文")},
		{Type: "connect_nodes", FromNodeID: "new-1", ToNodeID: "n1"},
		{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}},
	}
	// 对账发生在 apply 之前：当前画布里还没有 new-1，「它不存在」这个事实与账本一致，
	// 因此放行；plan 层随后基于同一份当前画布写入并校验 ID 占用。
	cloudAgentReadLedgerRequirePass(t, "同批新建端点", cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 6, ops))
}

// 反向：端点读取时不存在、现在存在了（别的会话新建的），必须拒绝。
func TestCloudAgentReadLedgerRejectsLateAppearingEndpoint(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{
		{Type: "connect_nodes", FromNodeID: "new-1", ToNodeID: "n1"},
		{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}},
	}
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetAddNode(changed, "new-1")
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "端点读取之后才出现", err)
	if !strings.Contains(err.Error(), "之后才出现") {
		t.Fatalf("拒绝原因应说明端点是之后才出现的：%v", err)
	}
}

// 纯 add_node / connect_nodes（无读集依赖）在有账本时一律不查内容，交给 plan 层就地校验。
func TestCloudAgentReadLedgerPureAddSkipsContentCheck(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "add_node", NodeType: "text", Title: stringPtr("标题"), Content: stringPtr("正文")}}
	// 画布别处被改了也不影响：这次写入不读任何既有内容。
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["metadata"].(map[string]any)["prompt"] = "一只狗"
	cloudAgentReadLedgerRequirePass(t, "纯新建不查内容", cloudAgentReadLedgerVerifyCanvasOps(ledger, changed, 6, ops))
}

// 全局档位（layout-all）：整版排版的依据是读到的全画布布局与拓扑，读后被改动必须拒绝，
// 且报错要点明变的是哪一部分——说不出变在哪，模型只能整份重读一遍。
func TestCloudAgentReadLedgerRejectsChangedLayoutAll(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	spec := cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeNone, GlobalScope: cloudAgentReadSetGlobalLayoutAll}
	cloudAgentReadLedgerRequirePass(t, "布局未变", cloudAgentReadLedgerVerifySpec(ledger, doc, 6, spec, ""))
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n3")["position"] = map[string]any{"x": float64(900), "y": float64(0)}
	err := cloudAgentReadLedgerVerifySpec(ledger, changed, 6, spec, "")
	cloudAgentReadLedgerRequireStale(t, "布局被改动", err)
	if !strings.Contains(err.Error(), "画布布局") {
		t.Fatalf("拒绝原因应指出变的是布局的哪部分：%v", err)
	}
}

// 全局档位（scene-list）：预演场景目录被新增/删除必须拒绝——这次创建的依据就是那份目录，
// 它同时编码了 sceneId 是否被占用与容量还剩多少。
func TestCloudAgentReadLedgerRejectsChangedSceneList(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	spec := cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeNone, GlobalScope: cloudAgentReadSetGlobalSceneList}
	cloudAgentReadLedgerRequirePass(t, "场景目录未变", cloudAgentReadLedgerVerifySpec(ledger, doc, 6, spec, ""))
	changed := cloudAgentReadLedgerClone(t, doc)
	changed["previsScenes"] = []any{map[string]any{"id": "s1", "title": "别人建的场景"}}
	err := cloudAgentReadLedgerVerifySpec(ledger, changed, 6, spec, "")
	cloudAgentReadLedgerRequireStale(t, "场景目录被改动", err)
	if !strings.Contains(err.Error(), "场景目录") {
		t.Fatalf("拒绝原因应指向预演场景目录：%v", err)
	}
}

// 账本里没有该档位的指纹（旧口径账本 / 记账时该档位投影失败）：按「无法确认版本」拒绝，
// 不回落成「当作未变化」——静默放行正是这个模块存在的理由要防的事。
func TestCloudAgentReadLedgerRejectsMissingGlobalRecord(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	delete(ledger.Globals, cloudAgentReadSetGlobalLayoutAll)
	err := cloudAgentReadLedgerVerifySpec(ledger, doc, 6,
		cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeNone, GlobalScope: cloudAgentReadSetGlobalLayoutAll}, "")
	cloudAgentReadLedgerRequireStale(t, "缺少整版布局记录", err)
	if !strings.Contains(err.Error(), "没有记录") {
		t.Fatalf("拒绝原因应说明账本缺该档位：%v", err)
	}
}

// 记账时留下的全局档位指纹与「同一文档当场重算」逐档一致：
// 防止记录端与比对端各算一套导致恒定不等（那样所有全局档位写入都会被误杀）。
func TestCloudAgentReadLedgerGlobalScopesRoundTrip(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		t.Fatal(err)
	}
	for _, scope := range cloudAgentReadSetGlobalScopes {
		recorded, seen := ledger.Globals[scope]
		if !seen || recorded == "" {
			t.Fatalf("记账漏掉了全局档位 %s", scope)
		}
		current, err := cloudAgentReadSetGlobalHash(doc, scope, nodes)
		if err != nil {
			t.Fatal(err)
		}
		if current != recorded {
			t.Fatalf("%s：记账指纹与当场重算不一致：%s / %s", scope, recorded, current)
		}
	}
}

// 没读过画布（账本缺失）：对**依赖读到内容**的写入 fail-closed；纯新建则不要求先读。
func TestCloudAgentReadLedgerRejectsMissingLedger(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	// 纯 add_node 不读任何既有内容，不要求先读画布。
	addOnly := []agentCanvasOp{{Type: "add_node", NodeType: "text", Title: stringPtr("标题"), Content: stringPtr("正文")}}
	cloudAgentReadLedgerRequirePass(t, "纯新建不要求先读画布", cloudAgentReadLedgerVerifyCanvasOps(nil, doc, 5, addOnly))
	// 依赖读到内容的写入（update_node）没有账本就无从对账，必须拒绝。
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	err := cloudAgentReadLedgerVerifyCanvasOps(nil, doc, 5, ops)
	cloudAgentReadLedgerRequireStale(t, "账本缺失", err)
	if !strings.Contains(err.Error(), "还没有读取过画布") {
		t.Fatalf("拒绝原因应说明还没读过画布：%v", err)
	}
	// Version==0 走同一条拒绝路径。
	if err := cloudAgentReadLedgerVerifyCanvasOps(&cloudAgentCanvasReadLedger{Revision: 5}, doc, 5, ops); err == nil {
		t.Fatal("Version==0 的账本应被拒绝")
	}
}

// 口径版本不符：投影口径变更后旧账本自然失效，不保留读取分支。
func TestCloudAgentReadLedgerRejectsVersionMismatch(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ledger.Version = cloudAgentReadFreshnessVersion + 1
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "口径版本不符", err)
	if !strings.Contains(err.Error(), "格式已更新") {
		t.Fatalf("拒绝原因应说明口径已更新：%v", err)
	}
}

// 记账时投影就失败的节点（指纹为空串）：只有真正依赖它的写入被拒，报「无法确认版本」。
func TestCloudAgentReadLedgerRejectsBrokenRecordedTarget(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ledger.TargetFields["n1"]["title"] = ""
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	err := cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 6, ops)
	cloudAgentReadLedgerRequireStale(t, "记账时该字段指纹缺失", err)
	if !strings.Contains(err.Error(), "无法确认") {
		t.Fatalf("拒绝原因应说明无法确认版本：%v", err)
	}
	// 另一个不依赖 n1 的写入不受影响。
	other := []agentCanvasOp{{Type: "update_node", NodeID: "n2", Patch: map[string]any{"title": "改名"}}}
	cloudAgentReadLedgerRequirePass(t, "坏账本节点不连坐", cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 6, other))
}

// 记录端与比对端共用同一投影函数：只有版本号前进、内容一个字节没变 → 逐节点比对必须全部通过。
// 这一条是防止「两边各算一套导致恒定不等」的回归钉子。
func TestCloudAgentReadLedgerRecordAndVerifyShareProjection(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	cloudAgentReadLedgerRequirePass(t, "内容未变、仅版本号前进", cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 42, ops))
}

// 账本仅在文档结构合法时才建得起来；建不起来只让后续写入按「没读过」拒绝，
// 绝不让一次成功的读取因为记账问题而失败。
func TestCloudAgentReadLedgerCaptureToleratesBrokenDocument(t *testing.T) {
	if ledger := cloudAgentReadLedgerCapture(map[string]any{"nodes": "不是数组"}, 5); ledger != nil {
		t.Fatal("文档结构不合法时记账应返回 nil（由写入侧 fail-closed），而不是 panic 或半成品账本")
	}
}

// 目录读取就地记账：场景目录不在 canvas_get_state 的返回里，若不在这里记 scene-list 档位，
// 「只读了目录 → 建场景」会被判成「没读过画布」。
func TestCloudAgentReadLedgerMergeSceneListAdmitsSceneCreate(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	doc["previsScenes"] = []any{map[string]any{"id": "s1", "title": "已有场景"}}
	ledger := cloudAgentReadLedgerMergeSceneList(nil, doc, 7)
	if ledger == nil {
		t.Fatal("目录读取没有建立账本")
	}
	// 局部账本：只覆盖 scene-list，因此不能带「整份快照」语义。
	if !ledger.Partial || ledger.Revision != 7 || ledger.Version != cloudAgentReadFreshnessVersion {
		t.Fatalf("目录读取应建局部账本（version=%d, revision=7, partial=true），得到 %#v", cloudAgentReadFreshnessVersion, ledger)
	}
	spec := cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeNone, GlobalScope: cloudAgentReadSetGlobalSceneList}
	cloudAgentReadLedgerRequirePass(t, "只读目录后建场景", cloudAgentReadLedgerVerifySpec(ledger, doc, 7, spec, ""))
	// 目录变了仍然要拒绝：局部记账不等于放行。
	changed := cloudAgentReadLedgerClone(t, doc)
	changed["previsScenes"] = []any{map[string]any{"id": "s1"}, map[string]any{"id": "s2"}}
	cloudAgentReadLedgerRequireStale(t, "目录被别人加了场景", cloudAgentReadLedgerVerifySpec(ledger, changed, 7, spec, ""))
	// 同一版本号下也不能放行没读过的节点写入：Partial 账本没有 revision 快路径。
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	cloudAgentReadLedgerRequireStale(t, "局部账本不能放行节点写入", cloudAgentReadLedgerVerifyCanvasOps(ledger, doc, 7, ops))
}

// 合并只刷新本次交付的那一档：整份账本的节点指纹必须留在原来那一版，
// 否则「读取目录」会把模型没重看过的节点也一起判成新鲜的。
func TestCloudAgentReadLedgerMergeSceneListKeepsNodeStamps(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	ledger := cloudAgentReadLedgerFor(t, doc, 5)
	changed := cloudAgentReadLedgerClone(t, doc)
	cloudAgentReadSetNode(t, changed, "n1")["title"] = "被改过的标题"
	merged := cloudAgentReadLedgerMergeSceneList(ledger, changed, 6)
	if merged != ledger || merged.Partial || merged.Revision != 5 {
		t.Fatalf("合并应就地刷新且保持整份账本语义（revision=5, partial=false），得到 %#v", merged)
	}
	// 节点指纹仍来自第 5 版：写入侧必须自己发现 n1 已经变了。
	ops := []agentCanvasOp{{Type: "update_node", NodeID: "n1", Patch: map[string]any{"title": "改名"}}}
	cloudAgentReadLedgerRequireStale(t, "合并不得刷新节点指纹", cloudAgentReadLedgerVerifyCanvasOps(merged, changed, 6, ops))
	// 目录这一档确实被刷新了：否则这次合并等于没做。
	nodes, err := creationObjects(changed["nodes"])
	if err != nil {
		t.Fatal(err)
	}
	current, err := cloudAgentReadSetGlobalHash(changed, cloudAgentReadSetGlobalSceneList, nodes)
	if err != nil {
		t.Fatal(err)
	}
	if merged.Globals[cloudAgentReadSetGlobalSceneList] != current {
		t.Fatal("合并没有把 scene-list 档位刷新到本次读取的版本")
	}
}

// cloudAgentIsStaleSnapshotError 判断错误是否为读账本对账失败（Issue=stale_snapshot）。
func cloudAgentIsStaleSnapshotError(err error) bool {
	var fieldErr *cloudAgentFieldArgumentError
	return errors.As(err, &fieldErr) && fieldErr.Issue == "stale_snapshot"
}
