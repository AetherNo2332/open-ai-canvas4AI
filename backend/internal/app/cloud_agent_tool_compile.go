package app

import "yingce/backend/internal/model"

// cloudAgentToolCompiler builds the ordered tool list. Tool order is part of the
// contract (schema artifact and prompt-cache prefix), so groups are added in a
// fixed sequence by compileCloudAgentTools.
type cloudAgentToolCompiler struct {
	tools []map[string]any
}

func (c *cloudAgentToolCompiler) add(name, description string, properties map[string]any, required ...string) {
	if required == nil {
		required = []string{}
	}
	parameters := map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
	cloudAgentToolParameterContracts(name, parameters)
	if name == "generate_media" {
		description += " " + cloudAgentModelSelectionDescription
	}
	c.tools = append(c.tools, map[string]any{"type": "function", "function": map[string]any{"name": name, "description": description, "parameters": parameters}})
}

func cloudAgentToolStringSchema(description string) map[string]any {
	return map[string]any{"type": "string", "description": description}
}

func compileCloudAgentTools(req CloudAgentRequest) []map[string]any {
	c := &cloudAgentToolCompiler{tools: []map[string]any{}}
	str := cloudAgentToolStringSchema
	if req.WebSearchEnabled {
		c.add("web_search", cloudAgentToolText("web_search"), map[string]any{"query": map[string]any{"type": "string", "minLength": 1, "maxLength": 500, "description": "要联网查询的问题或关键词"}}, "query")
	}
	c.addControlTools()
	if len(req.ContextScope) > 0 {
		c.addConversationTools(req)
		c.addCanvasReadTools(req)
	}
	c.add("task_get", cloudAgentToolText("task_get"), map[string]any{"taskId": str(cloudAgentToolText("parameter_022"))}, "taskId")
	if agentBusinessScope(req).Type == "drama" {
		// 短剧分集是短视频业务自己的正文，用具名工具读取；通用 read 只留给 Skill。
		c.add("drama_read_episode", cloudAgentToolText("drama_read_episode"), map[string]any{
			"episodeId": str("当前短剧项目内的分集 ID"),
			"offset":    map[string]any{"type": "integer", "minimum": 0, "description": "起始 Unicode 字符位置，省略为 0"},
			"limit":     map[string]any{"type": "integer", "minimum": 1, "maximum": cloudAgentDramaReadMaxRunes, "description": "本次读取的 Unicode 字符数，省略为上限"},
		}, "episodeId")
	}
	if req.VisionEnabled && len(req.ContextScope) > 0 {
		c.add("canvas_inspect_image", cloudAgentToolText("canvas_inspect_image"), map[string]any{"nodeId": str(cloudAgentToolText("parameter_023")), "refresh": map[string]any{"type": "boolean", "description": "true：在每图和本轮预算内重新附送真实图片，单图也有效；已保存摘要仍可重看，重复时 repeat=true"}, "purpose": map[string]any{"type": "string", "enum": []string{"inspect", "compare"}, "description": "默认 inspect 读取指定节点；compare 在同一工具批次逐个读取待对比节点，仍遵守图片数量和成本预算"}}, "nodeId")
	}
	if !req.readOnlyProfile && (req.MemoryMode == model.AgentMemoryDocumentModeAuto || req.MemoryMode == model.AgentMemoryDocumentModeReview) {
		c.addMemoryTool()
	}
	if len(req.ContextScope) > 0 {
		if req.StoryboardDisabled {
			// 分镜表开关关闭：只剔除 storyboard 本体；撤销/绑定/模型目录等
			// 通用工具照常提供（它们随 addStoryboardTools 注册但与分镜无关）。
			c.addStoryboardIndependentTools(req)
		} else {
			c.addStoryboardTools(req)
		}
	}
	if !req.readOnlyProfile && len(req.ContextScope) > 0 {
		c.addCanvasWriteTools(req)
		c.addGenerationTools()
		c.addBatchProductionTools()
	}
	return c.tools
}

