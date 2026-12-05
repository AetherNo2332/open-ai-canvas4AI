package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Migration guards below assert public/runtime contracts. Byte-for-byte source
// locks were removed: legitimate integration changes are covered by behavior
// tests for read authority, approval, prewarm, message delivery and rollback.

// 快照令牌不得进入模型可见面（2026-11-30 用户裁决）。
//
// 本地裁决：读新鲜度的权威在服务端读账本，模型永不携带版本令牌。4AI 走的是相反的
// 形态——读时把整画布 snapshotHash 交给模型、写时回传比对。换代时即使本地账本文件
// 被保护带守住，令牌也可能从工具定义/回执这些别的文件重新渗回模型可见面，届时
// decodeCloudAgentCanvasArgs 会把已退役字段当未声明参数拒绝，模型拿到一个自己无从
// 修复的错误。这条守卫把裁决钉在契约面：工具 schema（运行时 + 离线制品）里不得
// 出现任何快照令牌字段或描述，从源头阻断回流。
func TestModelFacingSurfaceHasNoSnapshotToken(t *testing.T) {
	// 4AI 及历史本地协议里出现过的全部令牌形态；小写匹配，大小写/命名变体一并拦。
	forbidden := []string{
		"snapshothash", "mediaSnapshotHash", "expectedscenehash", "canvassnapshothash",
		"beforesnapshothash", "aftersnapshothash", "snapshot", "版本令牌",
	}
	lower := func(s string) string { return strings.ToLower(s) }
	containsForbidden := func(s string) string {
		for _, token := range forbidden {
			if strings.Contains(lower(s), lower(token)) {
				return token
			}
		}
		return ""
	}
	assertClean := func(label string, blob []byte) {
		t.Helper()
		if token := containsForbidden(string(blob)); token != "" {
			t.Fatalf("%s 的模型可见面出现快照令牌 %q：%s", label, token, string(blob))
		}
	}

	// ① 运行时 scrubber 输出：构造含全部令牌形态的 payload，清洗后必须零命中。
	state := &cloudAgentRuntime{}
	runtimePayload := map[string]any{
		"snapshotHash": "canvas-hash", "beforeSnapshotHash": "old", "afterSnapshotHash": "new",
		"canvasSnapshotHash": "canvas", "mediaSnapshotHash": "media", "expectedSceneHash": "scene",
		"sceneHash": "scene-2", "SnapshotHash": "upper",
		"nested": []any{map[string]any{"snapshotHash": "nested", "ok": 1}},
		"issue":  "stale_snapshot", "field": "snapshotHash", "errorClass": "state_conflict",
		"requiredAction": "reread_canvas", "error": "unknown field snapshotHash",
		"guidance":            "请回传新 snapshotHash",
		"exampleArguments":    map[string]any{"snapshotHash": "<canvas_get_state.snapshotHash>"},
		"retryArgumentsPatch": map[string]any{"snapshotHash": "<storyboard.snapshotHash>"},
	}
	blob, err := json.Marshal(cloudAgentScrubModelToolResult(state, "canvas", runtimePayload))
	if err != nil {
		t.Fatalf("scrubber 输出无法序列化：%v", err)
	}
	assertClean("运行时 scrubber 输出", blob)
	// 非 stale 路径也要递归清洗：嵌套映射、数组、字符串里的令牌字样。
	plainPayload := map[string]any{
		"snapshotHash": "h", "mediaSnapshotHash": "m",
		"nested":   []any{map[string]any{"canvasSnapshotHash": "c", "keep": "ok"}},
		"guidance": "不要回传 snapshotHash 或 stale_snapshot", "output": "revision 3",
	}
	blob, err = json.Marshal(cloudAgentScrubModelToolResult(state, "canvas", plainPayload))
	if err != nil {
		t.Fatalf("scrubber 输出无法序列化：%v", err)
	}
	assertClean("运行时 scrubber 递归输出", blob)
	if len(state.ServerSnapshotHashes) == 0 {
		t.Fatal("scrubber 必须在剥离前静默记录令牌值")
	}

	// ② prompt / 离线制品：模型能读到的静态文本不得出现令牌。
	for _, relative := range [][]string{
		{"agent", "harness", "SYSTEM_POLICY.md"},
		{"agent", "harness", "TOOL_DESCRIPTIONS.md"},
		{"agent", "harness", "TOOL_SCHEMA.json"},
		{"agent", "test", "tool-contracts.test.ts"},
		{"agent", "test", "fixtures", "model-stub.mjs"},
	} {
		path := agentSurfaceArtifactPath(t, relative...)
		stored, readErr := os.ReadFile(path)
		if readErr != nil {
			t.Fatalf("读取模型可见制品 %s 失败：%v", path, readErr)
		}
		assertClean(strings.Join(relative, "/"), stored)
	}

	artifact := backendToolArtifact()
	for _, tool := range artifact.Tools {
		function, _ := tool["function"].(map[string]any)
		name, _ := function["name"].(string)
		blob, marshalErr := json.Marshal(tool)
		if marshalErr != nil {
			t.Fatalf("工具 %s 无法序列化：%v", name, marshalErr)
		}
		assertClean("运行时工具 "+name, blob)
	}

	// ③ 代表性工具回执经 scrubber 后必须零命中：读、画布写、分镜、媒体、批量表、导演。
	receipts := []struct {
		name   string
		result any
	}{
		{"canvas_get_state", map[string]any{"snapshotHash": "h", "mediaSnapshotHash": "m", "output": "revision 3"}},
		{"canvas_apply_ops", map[string]any{"canvasId": "c", "snapshotHash": "h", "beforeSnapshotHash": "b", "summary": "ok"}},
		{"storyboard", map[string]any{"snapshotHash": "h", "storyboardRevision": "r", "rows": []any{}}},
		{"generate_media", map[string]any{"snapshotHash": "h", "taskId": "t", "intent": "new_version"}},
		{"canvas_read_batch_table", map[string]any{"nodeId": "n", "snapshotHash": "h", "rows": []any{}}},
		{"director", map[string]any{"expectedSceneHash": "h", "sceneId": "s", "canvasSnapshotHash": "c"}},
	}
	for _, receipt := range receipts {
		blob, marshalErr := json.Marshal(cloudAgentScrubModelToolResult(&cloudAgentRuntime{}, receipt.name, receipt.result))
		if marshalErr != nil {
			t.Fatalf("回执 %s 无法序列化：%v", receipt.name, marshalErr)
		}
		assertClean("回执 "+receipt.name, blob)
	}
}

