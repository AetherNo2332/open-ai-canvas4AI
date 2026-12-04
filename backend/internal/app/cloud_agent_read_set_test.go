package app

import (
	"encoding/json"
	"strings"
	"testing"
)

// cloudAgentReadSetClone 深拷贝画布文档，让每个用例都能从同一份基线出发改一处。
func cloudAgentReadSetClone(t *testing.T, doc map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// cloudAgentReadSetDoc 是一张 4 节点的小画布，关系全部由字段声明：
// n1=目标（声明媒体参考 n2），n2=参考（声明文本参考 n3），n3=文本，
// n4=视频（声明文本参考 n3，与读集端点无关）。
func cloudAgentReadSetDoc() map[string]any {
	node := func(id, nodeType string, metadata map[string]any) any {
		return map[string]any{
			"id": id, "type": nodeType, "title": "节点 " + id,
			"position": map[string]any{"x": float64(0), "y": float64(0)},
			"width":    float64(340), "height": float64(240),
			"metadata": metadata,
		}
	}
	return map[string]any{
		"nodes": []any{
			node("n1", "image", map[string]any{"content": "", "status": "idle", "prompt": "一只猫", "referenceNodeIds": []any{"n2"}}),
			node("n2", "image", map[string]any{"content": "", "status": "succeeded", "storageKey": "resource:r1", "assetId": "a1", "mimeType": "image/png", "referenceTextNodeIds": []any{"n3"}}),
			node("n3", "text", map[string]any{"content": "无关文本", "status": "idle"}),
			node("n4", "video", map[string]any{"content": "", "status": "idle", "referenceTextNodeIds": []any{"n3"}}),
		},
	}
}

func cloudAgentReadSetHashFor(t *testing.T, doc map[string]any, spec cloudAgentReadSetSpec) string {
	t.Helper()
	hash, err := cloudAgentReadSetHash(doc, spec)
	if err != nil {
		t.Fatalf("spec %+v: 意外的错误：%v", spec, err)
	}
	return hash
}

func cloudAgentReadSetRequireChange(t *testing.T, name string, spec cloudAgentReadSetSpec, mutate func(doc map[string]any)) {
	t.Helper()
	base := cloudAgentReadSetHashFor(t, cloudAgentReadSetDoc(), spec)
	changed := cloudAgentReadSetClone(t, cloudAgentReadSetDoc())
	mutate(changed)
	if got := cloudAgentReadSetHashFor(t, changed, spec); got == base {
		t.Fatalf("%s：读集覆盖之内的改动没有改变哈希", name)
	}
}

func cloudAgentReadSetRequireStable(t *testing.T, name string, spec cloudAgentReadSetSpec, mutate func(doc map[string]any)) {
	t.Helper()
	base := cloudAgentReadSetHashFor(t, cloudAgentReadSetDoc(), spec)
	changed := cloudAgentReadSetClone(t, cloudAgentReadSetDoc())
	mutate(changed)
	if got := cloudAgentReadSetHashFor(t, changed, spec); got != base {
		t.Fatalf("%s：读集覆盖之外的改动改变了哈希", name)
	}
}

func cloudAgentReadSetNode(t *testing.T, doc map[string]any, id string) map[string]any {
	t.Helper()
	for _, node := range creationMaps(doc["nodes"]) {
		if stringValue(node["id"]) == id {
			return node
		}
	}
	t.Fatalf("节点 %s 不在测试画布上", id)
	return nil
}

// 画布上的 nodes / connections 必须是 []any，否则 creationObjects 会拒绝整份文档。
func cloudAgentReadSetToList(doc map[string]any, key string) []any {
	items := []any{}
	for _, raw := range creationMaps(doc[key]) {
		items = append(items, raw)
	}
	return items
}

func cloudAgentReadSetAddNode(doc map[string]any, id string) {
	doc["nodes"] = append(cloudAgentReadSetToList(doc, "nodes"), map[string]any{"id": id, "type": "text", "metadata": map[string]any{"content": ""}})
}

func cloudAgentReadSetDropNode(doc map[string]any, id string) {
	kept := []any{}
	for _, raw := range cloudAgentReadSetToList(doc, "nodes") {
		if stringValue(raw.(map[string]any)["id"]) != id {
			kept = append(kept, raw)
		}
	}
	doc["nodes"] = kept
}

// 关系只由字段表达：声明 / 撤回一条入边，就是在目标节点的参考字段上增删来源。
func cloudAgentReadSetDeclareEdge(t *testing.T, doc map[string]any, targetID, sourceID, field string) {
	t.Helper()
	metadata := cloudAgentReadSetNode(t, doc, targetID)["metadata"].(map[string]any)
	ids, _ := metadata[field].([]any)
	metadata[field] = append(append([]any{}, ids...), sourceID)
}

func cloudAgentReadSetDropDeclaredEdge(t *testing.T, doc map[string]any, targetID, sourceID, field string) {
	t.Helper()
	metadata := cloudAgentReadSetNode(t, doc, targetID)["metadata"].(map[string]any)
	ids, _ := metadata[field].([]any)
	kept := []any{}
	for _, raw := range ids {
		if stringValue(raw) != sourceID {
			kept = append(kept, raw)
		}
	}
	metadata[field] = kept
}

// 本模块存在的理由：别的会话改无关节点，不该让本次写入失效。
func TestCloudAgentReadSetIgnoresUnrelatedNodeChanges(t *testing.T) {
	spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n2"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	cloudAgentReadSetRequireStable(t, "改无关节点的正文", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["metadata"].(map[string]any)["content"] = "被别人改过"
	})
	cloudAgentReadSetRequireStable(t, "改无关节点的标题", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n4")["title"] = "被别人改名"
	})
	cloudAgentReadSetRequireStable(t, "改画布视口", spec, func(doc map[string]any) {
		doc["viewport"] = map[string]any{"x": float64(10), "y": float64(20), "zoom": float64(1.5)}
	})
	cloudAgentReadSetRequireStable(t, "改自动保存时间", spec, func(doc map[string]any) {
		doc["updatedAt"] = "2026-10-01T00:00:00Z"
	})
}