// addControlTools adds plan, question and finish tools present in every run.
func (c *cloudAgentToolCompiler) addControlTools() {
	str := cloudAgentToolStringSchema
	c.add("plan_update", cloudAgentToolText("plan_update"),
		map[string]any{"items": map[string]any{"type": "array", "maxItems": 20, "items": map[string]any{"type": "object", "properties": map[string]any{"id": str(cloudAgentToolText("parameter_001")), "title": str(cloudAgentToolText("parameter_002")), "status": map[string]any{"type": "string", "enum": []string{"pending", "doing", "done"}}}, "required": []string{"id", "title", "status"}, "additionalProperties": false}}},
		"items")
	fieldOption := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"label":       str("候选文字"),
			"detail":      str("补充说明"),
			"recommended": map[string]any{"type": "boolean"},
		},
		"required": []string{"label"}, "additionalProperties": false,
	}
	c.add("ask_user", cloudAgentToolText("ask_user"),
		map[string]any{
			"question": str(cloudAgentToolText("parameter_003")),
			"options": map[string]any{"type": "array", "minItems": 2, "maxItems": cloudAgentAskUserMaxOptions, "items": map[string]any{
				"type":       "object",
				"properties": map[string]any{"label": str(cloudAgentToolText("parameter_004")), "detail": str(cloudAgentToolText("parameter_005"))},
				"required":   []string{"label"}, "additionalProperties": false,
			}},
			"fields": map[string]any{
				"type": "array", "maxItems": cloudAgentAskUserMaxFields,
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"id":           str("字段 ID"),
						"title":        str("标题"),
						"type":         map[string]any{"type": "string", "enum": []string{"segmented", "single_select", "multi_select", "textarea", "text"}},
						"required":     map[string]any{"type": "boolean"},
						"allowCustom":  map[string]any{"type": "boolean"},
						"section":      str("分组"),
						"defaultValue": map[string]any{},
						"placeholder":  str("输入提示"),
						"options":      map[string]any{"type": "array", "maxItems": cloudAgentAskUserMaxFieldOptions, "items": fieldOption},
					},
					"required": []string{"id", "title", "type"}, "additionalProperties": false,
				},
			},
			"round":               map[string]any{"type": "integer", "minimum": 1},
			"maxRounds":           map[string]any{"type": "integer", "minimum": 1},
			"previousQuestionIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			"recordDecision":      map[string]any{"type": "boolean"},
			"allowFreeform":       map[string]any{"type": "boolean", "description": cloudAgentToolText("parameter_006")},
		},
		"question")
	c.add("finish_run", cloudAgentToolText("finish_run"),
		map[string]any{
			"summary": str(cloudAgentToolText("parameter_007")),
			"continuation": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"when":        map[string]any{"type": "string", "enum": []string{model.AgentGenerationContinuationAllTerminal}},
					"instruction": str("续接指令"),
				},
				"required": []string{"when", "instruction"}, "additionalProperties": false,
			},
		},
		"summary")
}

