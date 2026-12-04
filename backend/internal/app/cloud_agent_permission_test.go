package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
)

// permissionTestRun 建一个运行（权限 mode），并把画布放在一个已知状态。
func permissionTestRun(t *testing.T, mode string) (*Service, *gorm.DB, *CloudAgentRun) {
	t.Helper()
	s, db, _, _ := creationTestService(t)
	if err := db.Create(&model.CanvasProject{ID: "agent-canvas", UserID: "user", PayloadJSON: `{"nodes":[]}`}).Error; err != nil {
		t.Fatal(err)
	}
	req := agentTestRequest()
	req.PermissionMode = mode
	root, err := s.CreateCloudAgentRun("user", req, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, db, root
}

func permissionAddNodeArgs(t *testing.T, db *gorm.DB, id string) string {
	t.Helper()
	// 令牌退役：写参数只带 ops，不传 snapshotHash；新鲜度由服务端读账本判定，
	// 模型边界不再出现版本令牌，冻结工具执行器也不会收到令牌注入。
	raw, err := json.Marshal(map[string]any{"ops": []map[string]any{{"type": "add_node", "id": id, "nodeType": "text", "title": id, "content": "权限测试"}}})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// permissionWriteTool 返回权限测试写调用使用的工具名：冻结目录里的写画布执行器。
// canvas 命令面在审批准备期会先落画布，无法表达"批准前不得写入"的权限语义。
func permissionWriteTool() string { return "canvas_apply_ops" }

func permissionCanvasHas(t *testing.T, db *gorm.DB, id string) bool {
	t.Helper()
	var canvas model.CanvasProject
	if err := db.First(&canvas, "id = ?", "agent-canvas").Error; err != nil {
		t.Fatal(err)
	}
	return strings.Contains(canvas.PayloadJSON, `"`+id+`"`)
}

func permissionSnapshotAllowed(t *testing.T, s *Service, runID, tool string) bool {
	t.Helper()
	run, _ := agentInterjectionState(t, s, runID)
	snapshot, err := s.PiAgentSnapshot("user", runID, run.LeaseOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range snapshot.Tools {
		if spec.Name == tool {
			return spec.Allowed
		}
	}
	return false
}

func permissionLastToolEvent(state cloudAgentRuntime, callID string) *CloudAgentEvent {
	for i := len(state.Events) - 1; i >= 0; i-- {
		if state.Events[i].Payload["callId"] == callID && strings.HasPrefix(state.Events[i].Type, "tool_") {
			return &state.Events[i]
		}
	}
	return nil
}

func TestCloudAgentPermissionChangeDoesNotGrantNewWrites(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	_, before := agentInterjectionState(t, s, root.ID)
	result, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-1")
	if err != nil || !result.Changed || result.PermissionMode != "auto" {
		t.Fatalf("change permission: %+v %v", result, err)
	}
	_, after := agentInterjectionState(t, s, root.ID)
	if before.Capabilities.DirectoryHash == "" || before.Capabilities.DirectoryHash != after.Capabilities.DirectoryHash {
		t.Fatal("permission change replaced the frozen directory")
	}
	run, state := agentSettleToolStep(t, s, db, root.ID, "write-1", permissionWriteTool(), permissionAddNodeArgs(t, db, "loosen-node"))
	if run.Status == "waiting_approval" || state.Approval != nil {
		t.Fatalf("auto write must not request approval: status=%s", run.Status)
	}
	if !permissionCanvasHas(t, db, "loosen-node") {
		t.Fatal("approved auto write did not reach the canvas")
	}
	if !agentHasEvent(state, "permission_changed") {
		t.Fatal("permission_changed event missing")
	}
}

// 只读是 profile 内部态而非权限模式：冻结目录一旦标记只读，写工具与画布写一律拒绝。
func TestCloudAgentPermissionReadOnlyProfileRejectsWrites(t *testing.T) {
	state := &cloudAgentRuntime{
		Request:      CloudAgentRequest{PermissionMode: "request_approval", readOnlyProfile: true, ContextScope: []string{"canvas"}},
		Capabilities: &AgentCapabilitySnapshot{ReadOnly: true, WriteTools: []string{"canvas_apply_ops"}},
	}
	if cloudAgentRunAllowsTool(state, "canvas_apply_ops") {
		t.Fatal("read-only profile must not allow a write tool")
	}
	write := canvasCommandCall(t, "edit ./submap-1/text-1/content.txt 只读写入", "")
	if !cloudAgentReadOnlyCanvasWrite(state, write) {
		t.Fatal("read-only profile must reject canvas writes at dispatch")
	}
	read := directorTestCall("director-read", map[string]any{"action": "read"})
	writeDirector := directorTestCall("director-write", map[string]any{"action": "create_scene", "template": "empty"})
	if cloudAgentReadOnlyDirectorWrite(state, writeDirector) == false {
		t.Fatal("read-only profile must reject director writes")
	}
	if cloudAgentReadOnlyDirectorWrite(state, read) {
		t.Fatal("read-only profile must still permit director read")
	}
}

// 自动执行改为请求审批：下一次写入生成审批卡。
func TestCloudAgentPermissionAutoToRequestApprovalCreatesApproval(t *testing.T) {
	s, db, root := permissionTestRun(t, "auto")
	agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "request_approval", "perm-1"); err != nil {
		t.Fatal(err)
	}
	run, state := agentSettleToolStep(t, s, db, root.ID, "write-1", permissionWriteTool(), permissionAddNodeArgs(t, db, "approval-node"))
	if run.Status != "waiting_approval" || state.Approval == nil {
		t.Fatalf("request_approval write must create an approval: status=%s", run.Status)
	}
	if permissionCanvasHas(t, db, "approval-node") {
		t.Fatal("write was applied before approval")
	}
}

// 等待审批时切到自动执行：审批卡保留、仍需用户决定；批准后执行，之后的写入不再审批。
func TestCloudAgentPermissionPendingApprovalSurvivesSwitchToAuto(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	run, state := agentSettleToolStep(t, s, db, root.ID, "write-1", permissionWriteTool(), permissionAddNodeArgs(t, db, "pending-node"))
	if run.Status != "waiting_approval" || state.Approval == nil {
		t.Fatalf("expected waiting approval: %s", run.Status)
	}
	approvalID := state.Approval.ID
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-1"); err != nil {
		t.Fatal(err)
	}
	run, state = agentInterjectionState(t, s, root.ID)
	if run.Status != "waiting_approval" || state.Approval == nil || state.Approval.ID != approvalID || state.Approval.Decision != "" {
		t.Fatalf("pending approval must stay untouched: status=%s approval=%+v", run.Status, state.Approval)
	}
	// 未决审批期间推进也不能绕过：工具仍停在审批上。
	if err := advancePiAgentForTest(t, s, root.ID); err != nil {
		t.Fatal(err)
	}
	if permissionCanvasHas(t, db, "pending-node") {
		t.Fatal("switching to auto executed the pending write without approval")
	}
	if err := s.DecideCloudAgentApproval("user", root.ID, approvalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	if err := agentPiExecuteCallForTest(t, s, root.ID, "write-1"); err != nil {
		t.Fatal(err)
	}
	if !permissionCanvasHas(t, db, "pending-node") {
		t.Fatal("approved write did not execute")
	}
	run, state = agentSettleToolStep(t, s, db, root.ID, "write-2", permissionWriteTool(), permissionAddNodeArgs(t, db, "after-node"))
	if run.Status == "waiting_approval" || !permissionCanvasHas(t, db, "after-node") {
		t.Fatalf("write after approval must follow auto mode: status=%s", run.Status)
	}
}

func permissionReason(err error) kernel.ErrorReason {
	var appErr *kernel.AppError
	if errors.As(err, &appErr) {
		return appErr.Reason
	}
	return ""
}

func TestCloudAgentPermissionChangeGuards(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "everything", "perm-bad"); err == nil {
		t.Fatal("invalid mode accepted")
	}
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", ""); err == nil {
		t.Fatal("empty requestId accepted")
	}
	if _, err := s.ChangeCloudAgentPermission("someone-else", root.ID, "auto", "perm-other"); permissionReason(err) != kernel.ReasonNotFound {
		t.Fatalf("other user must get not found: %v", err)
	}
	// 同一 requestId 重放只记一次。
	for i := 0; i < 2; i++ {
		if result, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-same"); err != nil || !result.Changed {
			t.Fatalf("idempotent replay %d: %+v %v", i, result, err)
		}
	}
	_, state := agentInterjectionState(t, s, root.ID)
	if len(state.PermissionChanges) != 1 || state.StartPermissionMode != "request_approval" || state.Request.PermissionMode != "auto" {
		t.Fatalf("replay must record one change: %+v start=%s", state.PermissionChanges, state.StartPermissionMode)
	}
	// 同权限是无操作成功。
	if result, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-noop"); err != nil || result.Changed {
		t.Fatalf("same mode must be a no-op: %+v %v", result, err)
	}
	if err := db.Model(&model.CloudAgentExecution{}).Where("id = ?", root.ID).Update("status", "completed").Error; err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "request_approval", "perm-done"); permissionReason(err) != kernel.ReasonAgentRunFinished {
		t.Fatalf("finished run must be refused with agent_run_finished: %v", err)
	}
}