func TestCloudAgentReadSetTargetChange(t *testing.T) {
	spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeNone}
	cloudAgentReadSetRequireChange(t, "改目标节点标题", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["title"] = "改过的标题"
	})
	cloudAgentReadSetRequireChange(t, "改目标节点生成输入", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["metadata"].(map[string]any)["prompt"] = "一只狗"
	})
	cloudAgentReadSetRequireChange(t, "改目标节点占用状态", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["metadata"].(map[string]any)["status"] = "loading"
	})
	cloudAgentReadSetRequireChange(t, "目标节点被占用", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["metadata"].(map[string]any)["taskId"] = "task-1"
	})
	cloudAgentReadSetRequireChange(t, "改目标节点未知元数据", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["metadata"].(map[string]any)["anythingElse"] = "x"
	})
}

func TestCloudAgentReadSetReferenceChange(t *testing.T) {
	spec := cloudAgentReadSetSpec{ReferenceNodeIDs: []string{"n2"}, EdgeScope: cloudAgentReadSetEdgeNone}
	cloudAgentReadSetRequireChange(t, "改参考节点的资源", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n2")["metadata"].(map[string]any)["storageKey"] = "resource:r2"
	})
	cloudAgentReadSetRequireChange(t, "改参考节点的正文", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n2")["metadata"].(map[string]any)["content"] = "换过的参考内容"
	})
	cloudAgentReadSetRequireChange(t, "参考节点消失", spec, func(doc map[string]any) {
		cloudAgentReadSetDropNode(doc, "n2")
	})
}

// 呈现态是别人的事：位置被挪、尺寸被缩放、时间戳被自动保存刷新，都不该让写入失败。
func TestCloudAgentReadSetIgnoresTargetPresentationFields(t *testing.T) {
	spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n2"}, EdgeScope: cloudAgentReadSetEdgeNone}
	cloudAgentReadSetRequireStable(t, "挪动目标节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["position"] = map[string]any{"x": float64(999), "y": float64(-5)}
	})
	cloudAgentReadSetRequireStable(t, "缩放目标节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["width"] = float64(1024)
		cloudAgentReadSetNode(t, doc, "n1")["height"] = float64(768)
	})
	cloudAgentReadSetRequireStable(t, "刷新目标节点时间戳", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n1")["createdAt"] = "2026-10-01T00:00:00Z"
		cloudAgentReadSetNode(t, doc, "n1")["updatedAt"] = "2026-10-01T00:00:00Z"
	})
	cloudAgentReadSetRequireStable(t, "挪动参考节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n2")["position"] = map[string]any{"x": float64(7), "y": float64(7)}
	})
}