// addConversationTools adds the flat conversation family. Status is readable in
// every mode; create and send write another run and stay out of read-only profiles.
func (c *cloudAgentToolCompiler) addConversationTools(req CloudAgentRequest) {
	str := cloudAgentToolStringSchema
	c.add("conversation_status", "列出本会话创建的子会话：每项只有 name 与 state（running=还在跑，waiting_approval=卡在审批等人点，done=已结束，unknown=查不到）。不返回正文，要正文让子会话回报。仅行动前一次性核查，不要轮询。", map[string]any{})
	if req.readOnlyProfile {
		return
	}
	c.add("conversation_create", "创建专职子会话并立刻起一轮（独立上下文，适合把一个环节整个交出去）。focusNodeTitles 写上游节点标题（如「第 3 集正文」），首轮自动预读正文，无需先取 ID。返回 conversationName；创建后直接结束本轮，不要轮询。", map[string]any{
		"name":            str("语义化短名（≤24 字符，如：分镜处理），不接受随机字符串"),
		"prompt":          str("第一条消息：写清目标与「完成后用会话消息发送工具回报给谁」"),
		"taskProfile":     str("可选子工序配方名：当前基座尚未回植 preset，传入会被明确拒绝"),
		"skillIds":        map[string]any{"type": "array", "maxItems": 8, "items": str("要挂载的技能 ID；不传即不挂载，不继承本会话技能"), "description": "按需挂载或留空"},
		"focusNodeTitles": map[string]any{"type": "array", "items": str("子会话首轮聚焦的画布节点标题，如「第 3 集正文」「BIB-01」；服务端解析成真实节点 ID")},
		"prewarm":         map[string]any{"type": "string", "description": "可选：子会话开工前的多行只读命令程序；当前基座尚未回植 prewarm，传入会被明确拒绝"},
	}, "name", "prompt")
	c.add("conversation_send", "向另一会话发消息（≤4000 字符）：to 与 toParent 二选一，不能发给自己或跨画布。已结束按 continueTurn 决定是否新起一轮（新计费）。", map[string]any{
		"to":           str("目标会话 name"),
		"toParent":     map[string]any{"type": "boolean"},
		"text":         str("消息正文"),
		"continueTurn": map[string]any{"type": "boolean", "description": "默认 true：目标已结束时新起一轮（新计费）；false 只入队"},
	}, "text")
}

// addCanvasReadTools adds the canvas read tools; director is read-only for read-only profiles.
func (c *cloudAgentToolCompiler) addCanvasReadTools(req CloudAgentRequest) {
	str := cloudAgentToolStringSchema
	directorReadOnly := req.readOnlyProfile
	c.add("director", cloudAgentToolText("director"), cloudAgentDirectorToolSchema(directorReadOnly), "action")
	c.add("canvas_list_node_types", "查询可创建节点和可编辑字段。传 nodeType 返回该类型的完整字段 schema；编辑复杂内容前先查字段合同。", map[string]any{"nodeType": str("可选节点类型；空值列出摘要")})
	c.add("canvas_list_assets", "搜索当前用户素材库，返回可用于绑定的 assetId、标题和类型，不暴露下载凭证。", map[string]any{"query": str("可选搜索文字"), "kind": map[string]any{"type": "string", "enum": []string{"image", "video", "audio", "text"}}, "page": map[string]any{"type": "integer", "minimum": 1}})
	c.add("shortplay_list_assets", "当前集画布所属短剧项目的资产库：角色/道具/场景的项目内整数 id、设定、外貌、音色与图/音状态；非集画布返回 linked=false。只读，不含下载凭证。", map[string]any{"query": str("可选搜索文字，匹配名称与别名"), "kind": map[string]any{"type": "string", "enum": []string{"character", "prop", "scene"}}, "page": map[string]any{"type": "integer", "minimum": 1}})
	c.add("canvas_read_content", "分页读取节点正文或分镜行文本。分镜续读须同时指定 rowId 和 field。offset/limit 是 Unicode 字符计数；hasMore=false 才表示读到末尾；返回内容可用于精确编辑。", map[string]any{
		"nodeId": str("当前画布节点 ID"), "rowId": str("分镜行 ID，普通正文省略"), "field": map[string]any{"type": "string", "enum": append([]string{"content", "composerContent"}, cloudAgentStoryboardTextFields...)},
		"offset": map[string]any{"type": "integer", "minimum": 0}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 16000},
	}, "nodeId")
	c.add("canvas_search_nodes", "按标题和正文搜索当前画布节点；返回基础索引和新快照。需要编辑时继续精读目标。", map[string]any{
		"includeArchived": map[string]any{"type": "boolean", "description": "默认排除归档节点；查历史资料时设 true"},
		"query":           str("搜索文字，大小写不敏感"), "type": str("可选业务 kind 或底层存储 type，角色卡可用 character"), "offset": map[string]any{"type": "integer", "minimum": 0},
	}, "query")
	c.add("canvas_get_state", cloudAgentToolText("canvas_get_state"), map[string]any{
		"view":             map[string]any{"type": "string", "enum": []string{"catalog", "detail", "references", "edit", "media_versions"}, "description": "默认目录；指定节点默认 detail。media_versions 指定单个媒体 nodeId，返回全部版本（最多30）；references 查关系；edit 才返回 editable/richText"},
		"connections":      map[string]any{"type": "string", "enum": []string{"none", "selected", "incident"}, "description": "默认不返回连线；子图默认 selected；incident 包含所读节点的关联边"},
		"offset":           map[string]any{"type": "integer", "minimum": 0, "description": cloudAgentToolText("parameter_008")},
		"connectionOffset": map[string]any{"type": "integer", "minimum": 0, "description": cloudAgentToolText("parameter_009")},
		"storyboardOffset": map[string]any{"type": "integer", "minimum": 0, "description": cloudAgentToolText("parameter_010")},
		"nodeIds":          map[string]any{"type": "array", "maxItems": 8, "items": str(cloudAgentToolText("parameter_011")), "description": cloudAgentToolText("parameter_012")},
		"focusNodeIds":     map[string]any{"type": "array", "maxItems": 8, "items": str(cloudAgentToolText("parameter_083")), "description": cloudAgentToolText("parameter_084")},
		"depth":            map[string]any{"type": "integer", "minimum": 0, "maximum": 3, "description": cloudAgentToolText("parameter_085")},
		"includeRelated":   map[string]any{"type": "boolean", "description": cloudAgentToolText("parameter_086")},
	})
	c.add("canvas", cloudAgentToolText("canvas"), map[string]any{
		"command": str("命令行：pwd/ls/cat/grep/wc/head/tail/find/help/log/preset 只读；new/dup/mv/rm/edit/sed 与 cat > 写画布；run 按节点字段批量生成并走批次审批。支持 &&、;、换行与 cat/head/tail 管道；rm 任何权限模式都要审批"),
	}, "command")
	c.add("canvas_read_batch_table", cloudAgentToolText("canvas_read_batch_table"), map[string]any{"nodeId": str(cloudAgentToolText("parameter_013")), "offset": map[string]any{"type": "integer", "minimum": 0}}, "nodeId")
}

