package app

import (
	"context"
	"errors"

	"yingce/backend/internal/canvas/commands"
	"yingce/backend/internal/canvascommand/facade"
	"yingce/backend/internal/identity"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
	taskmod "yingce/backend/internal/task"
)

// cloudAgentReadTool dispatches read-only tools. Write tools never reach this
// path; director writes are rejected explicitly.
func cloudAgentReadTool(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall, services ...*Service) (any, error) {
	var service *Service
	if len(services) > 0 {
		service = services[0]
	}
	switch call.Function.Name {
	case "canvas_preflight":
		return cloudAgentHandleCanvasPreflight(repo, userID, state, call, services...)
	case "director":
		return cloudAgentReadDirector(repo, userID, state, call)
	case "web_search":
		return cloudAgentReadWebSearch(service, state, call)
	case "plan_update":
		return cloudAgentApplyPlanUpdate(state, call)
	case "ask_user":
		return cloudAgentAskUser(call)
	case "canvas_list_node_types":
		return cloudAgentReadNodeTypes(call)
	case "canvas_list_assets", "shortplay_list_assets":
		if call.Function.Name == "shortplay_list_assets" {
			return cloudAgentListShortplayAssets(repo, userID, state, call)
		}
		return cloudAgentListScopedAssets(repo, userID, state, call)
	case "canvas_read_content", "canvas_search_nodes":
		return cloudAgentContentRead(repo, userID, state.Request.CanvasID, call)
	case "canvas_get_state":
		return cloudAgentReadCanvasState(repo, userID, state, call, services...)
	case "canvas":
		return cloudAgentReadCanvasCommand(repo, userID, state, call, services...)
	case "storyboard":
		return cloudAgentReadStoryboardTool(repo, userID, state, call)
	case "canvas_read_batch_table":
		return cloudAgentReadBatchTable(repo, userID, state, call)
	case "model_list":
		return cloudAgentReadModels(service, userID, state, call)
	case "task_get":
		return cloudAgentReadTask(repo, userID, state, call)
	case "drama_read_episode":
		return cloudAgentReadDramaEpisodeTool(service, userID, state, call)
	}
	return nil, BadAuthRequest("未知工具")
}

// cloudAgentReadDirector 保留 director 只读通道原有的 nil 与写操作守卫；抽成函数只为让
// 主派发函数的圈复杂度留在上限内，行为与内联版本逐条一致。
func cloudAgentReadDirector(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	if state == nil || cloudAgentWriteCall(call) {
		return nil, BadAuthRequest("director 写操作不能走只读通道")
	}
	return cloudAgentDirectorRead(repo, userID, state.Request.CanvasID, call)
}

func cloudAgentReadCanvasCommand(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall, services ...*Service) (any, error) {
	if cloudAgentWriteCall(call) {
		return nil, cloudAgentCanvasCommandReadOnlyError(call)
	}
	adapter := &canvasCommandAdapter{
		service: firstService(services...), repo: repo, state: state,
		userID: userID, canvasID: state.Request.CanvasID, services: services,
	}
	receipt, err := facade.New(adapter.container()).Read(context.Background(), canvasCommandRuntimeFor(userID, state), toFacadeCall(call))
	if err != nil {
		return nil, err
	}
	result, _ := receiptToApp(receipt, nil)
	return result, nil
}

// cloudAgentReadDramaEpisodeTool 把短剧分集读取接到读工具分派上；服务上下文缺失时
// 直接拒绝，避免把 nil 服务传进业务查询。
func cloudAgentReadDramaEpisodeTool(service *Service, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	if service == nil || state == nil {
		return nil, errors.New("短剧分集读取缺少服务上下文")
	}
	return service.cloudAgentReadDramaEpisode(userID, state, call)
}

func cloudAgentReadModels(service *Service, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	if service == nil || state == nil {
		return nil, errors.New("Agent 模型目录工具缺少服务上下文")
	}
	return service.cloudAgentQueryModels(userID, state.Request.CanvasID, call.Function.Arguments)
}