func TestCloudAgentReadSetEdgeScopes(t *testing.T) {
	t.Run("none 不看连线", func(t *testing.T) {
		spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeNone}
		cloudAgentReadSetRequireStable(t, "改无关节点的声明", spec, func(doc map[string]any) {
			cloudAgentReadSetDropDeclaredEdge(t, doc, "n4", "n3", "referenceTextNodeIds")
		})
		cloudAgentReadSetRequireStable(t, "新增无关声明", spec, func(doc map[string]any) {
			cloudAgentReadSetDeclareEdge(t, doc, "n3", "n4", "referenceNodeIds")
		})
	})
	t.Run("incident 只看挂在读集端点上的连线", func(t *testing.T) {
		spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n2"}, EdgeScope: cloudAgentReadSetEdgeIncident}
		cloudAgentReadSetRequireChange(t, "删掉入边", spec, func(doc map[string]any) {
			cloudAgentReadSetDropDeclaredEdge(t, doc, "n1", "n2", "referenceNodeIds")
		})
		cloudAgentReadSetRequireChange(t, "删掉挂到参考节点的连线", spec, func(doc map[string]any) {
			cloudAgentReadSetDropDeclaredEdge(t, doc, "n2", "n3", "referenceTextNodeIds")
		})
		cloudAgentReadSetRequireStable(t, "改与读集无关的声明", spec, func(doc map[string]any) {
			cloudAgentReadSetDropDeclaredEdge(t, doc, "n4", "n3", "referenceTextNodeIds")
		})
	})
	t.Run("all 看全部连线", func(t *testing.T) {
		spec := cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeAll}
		cloudAgentReadSetRequireChange(t, "改无关节点的声明", spec, func(doc map[string]any) {
			cloudAgentReadSetDropDeclaredEdge(t, doc, "n4", "n3", "referenceTextNodeIds")
		})
		cloudAgentReadSetRequireChange(t, "新增任意声明", spec, func(doc map[string]any) {
			cloudAgentReadSetDeclareEdge(t, doc, "n1", "n3", "referenceNodeIds")
		})
	})
}

// 边行的身份是「端点 + 字段来源」，不是 fromPort/toPort/role（本仓已无写入者），
// 也不再包含 handle（该族已退役）。新增成员与更换字段族都必须算变化。
func TestCloudAgentReadSetEdgeIdentityUsesFields(t *testing.T) {
	doc := map[string]any{
		"nodes": []any{
			map[string]any{"id": "image-1", "type": "image", "metadata": map[string]any{}},
			map[string]any{"id": "image-2", "type": "image", "metadata": map[string]any{}},
			map[string]any{"id": "video-1", "type": "video", "metadata": map[string]any{"referenceNodeIds": []any{"image-1"}}},
		},
	}
	spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"video-1"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	base := cloudAgentReadSetHashFor(t, doc, spec)

	declared := cloudAgentReadSetClone(t, doc)
	cloudAgentReadSetNode(t, declared, "video-1")["metadata"].(map[string]any)["referenceNodeIds"] = []any{"image-1", "image-2"}
	if got := cloudAgentReadSetHashFor(t, declared, spec); got == base {
		t.Fatal("字段声明新增成员没有被识别为变化")
	}

	// 同一对端点从媒体族换到文本族：产出它的字段变了，就是另一条事实。
	refamily := cloudAgentReadSetClone(t, doc)
	metadata := cloudAgentReadSetNode(t, refamily, "video-1")["metadata"].(map[string]any)
	metadata["referenceNodeIds"] = []any{}
	metadata["referenceTextNodeIds"] = []any{"image-1"}
	if got := cloudAgentReadSetHashFor(t, refamily, spec); got == base {
		t.Fatal("同一对端点更换字段族没有被识别为不同事实")
	}
}

func TestCloudAgentReadSetGlobalIDUniqueness(t *testing.T) {
	spec := cloudAgentReadSetSpec{GlobalScope: cloudAgentReadSetGlobalIDUniqueness, EdgeScope: cloudAgentReadSetEdgeNone}
	cloudAgentReadSetRequireChange(t, "新增节点", spec, func(doc map[string]any) {
		cloudAgentReadSetAddNode(doc, "n5")
	})
	cloudAgentReadSetRequireChange(t, "删除节点", spec, func(doc map[string]any) {
		cloudAgentReadSetDropNode(doc, "n3")
	})
	cloudAgentReadSetRequireStable(t, "只改无关节点的内容", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["metadata"].(map[string]any)["content"] = "内容变了但 ID 集合没变"
	})
}