// addMemoryTool adds memory_update when long-term memory is writable for this run.
func (c *cloudAgentToolCompiler) addMemoryTool() {
	str := cloudAgentToolStringSchema
	c.add("memory_update", cloudAgentToolText("memory_update"),
		map[string]any{
			"operations": map[string]any{"type": "array", "minItems": 1, "maxItems": agentMemoryOpsMax, "items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"action":  map[string]any{"type": "string", "enum": []string{"add", "replace", "remove"}},
					"id":      str(cloudAgentToolText("memory_update_id")),
					"section": map[string]any{"type": "string", "enum": []string{model.AgentMemorySectionUser, model.AgentMemorySectionNotes}, "description": cloudAgentToolText("memory_update_section")},
					"text":    map[string]any{"type": "string", "maxLength": agentMemoryEntryMaxRunes, "description": cloudAgentToolText("memory_update_text")},
				},
				"required": []string{"action"}, "additionalProperties": false,
			}},
			"reason": map[string]any{"type": "string", "maxLength": agentMemoryReasonMaxRunes, "description": cloudAgentToolText("memory_update_reason")},
		},
		"operations")
}

// addStoryboardTools adds the storyboard tool plus the independent canvas
// workflow tools (undo/redo, asset binding, model listing) that historically
// registered alongside it.
func (c *cloudAgentToolCompiler) addStoryboardTools(req CloudAgentRequest) {
	c.addStoryboardIndependentTools(req)
	c.addStoryboardPlanTool(req)
}