// subagent 已整体退役：SubagentRuntime 只是检查点里兼容旧 JSON 的历史字段，不再承载权限语义。
// 原"子 run 权限固定"不变量在两态权限里由只读业务边界（agentRunPermissionPermitted）承载：
// 有写工具的画布运行两态可切，platform/drama 只读业务不得由 request_approval 提到 auto。
func TestCloudAgentPermissionRefusesSubagentRun(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	run, state := agentInterjectionState(t, s, root.ID)
	// 残留的 subagent 标记不再固定权限：普通画布运行仍可在两态之间切换。
	state.Subagent = &SubagentRuntime{LinkID: "link", ParentRunID: "parent", ChildRunID: root.ID, DisplayName: "子", RoleLabel: "r", Objective: "o", Depth: 1}
	if err := cloudAgentSave(run, &state); err != nil {
		t.Fatal(err)
	}
	if err := db.Save(run).Error; err != nil {
		t.Fatal(err)
	}
	if result, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-child"); err != nil || !result.Changed {
		t.Fatalf("residual subagent field must not freeze permission: %+v %v", result, err)
	}
	// 真正的边界：只读业务（platform）提权到 auto 必须被拒，且运行状态保持不变。
	platformRun, err := s.CreateCloudAgentRun("user", platformAgentTestRequest(), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeCloudAgentPermission("user", platformRun.ID, "auto", "perm-escalate"); err == nil {
		t.Fatal("read-only business must refuse escalation to auto")
	}
	_, state = agentInterjectionState(t, s, platformRun.ID)
	if state.Request.PermissionMode != "request_approval" {
		t.Fatalf("refused escalation changed permission: %s", state.Request.PermissionMode)
	}
}