func TestCloudAgentReadSetGlobalSceneList(t *testing.T) {
	spec := cloudAgentReadSetSpec{GlobalScope: cloudAgentReadSetGlobalSceneList, EdgeScope: cloudAgentReadSetEdgeNone}
	base := cloudAgentReadSetHashFor(t, cloudAgentReadSetDoc(), spec)
	withScenes := cloudAgentReadSetClone(t, cloudAgentReadSetDoc())
	withScenes["previsScenes"] = []any{map[string]any{"id": "s1", "title": "场景一"}}
	if got := cloudAgentReadSetHashFor(t, withScenes, spec); got == base {
		t.Fatal("新增预演场景没有改变哈希")
	}
	renamed := cloudAgentReadSetClone(t, withScenes)
	renamed["previsScenes"].([]any)[0].(map[string]any)["title"] = "改过的场景名"
	if got := cloudAgentReadSetHashFor(t, renamed, spec); got != cloudAgentReadSetHashFor(t, withScenes, spec) {
		t.Fatal("只改场景标题不应改变 scene-list 哨兵")
	}
}

// layout-all 是整版排版（canvas_node_rank 的 auto）的读集：投影的是「每个节点的位置与
// 尺寸，以及它是否参与排版」。后者由类型（是否落在支持的泳道内）、锁定与容器归属共同
// 决定——只投 id/position/尺寸会让「期间有人锁了一个节点、或把它收进容器」被当成
// 没变化，而选中集合变了、排版结果就变了。
func TestCloudAgentReadSetGlobalLayoutAll(t *testing.T) {
	spec := cloudAgentReadSetSpec{GlobalScope: cloudAgentReadSetGlobalLayoutAll, EdgeScope: cloudAgentReadSetEdgeNone}
	cloudAgentReadSetRequireChange(t, "移动节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["position"] = map[string]any{"x": float64(900), "y": float64(0)}
	})
	cloudAgentReadSetRequireChange(t, "缩放节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["width"] = float64(640)
	})
	cloudAgentReadSetRequireChange(t, "锁定节点", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["metadata"].(map[string]any)["locked"] = true
	})
	cloudAgentReadSetRequireChange(t, "收进容器", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["parentId"] = "frame-1"
	})
	cloudAgentReadSetRequireChange(t, "类型换成不参与排版", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["type"] = "frame"
	})
	// 排版不看节点内容：改正文或标题不该让整版排版失效（否则任何无关编辑都会连坐）。
	cloudAgentReadSetRequireStable(t, "只改节点正文", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["metadata"].(map[string]any)["content"] = "换了一段无关文本"
	})
	cloudAgentReadSetRequireStable(t, "只改节点标题", spec, func(doc map[string]any) {
		cloudAgentReadSetNode(t, doc, "n3")["title"] = "改过的标题"
	})
}

// 目标节点被删除必须报错：把它当成「未变化」会让写入落到一个已经不存在的依据上。
func TestCloudAgentReadSetMissingTargetNode(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	hash, err := cloudAgentReadSetHash(doc, cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1", "n9"}, EdgeScope: cloudAgentReadSetEdgeNone})
	if err == nil {
		t.Fatalf("目标节点缺失时返回了哈希 %s，期望报错", hash)
	}
	if !strings.Contains(err.Error(), "n9") {
		t.Fatalf("报错必须点名缺失的节点，实际：%v", err)
	}
}

// 空读集会放过一切改动，是最危险的默认值：必须拒绝，不能给恒定哨兵。
func TestCloudAgentReadSetEmptySpec(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	for name, spec := range map[string]cloudAgentReadSetSpec{
		"全空":             {},
		"只声明了 none":      {EdgeScope: cloudAgentReadSetEdgeNone},
		"空 ID 列表":        {TargetNodeIDs: []string{"  "}, EdgeScope: cloudAgentReadSetEdgeNone},
		"未知 edgeScope":   {TargetNodeIDs: []string{"n1"}, EdgeScope: "incidents"},
		"未知 globalScope": {TargetNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeNone, GlobalScope: "everything"},
		"重复声明同一个节点":      {TargetNodeIDs: []string{"n1", "n1"}, EdgeScope: cloudAgentReadSetEdgeNone},
		"同一节点既是目标又是参考":   {TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeNone},
	} {
		hash, err := cloudAgentReadSetHash(doc, spec)
		if err == nil {
			t.Fatalf("%s：期望报错，实际返回哈希 %s", name, hash)
		}
		if strings.TrimSpace(err.Error()) == "" {
			t.Fatalf("%s：报错信息为空", name)
		}
	}
	// 只有全局范围或只有 all 连线范围时读集非空，应当可用。
	if _, err := cloudAgentReadSetHash(doc, cloudAgentReadSetSpec{GlobalScope: cloudAgentReadSetGlobalIDUniqueness, EdgeScope: cloudAgentReadSetEdgeNone}); err != nil {
		t.Fatalf("只有 globalScope 时应当可用：%v", err)
	}
	if _, err := cloudAgentReadSetHash(doc, cloudAgentReadSetSpec{EdgeScope: cloudAgentReadSetEdgeAll}); err != nil {
		t.Fatalf("只有 edgeScope=all 时应当可用：%v", err)
	}
}

// 投影失败必须报具体原因，不静默回落到「当作未变化」。
func TestCloudAgentReadSetProjectionFailure(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	cloudAgentReadSetNode(t, doc, "n1")["metadata"].(map[string]any)["generationSpec"] = map[string]any{"version": 1, "mode": "not-a-mode"}
	_, err := cloudAgentReadSetHash(doc, cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeNone})
	if err == nil {
		t.Fatal("生成参数无效时应当报错")
	}
	if !strings.Contains(err.Error(), "n1") {
		t.Fatalf("报错必须点名失败的节点，实际：%v", err)
	}
}