// addStoryboardPlanTool adds only the storyboard tool itself.
func (c *cloudAgentToolCompiler) addStoryboardPlanTool(req CloudAgentRequest) {
	str := cloudAgentToolStringSchema
	readFields := append([]string{"durationSeconds", "locked", "mediaReview"}, cloudAgentStoryboardTextFields...)
	c.add("storyboard", "read 读取原表及当前状态。先用 ask_user 确认拆镜方案，再用 write_rows 批量写回原表，保留锁定行及产物。split/resplit 供明确要求的旧流程。", map[string]any{
		"action": map[string]any{"type": "string", "enum": []string{"read", "write_rows", "split", "resplit", "update", "lock", "unlock", "set_assets", "add_assets", "remove_assets", "upsert_assets", "set_references", "add_references", "remove_references", "bind_output", "unbind_output"}},
		"nodeId": str("分镜节点 ID"),
		"rowId":  str("单个真实 rowId"), "rowIds": map[string]any{"type": "array", "maxItems": 100, "uniqueItems": true, "items": str("真实分镜 rowId")},
		"view": map[string]any{"type": "string", "enum": []string{"creative", "summary", "bindings", "full"}}, "mode": map[string]any{"type": "string", "enum": []string{"image", "video"}},
		"offset": map[string]any{"type": "integer", "minimum": 0}, "rows": map[string]any{"type": "integer", "minimum": 1, "maximum": 100},
		"fields":           map[string]any{"type": "array", "minItems": 1, "maxItems": len(readFields), "uniqueItems": true, "items": map[string]any{"type": "string", "enum": readFields}},
		"missingAnyFields": map[string]any{"type": "array", "minItems": 1, "maxItems": len(readFields), "uniqueItems": true, "items": map[string]any{"type": "string", "enum": readFields}},
		"request":          map[string]any{"type": "string", "maxLength": 4000, "description": "resplit 的修改意见，尽量使用用户原话"},
		"shotCount":        map[string]any{"type": "integer", "minimum": 0, "maximum": 100}, "shotDurationSeconds": map[string]any{"type": "integer", "minimum": 0, "maximum": 60},
		"selectionId": str("model_list 返回的一次性系统模型选择凭证"), "logicalModelId": str("系统逻辑模型 ID"), "channelId": str("系统渠道 ID"), "channelModelKey": str("系统渠道模型键"),
		"operationId": map[string]any{"type": "string", "minLength": 8, "maxLength": 128}, "operationIds": map[string]any{"type": "array", "minItems": 1, "maxItems": 20, "uniqueItems": true, "items": map[string]any{"type": "string", "minLength": 8, "maxLength": 128}}, "storyboardRevision": str("read 返回的表级版本"),
		"updates":      map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "items": map[string]any{"type": "object", "properties": map[string]any{"rowId": str("真实镜头 ID"), "patch": cloudAgentStoryboardPatchSchema()}, "required": []string{"rowId", "patch"}, "additionalProperties": false}},
		"newRows":      map[string]any{"type": "array", "minItems": 1, "maxItems": maxCloudAgentStoryboardRows, "items": cloudAgentStoryboardRowSchema()},
		"removeRowIds": map[string]any{"type": "array", "minItems": 1, "maxItems": maxCloudAgentStoryboardRows, "uniqueItems": true, "items": str("已确认可删除的末尾镜头 ID")},
		"patch":        cloudAgentStoryboardPatchSchema(), "assets": cloudAgentStoryboardAssetsSchema(), "references": map[string]any{"type": "array", "maxItems": 100, "items": str("画布节点 ID 或唯一名称")}, "referenceNodeIds": map[string]any{"type": "array", "maxItems": 100, "items": str("画布节点 ID")},
		"outputMode": map[string]any{"type": "string", "enum": []string{"image", "video"}}, "outputNodeId": str("绑定或解除产物时的节点 ID"),
	}, "action", "nodeId")
	if req.readOnlyProfile {
		cloudAgentReadOnlyStoryboardSchema(c.tools[len(c.tools)-1])
	}
}