func cloudAgentReadWebSearch(service *Service, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	if service == nil || state == nil || !state.Request.WebSearchEnabled {
		return nil, kernel.Forbidden("本轮未启用联网搜索")
	}
	var args struct {
		Query string `json:"query"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	return service.agentWebSearch(args.Query)
}

func cloudAgentReadNodeTypes(call cloudAgentCall) (any, error) {
	var args struct {
		NodeType string `json:"nodeType"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	return cloudAgentNodeTypesFiltered(args.NodeType)
}

type cloudAgentCanvasStateReadArgs struct {
	View             string   `json:"view"`
	Connections      string   `json:"connections"`
	Offset           int      `json:"offset"`
	ConnectionOffset int      `json:"connectionOffset"`
	NodeIDs          []string `json:"nodeIds"`
	FocusNodeIDs     []string `json:"focusNodeIds"`
	Depth            *int     `json:"depth"`
	IncludeRelated   *bool    `json:"includeRelated"`
	StoryboardOffset int      `json:"storyboardOffset"`
}

func cloudAgentReadCanvasState(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall, services ...*Service) (any, error) {
	var args cloudAgentCanvasStateReadArgs
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	if args.View == "media_versions" {
		return cloudAgentReadMediaVersions(repo, userID, state, args)
	}
	depth, includeRelated, err := cloudAgentCanvasStateDepth(args)
	if err != nil {
		return nil, err
	}
	read, err := cloudAgentCanvasReadView(args.View, args.Connections, len(args.NodeIDs) > 0 || len(args.FocusNodeIDs) > 0, len(args.FocusNodeIDs) > 0)
	if err != nil {
		return nil, err
	}
	canvas, _, doc, err := repo.CanvasDocumentMap(userID, state.Request.CanvasID)
	if err != nil {
		return nil, err
	}
	var delivered []cloudAgentDeliveredNode
	read.revision = &canvas.Revision
	read.delivered = func(node map[string]any, keys []string, whole bool) {
		delivered = append(delivered, cloudAgentDeliveredNode{node, keys, whole})
	}
	if includeRelated {
		depth = 0
	}
	if service := firstService(services...); service != nil {
		read.models = &cloudAgentNodeModels{service: service, repo: repo, userID: userID}
	}
	result, err := cloudAgentCanvasStatePageSelected(repo, userID, state.Request.CanvasID, doc, args.Offset, args.NodeIDs, args.FocusNodeIDs, depth, includeRelated, args.StoryboardOffset, args.ConnectionOffset, 0, read)
	if err != nil {
		return nil, err
	}
	cloudAgentRecordCanvasDelivery(repo, userID, state.Request.CanvasID, state, doc, canvas.Revision, args, read, delivered, result)

	return result, nil
}

func cloudAgentReadMediaVersions(repo *repository.Repository, userID string, state *cloudAgentRuntime, args cloudAgentCanvasStateReadArgs) (any, error) {
	if len(args.NodeIDs) != 1 || len(args.FocusNodeIDs) != 0 || args.Depth != nil || args.Offset != 0 || args.ConnectionOffset != 0 || args.StoryboardOffset != 0 || args.IncludeRelated != nil || args.Connections != "" {
		return nil, BadAuthRequest("media_versions 需要一个 nodeIds，不接收画布分页或连线参数")
	}
	cs := commands.NewService(repo, commands.ServiceOptions{})
	p := identity.Principal{ID: userID, OwnerID: userID, Role: "owner", Scopes: identity.OwnerScopes()}
	page, err := cs.ReadMediaVersions(context.Background(), p, state.Request.CanvasID, args.NodeIDs[0])
	if err != nil {
		return nil, BadAuthRequest(err.Error())
	}
	return map[string]any{"nodeId": args.NodeIDs[0], "mediaVersions": page}, nil
}

// cloudAgentCanvasStateDepth validates paging and subgraph arguments and
// returns the subgraph depth (focus reads default to 1) and includeRelated.
func cloudAgentCanvasStateDepth(args cloudAgentCanvasStateReadArgs) (int, bool, error) {
	depth := 0
	if args.Depth != nil {
		depth = *args.Depth
	}
	if len(args.FocusNodeIDs) > 0 && args.Depth == nil {
		depth = 1
	}
	if args.Offset < 0 || args.ConnectionOffset < 0 || args.StoryboardOffset < 0 {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：offset、connectionOffset、storyboardOffset 必须是非负整数")}
	}
	if len(args.NodeIDs) > 8 || len(args.FocusNodeIDs) > 8 {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：nodeIds 与 focusNodeIds 最多包含8个节点ID")}
	}
	if len(args.NodeIDs) > 0 && len(args.FocusNodeIDs) > 0 {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：nodeIds 与 focusNodeIds 互斥")}
	}
	if depth < 0 || depth > 3 {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：depth 必须是0到3")}
	}
	if len(args.FocusNodeIDs) == 0 && args.Depth != nil {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：depth 只能与 focusNodeIds 一起使用")}
	}
	includeRelated := args.IncludeRelated != nil && *args.IncludeRelated
	if includeRelated && len(args.FocusNodeIDs) == 0 {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：includeRelated 只能与 focusNodeIds 一起使用")}
	}
	if includeRelated && args.Depth != nil {
		return 0, false, &cloudAgentArgumentError{BadAuthRequest("画布读取参数无效：includeRelated 与 depth 不能同时使用")}
	}
	return depth, includeRelated, nil
}

func cloudAgentReadStoryboardTool(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	fields, action, err := storyboardArguments(call)
	if err != nil {
		return nil, err
	}
	if action != "read" {
		return nil, BadAuthRequest("此路径只接受 storyboard.read")
	}
	result, readErr := cloudAgentReadStoryboard(repo, userID, state.Request.CanvasID, storyboardCallFields(call, fields, "operationIds", "nodeId", "view", "mode", "offset", "rows", "rowIds", "fields", "missingAnyFields"))
	if resultMap, ok := result.(map[string]any); ok && fields["view"] == nil && fields["fields"] == nil {
		resultMap["markdown"] = cloudAgentStoryboardMarkdown(resultMap)
	}
	return result, readErr
}

func cloudAgentReadBatchTable(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	var args struct {
		NodeID string `json:"nodeId"`
		Offset int    `json:"offset"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	if err := validateCloudAgentID(args.NodeID, "批量创作表节点ID", 80); err != nil || args.Offset < 0 {
		return nil, BadAuthRequest("批量创作表节点ID或分页参数无效")
	}
	_, _, doc, err := repo.CanvasDocumentMap(userID, state.Request.CanvasID)
	if err != nil {
		return nil, err
	}
	if _, _, _, _, err := batchTableNodeFromDocument(doc, args.NodeID); err != nil {
		return nil, err
	}
	view, err := cloudAgentCanvasState(repo, userID, state.Request.CanvasID, doc, 0, []string{args.NodeID}, args.Offset)
	if err != nil {
		return nil, err
	}
	return cloudAgentBatchTableReadResult(view, args.NodeID)
}

func cloudAgentReadTask(repo *repository.Repository, userID string, state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	var args struct {
		TaskID string `json:"taskId"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, cloudAgentJSONArgumentError(err)
	}
	task, err := taskmod.New(repo).Query(context.Background(), userID, args.TaskID)
	if err != nil {
		return nil, err
	}
	scope := agentBusinessScope(state.Request)
	if task.ProjectID != scope.ID || (state.Context != nil && !cloudAgentTaskHasScope(repo, userID, scope, task)) {
		return nil, BadAuthRequest("不能读取其他业务对象的任务")
	}
	result := cloudAgentTaskDiagnostic(repo, task)
	result["status"] = task.Status
	result["text"] = truncateRunes(taskResultText(task.ResultJSON), 4000)
	return result, nil
}

func cloudAgentTaskHasScope(repo *repository.Repository, userID string, scope AgentBusinessScope, task *model.Task) bool {
	if task.AgentRunID != "" {
		run, err := repo.CloudAgent(userID, task.AgentRunID)
		if err != nil {
			return false
		}
		state, err := cloudAgentDecode(run)
		return err == nil && agentBusinessScope(state.Request) == scope
	}
	if scope.Type != "canvas" {
		return false
	}
	binding, err := repo.CanvasTaskBinding(task.ID)
	return err == nil && binding.OwnerID == userID && binding.CanvasID == scope.ID
}

type cloudAgentDeliveredNode struct {
	node  map[string]any
	keys  []string
	whole bool
}

func cloudAgentRecordCanvasDelivery(repo *repository.Repository, userID, canvasID string, state *cloudAgentRuntime, doc map[string]any, revision int64, args cloudAgentCanvasStateReadArgs, read cloudAgentCanvasReadOptions, delivered []cloudAgentDeliveredNode, result any) {
	for _, item := range delivered {
		state.CanvasRead = cloudAgentReadLedgerRecordFields(state.CanvasRead, item.node, revision, item.keys)
		if item.whole {
			state.CanvasRead = cloudAgentReadLedgerRecordNode(state.CanvasRead, item.node, revision)
		}
	}
	cloudAgentRecordDeliveredRevisions(repo, userID, canvasID, state.CanvasRead, delivered)
	body, _ := result.(map[string]any)
	if read.Connections == "incident" && body["hasMoreConnections"] != true && args.ConnectionOffset == 0 {
		ids := map[string]bool{}
		for _, item := range delivered {
			ids[stringValue(item.node["id"])] = true
		}
		state.CanvasRead = cloudAgentReadLedgerRecordEdges(state.CanvasRead, doc, revision, ids)
	}
	// ID uniqueness depends on the complete delivered ID set, independently of
	// whether authored fields were hidden. An empty canvas is a complete set too.
	completeIDs := read.View == "edit" && args.Offset == 0 && body["hasMore"] != true &&
		len(creationMaps(body["nodes"])) == len(creationMaps(doc["nodes"]))
	if completeIDs {
		recordCloudAgentCanvasIDs(state, doc, revision)
	}
	wholeCanvas := completeIDs && len(delivered) == len(creationMaps(doc["nodes"]))
	for _, item := range delivered {
		wholeCanvas = wholeCanvas && item.whole
	}
	if wholeCanvas && state.CanvasRead != nil {
		nodes, parseErr := creationObjects(doc["nodes"])
		if parseErr == nil {
			if state.CanvasRead.Globals == nil {
				state.CanvasRead.Globals = map[string]string{}
			}
			state.CanvasRead.Globals[cloudAgentReadSetGlobalLayoutAll], _ = cloudAgentReadSetGlobalHash(doc, cloudAgentReadSetGlobalLayoutAll, nodes)
			state.CanvasRead.AllEdges = read.Connections == "incident" && body["hasMoreConnections"] != true && args.ConnectionOffset == 0
		}
	}
}

func recordCloudAgentCanvasIDs(state *cloudAgentRuntime, doc map[string]any, revision int64) {
	nodes, err := creationObjects(doc["nodes"])
	if err != nil {
		return
	}
	if state.CanvasRead == nil || state.CanvasRead.Version != cloudAgentReadFreshnessVersion {
		state.CanvasRead = &cloudAgentCanvasReadLedger{Version: cloudAgentReadFreshnessVersion, Revision: revision, Partial: true}
	}
	if state.CanvasRead.Globals == nil {
		state.CanvasRead.Globals = map[string]string{}
	}
	state.CanvasRead.Globals[cloudAgentReadSetGlobalIDUniqueness], _ = cloudAgentReadSetGlobalHash(doc, cloudAgentReadSetGlobalIDUniqueness, nodes)
}
