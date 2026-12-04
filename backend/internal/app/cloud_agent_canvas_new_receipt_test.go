package app

// A7 new 回执投影验收：显式值、标题与整份 document.Render 都不进 Agent 回执；
// 服务端默认值报值并截断 60 rune；统一出口递归投影 program 的 steps。
// 这些用例全部从 model-facing 出口取数，确认 agent 通道与入口同形，
// 同时断言内部对象没有被就地改写（SSE / 落库断言仍拿到完整结果）。

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"yingce/backend/internal/canvascommand/execute"
	"yingce/backend/internal/canvascommand/facade"
)

func canvasNewReceiptViaModelOutlet(t *testing.T, command string) (map[string]any, execute.Receipt) {
	t.Helper()
	s, _ := canvasCommandFixture(t)
	state := &cloudAgentRuntime{
		Request:    CloudAgentRequest{CanvasID: "agent-canvas", PermissionMode: "auto"},
		CanvasRead: &cloudAgentCanvasReadLedger{Version: cloudAgentReadFreshnessVersion, Revision: 1},
	}
	policy, err := s.RuntimePolicy()
	if err != nil {
		t.Fatal(err)
	}
	adapter := &canvasCommandAdapter{
		repo: s.repo, state: state, userID: "user", canvasID: "agent-canvas",
		policy: policy, services: []*Service{s},
	}
	call := canvasCommandCall(t, command, "")
	receipt, _, err := facade.New(adapter.container()).Execute(
		context.Background(), canvasCommandRuntimeFor("user", state), toFacadeCall(call), nil)
	if err != nil {
		t.Fatalf("canvas 命令执行失败：%v", err)
	}
	modelFacing, ok := cloudAgentScrubModelToolResult(&cloudAgentRuntime{}, "canvas", receipt).(map[string]any)
	if !ok {
		t.Fatalf("统一出口没有返回 map 回执：%#v", modelFacing)
	}
	return modelFacing, receipt
}

func canvasNewReceiptNames(t *testing.T, model map[string]any, key string) []string {
	t.Helper()
	items, ok := model[key].([]string)
	if !ok {
		t.Fatalf("%s 不是字符串清单：%#v", key, model[key])
	}
	return items
}

func TestCanvasNewReceiptHidesExplicitValuesAndFullRender(t *testing.T) {
	const secret = "一只赤狐站在雪山上"
	model, receipt := canvasNewReceiptViaModelOutlet(t,
		"new text 赤狐 --prompt <<'EOF'\n"+secret+"\nEOF")
	blob, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(blob), secret) {
		t.Fatalf("显式 prompt 正文回显进 agent 回执：%s", blob)
	}
	if strings.Contains(string(blob), canvasNewReceiptMarker) {
		t.Fatalf("内部字段信封泄漏进 agent 回执：%s", blob)
	}
	written := canvasNewReceiptNames(t, model, "writtenFields")
	if len(written) == 0 {
		t.Fatal("显式 prompt 应进 writtenFields")
	}
	for _, name := range written {
		if strings.Contains(name, "=") || strings.Contains(name, secret) {
			t.Fatalf("writtenFields 只能报字段名：%q", name)
		}
		if name == "title.txt" || name == "title" {
			t.Fatalf("标题不应进清单：%q", name)
		}
	}
	// 整份渲染正文的字段标题/空白模板不出现；output 只剩 path 首行。
	output, _ := model["output"].(string)
	if strings.Contains(output, "\n") || !strings.HasPrefix(output, "已创建 ./") {
		t.Fatalf("output 只能是含 path 的首行：%q", output)
	}
	// path 继续接管 nodeId：path 里的末段就是括号里的 ID，回执不再另发 nodeId 字段。
	pathNodeID := strings.TrimPrefix(strings.Fields(output)[1], "./")
	if index := strings.Index(pathNodeID, "（"); index >= 0 {
		pathNodeID = pathNodeID[:index]
	}
	pathNodeID = strings.Trim(pathNodeID, "/")
	if !strings.Contains(output, "（"+pathNodeID+"）") {
		t.Fatalf("path 必须继续接管 nodeId 不变量：%q", output)
	}
	// 只投影，不原地改：内部回执仍带完整信封，供 SSE / 断言消费。
	if !strings.Contains(receipt.Output, canvasNewReceiptMarker) {
		t.Fatal("统一出口原地改写了内部结果")
	}
	for _, token := range []string{"snapshotHash", "revision"} {
		if strings.Contains(strings.ToLower(string(blob)), strings.ToLower(token)) {
			t.Fatalf("模型面出现令牌 %q：%s", token, blob)
		}
	}
}