// 下一步前多次切换只送一条通知：from 为模型最后知道的权限，to 为最终值；
// 系统提示与缓存键始终按开局权限。
func TestCloudAgentPermissionNoticeCoalescesAndKeepsPromptIdentity(t *testing.T) {
	s, db, root := permissionTestRun(t, "auto")
	_, before := agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	if _, err := s.InterjectCloudAgent("user", root.ID, "msg-1", "继续"); err != nil {
		t.Fatal(err)
	}
	// 两态之间来回切换：多次切换最终只保留一条通知（from 取模型最后已知的 auto）。
	for i, mode := range []string{"request_approval", "auto", "request_approval"} {
		if _, err := s.ChangeCloudAgentPermission("user", root.ID, mode, "perm-"+string(rune('a'+i))); err != nil {
			t.Fatal(err)
		}
	}
	_, state := agentInterjectionState(t, s, root.ID)
	notices := 0
	var notice cloudAgentInterjection
	for _, item := range state.PendingInterjections {
		if item.Source == cloudAgentPermissionSource {
			notices++
			notice = item
		}
	}
	if notices != 1 || !strings.Contains(notice.Text, "从「自动执行」改为「请求审批」") || !strings.HasPrefix(notice.Text, "[系统通知]") {
		t.Fatalf("expected one coalesced notice auto→request_approval: %+v", state.PendingInterjections)
	}
	if state.PendingInterjections[0].ID != "msg-1" {
		t.Fatalf("notice must queue after earlier interjections: %+v", state.PendingInterjections)
	}
	if state.Canonical.SystemPrompt != before.Canonical.SystemPrompt {
		t.Fatal("system prompt changed after permission switch")
	}
	if cloudAgentPromptCacheKey(cloudAgentCacheRequest(&state)) != cloudAgentPromptCacheKey(cloudAgentCacheRequest(&before)) ||
		cloudAgentPromptCacheIdentity(cloudAgentCacheRequest(&state), state.Policy) != cloudAgentPromptCacheIdentity(cloudAgentCacheRequest(&before), before.Policy) {
		t.Fatal("prompt cache identity changed after permission switch")
	}
	// 切回模型已知的权限：通知撤掉。
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-back"); err != nil {
		t.Fatal(err)
	}
	_, state = agentInterjectionState(t, s, root.ID)
	for _, item := range state.PendingInterjections {
		if item.Source == cloudAgentPermissionSource {
			t.Fatalf("switching back to the known mode must drop the notice: %+v", item)
		}
	}
}