// addStoryboardIndependentTools adds the tools that registered alongside the
// storyboard tool but do not depend on it: undo/redo, asset binding and the
// model catalog. 分镜表开关关闭时它们必须照常提供。
func (c *cloudAgentToolCompiler) addStoryboardIndependentTools(req CloudAgentRequest) {
	str := cloudAgentToolStringSchema
	if req.readOnlyProfile {
		return
	}
	for _, name := range []string{"canvas_undo", "canvas_redo"} {
		c.add(name, "撤销或重做本次运行的最新画布变更；画布有后续修改时返回冲突。已提交生成任务和费用不可撤销。", map[string]any{})
	}
	c.add("shortplay_asset", cloudAgentToolText("shortplay_asset"), cloudAgentShortplayAssetSchema(), "action")
	c.add("canvas_bind_asset", "用当前用户素材库的 assetId 替换匹配类型节点的内容；先读取画布并查询素材，不接受任意 URL。运行中的生成节点不能替换。", map[string]any{"nodeId": str("目标节点 ID"), "assetId": str("素材库 ID")}, "nodeId", "assetId")
	c.add("model_list", cloudAgentToolText("model_list")+" 分镜可传 storyboardRowIds 批量查询；相同实际输入能力合并为一份模型列表，逐行返回问题。", map[string]any{"mode": map[string]any{"type": "string", "enum": cloudAgentGenerationModeNames()}, "referenceNodeIds": map[string]any{"type": "array", "maxItems": 16, "items": str(cloudAgentToolText("parameter_045"))}, "storyboardNodeId": str("分镜表节点 ID，与 storyboardRowId 或 storyboardRowIds 同时传入，输入从行读取"), "storyboardRowId": str("分镜行 ID"), "storyboardRowIds": map[string]any{"type": "array", "minItems": 1, "maxItems": 100, "uniqueItems": true, "items": map[string]any{"type": "string", "minLength": 1}}})
}

// addCanvasWriteTools adds character, batch table, canvas ops and arrange tools.
func (c *cloudAgentToolCompiler) addCanvasWriteTools(req CloudAgentRequest) {
	str := cloudAgentToolStringSchema
	c.add("canvas_create_character", "把就绪图片打包成角色卡并保存媒体来源；自动分配节点 ID 和位置。可分别指定定妆主图和三视图，单图时明确复用。按权限审批。已有同名卡先复用；definition 只填有依据的设定。", cloudAgentCharacterCreateSchema(), "name")
	c.add("canvas_edit_batch_table", cloudAgentToolText("canvas_edit_batch_table"), map[string]any{
		"nodeId":       str(cloudAgentToolText("parameter_013")),
		"action":       map[string]any{"type": "string", "enum": []string{"append", "update", "remove", "set_operation", "set_concurrency", "add_reference_column", "remove_reference_column", "set_global_prompt"}},
		"rowId":        str(cloudAgentToolText("parameter_054")),
		"patch":        cloudAgentBatchTablePatchSchema(),
		"operation":    map[string]any{"type": "string", "enum": []string{"try_on", "creative"}},
		"concurrency":  map[string]any{"type": "integer", "enum": []int{1, 5, 10}},
		"globalPrompt": str(cloudAgentToolText("parameter_055")),
	}, "nodeId", "action")
	opProperties := map[string]any{
		"type":         map[string]any{"type": "string", "enum": []string{"add_node", "update_node", "delete_node", "duplicate_node", "set_parent", "replace_text", "reorder_nodes", "reorder_rows", "use_media_version", "extract_media_version"}},
		"versionId":    str("media_versions 返回的版本 id"),
		"nodeId":       str("extract_media_version 新节点 ID"),
		"id":           str(cloudAgentToolText("parameter_057")),
		"nodeType":     map[string]any{"type": "string", "enum": cloudAgentAddNodeTypeNames(req.StoryboardDisabled)},
		"title":        str(cloudAgentToolText("parameter_058")),
		"content":      str(cloudAgentToolText("parameter_059")),
		"patch":        cloudAgentPatchSchema(),
		"sourceNodeId": str("复制来源节点；id 是副本的新 ID"),
		"parentId":     str("父容器 ID；空字符串表示脱离容器"),
		"match":        map[string]any{"type": "string", "minLength": 1, "maxLength": 16000},
		"replacement":  map[string]any{"type": "string", "maxLength": 16000},
		"nodeIds":      map[string]any{"type": "array", "maxItems": 2048, "items": map[string]any{"type": "string"}},
		"rowIds":       map[string]any{"type": "array", "maxItems": 2048, "items": map[string]any{"type": "string"}},
	}
	opItem := map[string]any{
		"type":                 "object",
		"properties":           opProperties,
		"required":             []string{"type", "id"},
		"additionalProperties": false,
		"oneOf": []map[string]any{
			{"properties": map[string]any{"type": map[string]any{"const": "add_node"}}, "required": []string{"nodeType"}},
			{"properties": map[string]any{"type": map[string]any{"const": "update_node"}}, "required": []string{"patch"}},
			{"properties": map[string]any{"type": map[string]any{"const": "delete_node"}}},
			{"properties": map[string]any{"type": map[string]any{"const": "duplicate_node"}}, "required": []string{"sourceNodeId"}},
			{"properties": map[string]any{"type": map[string]any{"const": "set_parent"}}, "required": []string{"parentId"}},
			{"properties": map[string]any{"type": map[string]any{"const": "replace_text"}}, "required": []string{"match", "replacement"}},
			{"properties": map[string]any{"type": map[string]any{"const": "reorder_nodes"}}, "required": []string{"nodeIds"}},
			{"properties": map[string]any{"type": map[string]any{"const": "reorder_rows"}}, "required": []string{"rowIds"}},
			{"properties": map[string]any{"type": map[string]any{"const": "use_media_version"}}, "required": []string{"versionId"}},
			{"properties": map[string]any{"type": map[string]any{"const": "extract_media_version"}}, "required": []string{"versionId", "nodeId"}},
		},
	}
	c.add("canvas_apply_ops", cloudAgentToolText("canvas_apply_ops"), map[string]any{"ops": map[string]any{"type": "array", "maxItems": 20, "items": opItem}}, "ops")
}

