package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"yingce/backend/internal/repository"
)

// handoff 工作项 B 的第一步：把"模型输出问题"与"权限/状态/上游"分开，并且只加标注不改行为。
func TestCloudAgentToolErrorClass(t *testing.T) {
	canvasRequest := CloudAgentRequest{PermissionMode: "auto", ContextScope: []string{"canvas"}}
	readOnlyRequest := CloudAgentRequest{PermissionMode: "request_approval", readOnlyProfile: true, ContextScope: []string{"canvas"}}
	scopedRequest := CloudAgentRequest{PermissionMode: "auto"} // contextScope 为空：只暴露通用工具
	call := func(name string) cloudAgentCall {
		var c cloudAgentCall
		c.Function.Name = name
		return c
	}

	cases := []struct {
		name          string
		request       CloudAgentRequest
		call          cloudAgentCall
		err           error
		allowed       bool
		wantClass     string
		wantRetryable bool
		wantAction    string
	}{
		{"幻觉工具名", canvasRequest, call("make_coffee"), BadAuthRequest("工具未获本轮权限授权"), false, cloudAgentToolErrorInvalidModelOutput, true, "use_advertised_tools"},
		{"contextScope 为空却调画布工具", scopedRequest, call("canvas_get_state"), BadAuthRequest("工具未获本轮权限授权"), false, cloudAgentToolErrorInvalidModelOutput, true, "use_advertised_tools"},
		{"只读轮里发起生成", readOnlyRequest, call("generate_media"), BadAuthRequest("工具未获本轮权限授权"), false, cloudAgentToolErrorPermission, false, "ask_user"},
		{"参数不符合契约", canvasRequest, call("canvas_get_state"), cloudAgentJSONArgumentError(errors.New("unknown field")), true, cloudAgentToolErrorSchemaError, true, "fix_arguments"},
		{"字段级参数错误", canvasRequest, call("canvas_apply_ops"), cloudAgentFieldError("snapshotHash", "required", "缺 snapshotHash"), true, cloudAgentToolErrorSchemaError, true, "fix_arguments"},
		{"画布已变化", canvasRequest, call("canvas_apply_ops"), cloudAgentSnapshotConflictError("画布已变化"), true, cloudAgentToolErrorStateConflict, true, "reread_canvas"},
		{"上游 5xx", canvasRequest, call("task_get"), providerHTTPError{StatusCode: 503}, true, cloudAgentToolErrorUpstream, true, "report_to_user"},
		{"上游 4xx", canvasRequest, call("task_get"), providerHTTPError{StatusCode: 400}, true, cloudAgentToolErrorUpstream, false, "report_to_user"},
		{"超时", canvasRequest, call("task_get"), context.DeadlineExceeded, true, cloudAgentToolErrorUpstream, true, "report_to_user"},
		{"账号活动任务已满", canvasRequest, call("generate_media"), BadAuthRequest("同时排队或运行的任务最多 5 个，请等待已有任务完成"), true, cloudAgentToolErrorStateConflict, true, "wait_for_generations"},
		{"其它", canvasRequest, call("task_get"), errors.New("说不清"), true, cloudAgentToolErrorUnknown, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			class, retryable, action := cloudAgentToolErrorClass(tc.request, tc.call, tc.err, tc.allowed)
			if class != tc.wantClass || retryable != tc.wantRetryable || action != tc.wantAction {
				t.Fatalf("class=%q retryable=%v action=%q，期望 %q/%v/%q", class, retryable, action, tc.wantClass, tc.wantRetryable, tc.wantAction)
			}
			if label := cloudAgentToolErrorLabel(class); label == "" {
				t.Fatalf("归类 %q 缺少人读标签", class)
			}
		})
	}
}

func TestAgentReferenceMigrationIsNotAnArgumentRepair(t *testing.T) {
	state := &cloudAgentRuntime{Request: CloudAgentRequest{PermissionMode: "auto", ContextScope: []string{"canvas"}}}
	call := cloudAgentCall{ID: "needs-migration"}
	call.Function.Name = "storyboard"
	call.Function.Arguments = `{"nodeId":"board","snapshotHash":"snapshot","action":"set_references","referenceNodeIds":["hero"]}`
	cloudAgentToolResult("run", state, call, nil, cloudAgentReferenceMigrationRequired())
	event := state.Events[len(state.Events)-1]
	detail := event.Payload["result"].(map[string]any)
	if detail["retryable"] != false || detail["requiredAction"] != "complete_reference_migration" {
		t.Fatalf("迁移门禁错误地引导模型改参数重试：%+v", detail)
	}
	if event.Payload["retry"] != nil || len(state.ToolRepairs) != 0 {
		t.Fatalf("迁移门禁进入了参数纠错循环：%+v", event.Payload)
	}
	if detail["reason"] != "reference_migration_required" || detail["parameters"] != nil || strings.Contains(fmt.Sprint(detail["guidance"]), "修正参数后重试") {
		t.Fatalf("迁移门禁仍返回了参数修复建议：%+v", detail)
	}
}