// 通知按插话通路送达一次：Pi 用户检查点确认后出队，并发 permission_notice_delivered。
func TestCloudAgentPermissionNoticeDeliveredOnceAtNextStep(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	if _, err := s.InterjectCloudAgent("user", root.ID, "msg-1", "先读完"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-1"); err != nil {
		t.Fatal(err)
	}
	run, state := agentInterjectionState(t, s, root.ID)
	snapshot, err := s.PiAgentSnapshot("user", root.ID, run.LeaseOwner)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.PendingInterjections) != 2 || snapshot.PendingInterjections[1].Source != cloudAgentPermissionSource {
		t.Fatalf("snapshot must carry interjection then notice: %+v", snapshot.PendingInterjections)
	}
	var ids, texts []string
	for _, item := range state.PendingInterjections {
		ids = append(ids, item.ID)
		texts = append(texts, cloudAgentInterjectionContent(item))
	}
	agentPiCheckpointForTest(t, s, root.ID, "", map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": strings.Join(texts, "\n\n")}}}, ids)
	_, state = agentInterjectionState(t, s, root.ID)
	if len(state.PendingInterjections) != 0 || !agentHasEvent(state, "permission_notice_delivered") || !agentHasEvent(state, "user_interjection_delivered") {
		t.Fatalf("notice must be delivered with the interjection: pending=%+v", state.PendingInterjections)
	}
	// 再次重放同一检查点不会重复送达。
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-1"); err != nil {
		t.Fatal(err)
	}
	_, state = agentInterjectionState(t, s, root.ID)
	if len(state.PendingInterjections) != 0 {
		t.Fatal("replayed permission request re-queued the notice")
	}
}

func TestCloudAgentPermissionCatalogDoesNotExpand(t *testing.T) {
	s, _, root := permissionTestRun(t, "request_approval")
	_, before := agentInterjectionState(t, s, root.ID)
	if _, err := s.ChangeCloudAgentPermission("user", root.ID, "auto", "perm-1"); err != nil {
		t.Fatal(err)
	}
	_, after := agentInterjectionState(t, s, root.ID)
	if before.Capabilities.DirectoryHash == "" || before.Capabilities.DirectoryHash != after.Capabilities.DirectoryHash {
		t.Fatal("permission change replaced the frozen directory")
	}
	if !reflect.DeepEqual(cloudAgentToolNames(before.Canonical.Tools), cloudAgentToolNames(after.Canonical.Tools)) {
		t.Fatal("two-state switch changed the frozen tool catalog")
	}
	run, _ := agentStartPiModelStep(t, s, root.ID)
	snapshot, err := s.PiAgentSnapshot("user", root.ID, run.LeaseOwner)
	if err != nil {
		t.Fatal(err)
	}
	// 旧夹具把 canvas_apply_ops / generate_media 当成"不该继承"的退役工具，但 4AI 基座里
	// 它们是 request_approval 画布运行的在册写工具（compileCloudAgentTools 的
	// addCanvasWriteTools / addGenerationTools），并非目录泄漏。随 subagent 整体退役真正
	// 退出名册的是下面两个工具名；冻结目录既不能把它们带回来，也不能丢掉在册写工具。
	var execution string
	for _, message := range snapshot.RunContext {
		if message.Source == agentContextSourceExecution {
			execution = message.Content
		}
	}
	if !strings.Contains(execution, `"permissionMode":"auto"`) {
		t.Fatalf("Worker snapshot does not reflect the changed permission: %q", execution)
	}
	for _, name := range []string{"spawn_subagent", "send_parent_message"} {
		if cloudAgentContainsString(snapshot.ToolCatalog, name) {
			t.Fatalf("worker lifetime catalog inherited retired tool %s", name)
		}
	}
	for _, name := range []string{"canvas", "canvas_apply_ops", "generate_media"} {
		if !cloudAgentContainsString(snapshot.ToolCatalog, name) {
			t.Fatalf("two-state switch dropped active tool %s from the frozen catalog", name)
		}
	}
}