// 同一 spec 对同一文档必须稳定：哨兵要能在 prepare 与 admission 两处对得上。
func TestCloudAgentReadSetIsIdempotent(t *testing.T) {
	doc := cloudAgentReadSetDoc()
	spec := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n2"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	first := cloudAgentReadSetHashFor(t, doc, spec)
	for i := 0; i < 3; i++ {
		if got := cloudAgentReadSetHashFor(t, doc, spec); got != first {
			t.Fatalf("第 %d 次调用结果不一致", i+2)
		}
	}
	// 声明顺序不是语义，换顺序必须得到同一个哨兵。
	reordered := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n2"}, ReferenceNodeIDs: []string{"n1"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	if got := cloudAgentReadSetHashFor(t, doc, reordered); got == first {
		t.Fatal("目标与参考互换后哈希应当不同（两种投影口径不同）")
	}
	swapped := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n2", "n3"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	inOrder := cloudAgentReadSetSpec{TargetNodeIDs: []string{"n1"}, ReferenceNodeIDs: []string{"n3", "n2"}, EdgeScope: cloudAgentReadSetEdgeIncident}
	if cloudAgentReadSetHashFor(t, doc, swapped) != cloudAgentReadSetHashFor(t, doc, inOrder) {
		t.Fatal("参考节点的声明顺序不应影响哈希")
	}
}

// 「作者可写面」= Writable ∪ Editable：Editable-only 字段（text.content）与
// Writable-only 字段（image.referenceNodeIds）都必须有字段指纹，
// 否则按字段对账会把它报成「不在声明里」。
func TestCloudAgentReadSetTargetFieldHashesCoverAuthorSurface(t *testing.T) {
	cases := []struct {
		name   string
		node   map[string]any
		field  string
		mutate func(node map[string]any)
	}{
		{
			name:  "editable-only text content",
			node:  map[string]any{"id": "n", "type": "text", "title": "文本", "metadata": map[string]any{"content": "第一段", "status": "idle"}},
			field: "content",
			mutate: func(node map[string]any) {
				node["metadata"].(map[string]any)["content"] = "第二段"
			},
		},
		{
			name:  "writable-only image referenceNodeIds",
			node:  map[string]any{"id": "n", "type": "image", "title": "画面", "metadata": map[string]any{"referenceNodeIds": []any{"asset-1"}}},
			field: "referenceNodeIds",
			mutate: func(node map[string]any) {
				node["metadata"].(map[string]any)["referenceNodeIds"] = []any{"asset-2"}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hashes := cloudAgentReadSetTargetFieldHashes(tc.node)
			snapshot, recorded := hashes[tc.field]
			if !recorded || snapshot == "" {
				t.Fatalf("%s 没有记进作者可写面指纹：%v", tc.field, hashes)
			}
			current, declared := cloudAgentReadSetFieldHash(tc.node, tc.field)
			if !declared || current != snapshot {
				t.Fatalf("%s 当场重算与记账不一致：declared=%v %q / %q", tc.field, declared, current, snapshot)
			}
			changed := cloudAgentReadSetClone(t, tc.node)
			tc.mutate(changed)
			if after, _ := cloudAgentReadSetFieldHash(changed, tc.field); after == snapshot {
				t.Fatalf("%s 改值后指纹没有变化", tc.field)
			}
		})
	}
	// 扩展口径不等于放开全部 metadata：只读字段仍然没有指纹。
	if _, declared := cloudAgentReadSetFieldHash(map[string]any{"id": "n", "type": "text", "metadata": map[string]any{"status": "idle"}}, "status"); declared {
		t.Fatal("只读的 status 不应有字段指纹")
	}
}