func TestCanvasNewReceiptDefaultFieldsTruncatedAt60Runes(t *testing.T) {
	long := strings.Repeat("默认值正文", 40)
	internal := execute.Receipt{
		Output: "已创建 ./image-9（image-9）\n" + canvasNewReceiptMarker +
			`{"fields":[{"name":"prompt.txt","explicit":true},` +
			`{"name":"aspectRatio.txt","value":"` + long + `"},` +
			`{"name":"title.txt","value":"不该出现的标题"}]}`,
		Summary: "已执行 1 步画布程序",
	}
	model := cloudAgentModelToolResult("canvas", internal).(map[string]any)
	if _, exists := model["writtenFields"]; !exists {
		t.Fatal("writtenFields 缺失")
	}
	if got := canvasNewReceiptNames(t, model, "writtenFields"); len(got) != 1 || got[0] != "prompt.txt" {
		t.Fatalf("显式字段清单不符：%v", got)
	}
	defaults := canvasNewReceiptNames(t, model, "defaultFields")
	if len(defaults) != 1 || !strings.HasPrefix(defaults[0], "aspectRatio.txt=") {
		t.Fatalf("默认字段清单不符：%v", defaults)
	}
	want := "aspectRatio.txt=" + string([]rune(long)[:canvasNewFieldReceiptRunes]) + "..."
	if defaults[0] != want {
		t.Fatalf("默认值截断不符：got %q runes=%d want %q", defaults[0], utf8.RuneCountInString(defaults[0]), want)
	}
	blob, _ := json.Marshal(model)
	if strings.Contains(string(blob), "title.txt") || strings.Contains(string(blob), long) {
		t.Fatalf("标题或未截断值泄漏：%s", blob)
	}
}

func TestCanvasNewReceiptProgramStepsProjected(t *testing.T) {
	model, _ := canvasNewReceiptViaModelOutlet(t,
		"new text 甲 --prompt 第一段秘密 && new text 乙 --prompt 第二段秘密")
	steps, ok := model["steps"].([]any)
	if !ok || len(steps) != 2 {
		t.Fatalf("批量回执 steps 形状不符：%#v", model["steps"])
	}
	for index, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("step[%d] 不是 map：%#v", index, raw)
		}
		if step["status"] != "ok" {
			t.Fatalf("step[%d] 状态 %v：%v", index, step["status"], step["error"])
		}
		if len(canvasNewReceiptNames(t, step, "writtenFields")) == 0 {
			t.Fatalf("step[%d] 缺 writtenFields：%#v", index, step)
		}
		if output, _ := step["output"].(string); strings.Contains(output, "秘密正文") {
			t.Fatalf("step[%d] 回显显式值：%q", index, output)
		}
	}
	blob, _ := json.Marshal(model)
	for _, secret := range []string{"第一段秘密正文", "第二段秘密正文"} {
		if strings.Contains(string(blob), secret) {
			t.Fatalf("批量回执回显显式值 %q：%s", secret, blob)
		}
	}

	// steps[].result 形态（程序批量回执另一条出口）同样递归投影，不能只裁顶层。
	mapReceipt := map[string]any{
		"output": "已创建 ./text-1（text-1）\n" + canvasNewReceiptMarker + `{"fields":[{"name":"content.txt","explicit":true}]}`,
		"steps": []any{map[string]any{
			"status": "ok",
			"result": map[string]any{
				"output": "已创建 ./text-2（text-2）\n" + canvasNewReceiptMarker + `{"fields":[{"name":"content.txt","explicit":true}]}`,
			},
		}},
	}
	projected := cloudAgentModelToolResult("canvas", mapReceipt).(map[string]any)
	projectedSteps, _ := projected["steps"].([]any)
	if len(projectedSteps) != 1 {
		t.Fatalf("map 批量回执 steps 丢失：%#v", projected)
	}
	step, _ := projectedSteps[0].(map[string]any)
	result, _ := step["result"].(map[string]any)
	if len(canvasNewReceiptNames(t, result, "writtenFields")) == 0 {
		t.Fatalf("steps[].result 没有被递归投影：%#v", step)
	}
	if !strings.Contains(mapReceipt["output"].(string), canvasNewReceiptMarker) {
		t.Fatal("map 回执被原地改写")
	}
	other := cloudAgentModelToolResult("canvas_get_state", mapReceipt).(map[string]any)
	if _, ok := other["writtenFields"]; ok {
		t.Fatal("非 canvas 工具不应套用 new 投影规则")
	}
}