// 收紧到只读后，卡片上的写入已不被允许：批准被明确拒绝且卡片保留，改回权限后仍可批准执行。
func TestCloudAgentPermissionApproveAfterTighteningIsRefused(t *testing.T) {
	s, db, root := permissionTestRun(t, "request_approval")
	agentSettleToolStep(t, s, db, root.ID, "read-1", "canvas_get_state", `{}`)
	run, state := agentSettleToolStep(t, s, db, root.ID, "write-1", permissionWriteTool(), permissionAddNodeArgs(t, db, "pending-node"))
	if run.Status != "waiting_approval" || state.Approval == nil {
		t.Fatalf("expected waiting approval: %s", run.Status)
	}
	approvalID := state.Approval.ID
	// 两态模型下 read_only 已降为内部只读 profile：收紧 = 置 profile 并重编冻结目录，
	// 使卡片上的写调用在决定与执行前共用判据里失去授权。
	setReadOnlyProfile := func(readonly bool) {
		run, current := agentInterjectionState(t, s, root.ID)
		current.Request.readOnlyProfile = readonly
		rebuildFrozenCapabilities(t, s, &current, len(current.Skills) > 0)
		if current.Capabilities != nil {
			current.Capabilities.ReadOnly = readonly
		}
		if err := cloudAgentSave(run, &current); err != nil {
			t.Fatal(err)
		}
		if err := db.Save(run).Error; err != nil {
			t.Fatal(err)
		}
	}
	setReadOnlyProfile(true)
	if err := s.DecideCloudAgentApproval("user", root.ID, approvalID, "approve", ""); permissionReason(err) != kernel.ReasonAgentApprovalNotPermitted {
		t.Fatalf("approve after tightening error = %v", err)
	}
	run, state = agentInterjectionState(t, s, root.ID)
	if run.Status != "waiting_approval" || state.Approval == nil || state.Approval.ID != approvalID || state.Approval.Decision != "" {
		t.Fatalf("refused approval must leave the card pending: status=%s approval=%+v", run.Status, state.Approval)
	}
	setReadOnlyProfile(false)
	if err := s.DecideCloudAgentApproval("user", root.ID, approvalID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	if err := agentPiExecuteCallForTest(t, s, root.ID, "write-1"); err != nil {
		t.Fatal(err)
	}
	if !permissionCanvasHas(t, db, "pending-node") {
		t.Fatal("approved write did not execute after restoring permission")
	}
}

// 审批决定与执行前检查共用 cloudAgentCallPermitted：只读下 director 仍列出（仅 read），
// 待批准的 director 写入必须判为不允许，不能“批准后再失败”。
func TestCloudAgentCallPermittedTreatsReadOnlyDirectorWritesAsForbidden(t *testing.T) {
	state := &cloudAgentRuntime{Request: CloudAgentRequest{PermissionMode: "request_approval", readOnlyProfile: true, ContextScope: []string{"canvas"}},
		Capabilities: &AgentCapabilitySnapshot{ReadOnly: true}}
	write := directorTestCall("director-write", map[string]any{"action": "create_scene", "template": "empty"})
	read := directorTestCall("director-read", map[string]any{"action": "read"})
	if cloudAgentCallPermitted(state, write) {
		t.Fatal("read-only profile must not permit a director write")
	}
	if !cloudAgentCallPermitted(state, read) {
		t.Fatal("read-only profile must still permit director read")
	}
	// 解除只读 = 清掉内部只读 profile 标志与冻结目录的 ReadOnly（等价于基线的 read_only→auto）。
	state.Request.readOnlyProfile = false
	state.Capabilities.ReadOnly = false
	if !cloudAgentCallPermitted(state, write) {
		t.Fatal("non-read-only profile must permit a director write")
	}
}