// addGenerationTools adds media generation and background batch tools.
func (c *cloudAgentToolCompiler) addGenerationTools() {
	str := cloudAgentToolStringSchema
	c.add("generate_media", cloudAgentToolText("generate_media"), map[string]any{
		"intent":           map[string]any{"type": "string", "enum": []string{"create", "new_version"}, "description": "默认 create；已有媒体须明确 new_version，在原节点生成新版本，期间旧版可用；成功自动采用，期间用户手动换过版本时只进历史，回执给 versionId 与 adopted。原任务未完成、接单未知或待保存时先恢复原任务，不重付生成"},
		"storyboardNodeId": str("分镜表节点 ID；分镜模式不传 prompt、引用和时长，由服务端读取行字段"), "storyboardRowId": str("分镜行 ID，与 storyboardNodeId 同时传入"),
		"mode": map[string]any{"type": "string", "enum": cloudAgentGenerationModeNames()}, "prompt": str(cloudAgentToolText("parameter_070")),
		"selectionId": str(cloudAgentToolText("model_selection_id")), "logicalModelId": str(cloudAgentToolText("parameter_071")), "channelId": str(cloudAgentToolText("parameter_038")), "channelModelKey": str(cloudAgentToolText("parameter_039")),
		"durationSeconds": map[string]any{"type": "integer", "minimum": 0}, "size": str(cloudAgentToolText("parameter_074")), "quality": str(cloudAgentToolText("parameter_075")), "imageResolution": str("图片模型的分辨率档位，与模型目录一致"), "videoGenerateAudio": map[string]any{"type": "boolean", "description": cloudAgentToolText("parameter_076")},
		"nodeId": str(cloudAgentToolText("parameter_078")), "title": str(cloudAgentToolText("parameter_079")), "sourceNodeId": str(cloudAgentToolText("parameter_080")), "referenceNodeIds": map[string]any{"type": "array", "maxItems": 16, "items": str(cloudAgentToolText("parameter_081"))}, "referenceTransientIds": map[string]any{"type": "array", "maxItems": 4, "items": str(cloudAgentToolText("parameter_082"))},
	}, "mode")
}