// scrubber 必须在剥离前静默记账，且模型那份回执彻底不含令牌字段。
func TestModelSurfaceScrubberRecordsBeforeStripping(t *testing.T) {
	state := &cloudAgentRuntime{}
	receipt := map[string]any{
		"snapshotHash": "canvas-hash", "mediaSnapshotHash": "media-hash",
		"nodes": []any{map[string]any{"id": "n1", "snapshotHash": "nested-hash"}},
	}
	modelFacing := cloudAgentScrubModelToolResult(state, "canvas_get_state", receipt).(map[string]any)
	if _, ok := modelFacing["snapshotHash"]; ok {
		t.Fatalf("模型回执仍带 snapshotHash：%+v", modelFacing)
	}
	if got := state.ServerSnapshotHashes["snapshothash"]; got != "canvas-hash" {
		t.Fatalf("服务端静默记账 = %q，期望 canvas-hash", got)
	}
	if got := state.ServerSnapshotHashes["mediasnapshothash"]; got != "media-hash" {
		t.Fatalf("媒体令牌记账 = %q，期望 media-hash", got)
	}
	if _, ok := receipt["snapshotHash"]; !ok {
		t.Fatal("内部结果不应被就地改写（UI 事件与版本链仍需要原值）")
	}
}

// stale 错误在模型面换成语义提示，不再出现字段名；内部错误类型与事件载荷不变。
func TestModelSurfaceStaleErrorBecomesSemantic(t *testing.T) {
	req := tierAutoRequest()
	state := &cloudAgentRuntime{Request: req, Canonical: canonicalAgentRequest{Tools: cloudAgentTools(req)}}
	call := piAgentTestCall("call-1", "canvas_apply_ops", `{"ops":[]}`)
	cloudAgentToolResult("run", state, call, nil, cloudAgentFieldError("snapshotHash", "stale_snapshot", "画布已变化"))
	if len(state.Canonical.Messages) == 0 {
		t.Fatal("没有生成模型回执")
	}
	raw := state.Canonical.Messages[len(state.Canonical.Messages)-1]["content"].(string)
	if strings.Contains(strings.ToLower(raw), "snapshot") {
		t.Fatalf("stale 回执仍带令牌字样：%s", raw)
	}
	var receipt map[string]any
	if err := json.Unmarshal([]byte(raw), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt["err"] != "目标内容已被其他改动更新，请重新读取后重试" {
		t.Fatalf("stale 回执缺少语义提示：%+v", receipt)
	}
	if _, ok := receipt["requiredAction"]; ok {
		t.Fatalf("写工具失败回执只保留 err 与短因：%+v", receipt)
	}
}

// 令牌只注入执行用 clone：不改 state.Calls、不改审批 CallHash；无记录时给语义错误。
func TestDispatchTokenInjectionUsesCloneOnly(t *testing.T) {
	var call cloudAgentCall
	call.ID = "call-1"
	call.Function.Name = "canvas_build_board"
	call.Function.Arguments = `{"storyboardNodeId":"board"}`
	original := call
	callHash := cloudAgentApprovalCallHash(call)

	state := &cloudAgentRuntime{ServerSnapshotHashes: map[string]string{"snapshothash": "recorded"}}
	execCall, err := cloudAgentCallWithServerToken(state, call)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(execCall.Function.Arguments, `"snapshotHash":"recorded"`) {
		t.Fatalf("执行用 clone 未注入令牌：%s", execCall.Function.Arguments)
	}
	if call.Function.Arguments != original.Function.Arguments {
		t.Fatal("注入污染了传入的 call")
	}
	if cloudAgentApprovalCallHash(call) != callHash {
		t.Fatal("注入改变了审批 CallHash")
	}

	empty := &cloudAgentRuntime{}
	if _, err := cloudAgentCallWithServerToken(empty, call); err == nil {
		t.Fatal("服务端没有记录时必须返回语义错误")
	} else if strings.Contains(strings.ToLower(err.Error()), "snapshot") {
		t.Fatalf("语义错误出现令牌字段名：%v", err)
	} else if cloudAgentSafeToolError(err) != cloudAgentRereadTargetMessage {
		t.Fatalf("语义错误文案不符：%q", cloudAgentSafeToolError(err))
	}
}

// canvas 命令面的新鲜度只由服务端读账本判定，且 gate.RejectModelTokens 拒绝任何
// 版本令牌；它不得出现在服务端注入表内，注入函数对它必须是 no-op。
func TestCanvasCommandFaceHasNoServerTokenInjection(t *testing.T) {
	if _, ok := cloudAgentServerTokenArgKeys["canvas"]; ok {
		t.Fatal("canvas 命令面不得出现在服务端令牌注入表内")
	}

	call := cloudAgentCall{ID: "canvas-call"}
	call.Function.Name = "canvas"
	call.Function.Arguments = `{"command":"edit ./submap-1/text-1/content.txt 写命令"}`
	// 即便服务端记有令牌，canvas 写调用也不得被塞入快照令牌。
	state := &cloudAgentRuntime{ServerSnapshotHashes: map[string]string{"snapshothash": "must-not-appear"}}
	execCall, err := cloudAgentCallWithServerToken(state, call)
	if err != nil {
		t.Fatalf("canvas 命令面不应需要令牌记账：%v", err)
	}
	if execCall.Function.Arguments != call.Function.Arguments {
		t.Fatalf("canvas 执行调用被注入令牌：%s", execCall.Function.Arguments)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(execCall.Function.Arguments), &args); err != nil {
		t.Fatal(err)
	}
	for key := range args {
		if strings.Contains(strings.ToLower(key), "snapshot") {
			t.Fatalf("canvas 参数出现版本令牌字段：%s", key)
		}
	}
	// 无记账记录时同样必须是 no-op，不能返回"先读目标再提交"的令牌语义错误。
	if _, err := cloudAgentCallWithServerToken(&cloudAgentRuntime{}, call); err != nil {
		t.Fatalf("canvas 命令面无令牌记录时不应报错：%v", err)
	}
}

// agentSurfaceArtifactPath 定位模型可见制品（相对 worktree 根目录）。
func agentSurfaceArtifactPath(t *testing.T, relative ...string) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller 失败，无法定位模型可见制品")
	}
	parts := append([]string{filepath.Dir(thisFile), "..", "..", ".."}, relative...)
	return filepath.Join(parts...)
}