// 归类必须落到工具失败事件上：payload 与回执都要带，界面与诊断包不用再猜。
func TestCloudAgentToolResultCarriesErrorClass(t *testing.T) {
	state := &cloudAgentRuntime{Request: CloudAgentRequest{PermissionMode: "auto", ContextScope: []string{"canvas"}}, Events: []CloudAgentEvent{}}
	var call cloudAgentCall
	call.ID = "call-1"
	call.Function.Name = "canvas_apply_ops"
	call.Function.Arguments = "{}"
	cloudAgentToolResult("run-1", state, call, nil, cloudAgentSnapshotConflictError("画布已变化，本次未写入；请重新读取并重新申请审批"))

	var payload map[string]any
	for _, event := range state.Events {
		if event.Type == "tool_failed" {
			payload = event.Payload
		}
	}
	if payload == nil || payload["errorClass"] != cloudAgentToolErrorStateConflict {
		t.Fatalf("tool_failed 载荷缺少归类：%+v", payload)
	}
	detail, _ := payload["result"].(map[string]any)
	if detail["errorClassLabel"] != "画布状态已变化" || detail["retryable"] != true || detail["requiredAction"] != "reread_canvas" {
		t.Fatalf("回执里的归类字段不对：%+v", detail)
	}
}

// 真机踩到的场景：storyboard 缺 nodeId 时，业务校验抛的是普通 AppError
// （"分镜节点ID、分页参数或每页行数无效"）。按 schema 的 required 判定后必须归成
// schema_error，并给出字段修正提示，而不是落到兜底的 tool_error。
func TestCloudAgentToolResultClassifiesMissingRequiredArguments(t *testing.T) {
	schema := []map[string]any{{"type": "function", "function": map[string]any{
		"name": "storyboard",
		"parameters": map[string]any{
			"type":     "object",
			"required": []any{"nodeId"},
			"properties": map[string]any{
				"nodeId": map[string]any{"type": "string"},
			},
		},
	}}}
	state := &cloudAgentRuntime{Request: CloudAgentRequest{PermissionMode: "request_approval", readOnlyProfile: true, ContextScope: []string{"canvas"}}, Canonical: canonicalAgentRequest{Tools: schema}, Events: []CloudAgentEvent{}}
	var call cloudAgentCall
	call.ID = "call-1"
	call.Function.Name = "storyboard"
	call.Function.Arguments = `{}`
	if missing := cloudAgentMissingRequiredArguments(state.Canonical.Tools, call); len(missing) != 1 || missing[0] != "nodeId" {
		t.Fatalf("必填字段检测 = %v，期望 [nodeId]", missing)
	}
	cloudAgentToolResult("run-1", state, call, nil, BadAuthRequest("分镜节点ID、分页参数或每页行数无效"))

	var payload map[string]any
	for _, event := range state.Events {
		if event.Type == "tool_failed" {
			payload = event.Payload
		}
	}
	if payload == nil {
		t.Fatal("应当记成 tool_failed")
	}
	if payload["errorClass"] != cloudAgentToolErrorSchemaError {
		t.Fatalf("归类 = %v，期望 %s", payload["errorClass"], cloudAgentToolErrorSchemaError)
	}
	detail, _ := payload["result"].(map[string]any)
	if detail["reason"] != "invalid_tool_arguments" || detail["requiredAction"] != "fix_arguments" {
		t.Fatalf("缺少可自纠的参数错误标注：%+v", detail)
	}
	if detail["field"] != "nodeId" {
		t.Fatalf("field = %v，期望 nodeId", detail["field"])
	}
	if _, ok := detail["argumentHints"].(map[string]any); !ok || detail["parameters"] != nil {
		t.Fatalf("必须提供精简字段提示：%+v", detail)
	}
	// 必填字段齐备时不误判：参数没问题就不该被当成契约错误。
	full := call
	full.Function.Arguments = `{"nodeId":"node-1"}`
	if missing := cloudAgentMissingRequiredArguments(state.Canonical.Tools, full); len(missing) != 0 {
		t.Fatalf("字段齐备却报缺字段：%v", missing)
	}
}

// 用户正在编辑的节点挡住 Agent 写入：回执可纠正（retryable）、点名节点，不判死整轮。
func TestAgentNodeLockedReceiptIsCorrectable(t *testing.T) {
	state := &cloudAgentRuntime{Request: CloudAgentRequest{PermissionMode: "auto", ContextScope: []string{"canvas"}}}
	call := cloudAgentCall{ID: "locked-write"}
	call.Function.Name = "canvas_apply_ops"
	call.Function.Arguments = `{"snapshotHash":"snapshot","operations":[]}`
	lease := &repository.CanvasEditLeaseError{Reason: "node_locked", CanvasID: "canvas", NodeID: "hero"}
	cloudAgentToolResult("run", state, call, nil, lease)
	if len(state.Canonical.Messages) == 0 {
		t.Fatal("no tool receipt recorded")
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(state.Canonical.Messages[len(state.Canonical.Messages)-1]["content"].(string)), &receipt); err != nil {
		t.Fatal(err)
	}
	message, _ := receipt["error"].(string)
	if stringValue(receipt["err"]) == "" || !strings.Contains(stringValue(receipt["err"]), "用户正在编辑该节点") || !strings.Contains(stringValue(receipt["err"]), "hero") {
		t.Fatalf("receipt = %#v", receipt)
	}
	if len(receipt) != 1 {
		t.Fatalf("写工具失败只回 err + 短因: %#v", receipt)
	}
	_ = message
	proof := &repository.CanvasEditLeaseError{Reason: "edit_proof_invalid", CanvasID: "canvas", NodeID: "hero"}
	if _, retryable, action := cloudAgentToolErrorClass(state.Request, call, proof, true); retryable || action != "reacquire_edit_lease" {
		t.Fatalf("edit_proof_invalid = %v/%q", retryable, action)
	}
}
