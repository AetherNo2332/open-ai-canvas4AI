package app

import (
	"context"
	"strings"
	"testing"

	"yingce/backend/internal/canvascommand/facade"
)

// 管道在低层只读原子函数处 fail-closed：它只编译管道、不执行过滤，
// 静默返回全文比报错更危险。
func TestCanvasCommandPipelineFailClosedAtAtomicRead(t *testing.T) {
	s, _ := canvasCommandFixture(t)
	state := &cloudAgentRuntime{Request: CloudAgentRequest{CanvasID: "agent-canvas"}}
	adapter := &canvasCommandAdapter{
		repo: s.repo, state: state, userID: "user", canvasID: "agent-canvas", services: []*Service{s},
	}
	call := canvasCommandCall(t, "cat ./submap-1/text-1/content.txt | head -1", "")
	out, err := adapter.Read(context.Background(), toFacadeCall(call))
	if err == nil {
		t.Fatalf("原子读路径不得静默消费管道，实际回执 %v", out)
	}
	if !strings.Contains(err.Error(), "管道") {
		t.Fatalf("错误必须指出管道未消费：%v", err)
	}
}

// 主链路的管道必须真实消费：cat 交付全文后过滤段只输出第一行。
func TestCanvasCommandPipelineConsumedThroughFacade(t *testing.T) {
	s, _ := canvasCommandFixture(t)
	state := &cloudAgentRuntime{Request: CloudAgentRequest{CanvasID: "agent-canvas"}}
	adapter := &canvasCommandAdapter{
		repo: s.repo, state: state, userID: "user", canvasID: "agent-canvas", services: []*Service{s},
	}
	call := canvasCommandCall(t, "cat ./submap-1/text-1/content.txt | head -n 0", "")
	receipt, _, err := facade.New(adapter.container()).Execute(
		context.Background(), canvasCommandRuntimeFor("user", state), toFacadeCall(call), nil)
	if err != nil {
		t.Fatal(err)
	}
	// head -0 必须把全文裁成空：若管道被静默忽略，输出仍是「窗边的猫」。
	if receipt.Output != "" {
		t.Fatalf("管道必须真实消费上一段输出：%q", receipt.Output)
	}
	if len(receipt.Steps) != 2 || receipt.Steps[1].Name != "head" || receipt.Steps[1].Status != "ok" {
		t.Fatalf("过滤段必须有独立回执：%+v", receipt.Steps)
	}
}

// heredoc 的三个挂载面都由 4AI 词法层切分：cat >、edit <字段文件>、new --prompt。
func TestCanvasCommandHeredocMountingSurfaces(t *testing.T) {
	editCommand := "edit ./submap-1/text-1/content.txt <<'EOF'\n第一行\n第二行\nEOF"
	steps, err := canvasCommandCompile(editCommand)
	if err != nil || len(steps) != 1 {
		t.Fatalf("edit heredoc 编译失败：%v %+v", err, steps)
	}
	if steps[0].Name != "edit" || steps[0].Body != "第一行\n第二行" {
		t.Fatalf("edit heredoc 正文未挂载：%+v", steps[0])
	}
	newCommand := "new --in submap-1 text 新文本 --prompt <<'EOF'\n多行提示词\n第二行\nEOF"
	steps, err = canvasCommandCompile(newCommand)
	if err != nil || len(steps) != 1 {
		t.Fatalf("new --prompt heredoc 编译失败：%v %+v", err, steps)
	}
	if steps[0].Name != "new" || steps[0].Body != "多行提示词\n第二行" {
		t.Fatalf("new --prompt heredoc 正文未挂载：%+v", steps[0])
	}

	s, _ := canvasCommandFixture(t)
	editPlan, err := prepareCloudAgentCanvasCommandPlan(s.repo, "user", "agent-canvas", canvasCommandCall(t, editCommand, ""))
	if err != nil {
		t.Fatal(err)
	}
	edited := canvasCommandTestNode(editPlan.Document, "submap-1__text-1")
	if got := stringValue(cloudAgentNodeMetadata(edited)["content"]); got != "第一行\n第二行" {
		t.Fatalf("edit heredoc 未真正写字段：%q", got)
	}
	newPlan, err := prepareCloudAgentCanvasCommandPlan(s.repo, "user", "agent-canvas", canvasCommandCall(t, newCommand, ""))
	if err != nil {
		t.Fatal(err)
	}
	created := canvasCommandTestNode(newPlan.Document, "submap-1__text-3")
	if created == nil {
		t.Fatalf("new --prompt 未创建节点：%+v", newPlan.Document["idCounters"])
	}
	if got := stringValue(cloudAgentNodeMetadata(created)["content"]); got != "多行提示词\n第二行" {
		t.Fatalf("new --prompt heredoc 未预填正文：%q", got)
	}
	// image 的 composerContent 已退役：媒体节点不能再通过 --prompt 预填历史副本，
	// 提示词走 generationSpec 声明路径。
	if _, err := prepareCloudAgentCanvasCommandPlan(s.repo, "user", "agent-canvas", canvasCommandCall(t, "new --in submap-1 image 新图 --prompt 一只猫", "")); err == nil {
		t.Fatal("image 的 new --prompt 不应再写入退役的 composerContent")
	}
}

// 能力卡入口以 capability 声明为真源，模型可从根 README / ls --types 发现。
func TestCanvasCommandCapabilityCardDiscovery(t *testing.T) {
	types := canvasCommandTypes()
	for _, want := range []string{"image", "可写", "引用：", "connections"} {
		if !strings.Contains(types, want) {
			t.Fatalf("ls --types 缺少 %q：%s", want, types)
		}
	}
	readme := canvasCommandRootReadme()
	for _, want := range []string{"ls --types", "README.md", "引用关系"} {
		if !strings.Contains(readme, want) {
			t.Fatalf("根 README 缺少 %q：%s", want, readme)
		}
	}
	fs := newCanvasCommandFS("agent-canvas", canvasCommandFixtureDoc(), 1)
	step := canvasCommandStep{Name: "cat", Args: []string{"README.md"}}
	out, err := canvasCommandExecRead(nil, "user", nil, fs, step, nil)
	if err != nil || !strings.Contains(out, "能力卡入口") {
		t.Fatalf("cat README.md 必须给出能力卡入口：%q err=%v", out, err)
	}
}

// 字段足迹只记完整交付的字段，并并入服务端读账本；不完整输出不记。
func TestCanvasCommandLedgerFootprint(t *testing.T) {
	s, _ := canvasCommandFixture(t)
	state := &cloudAgentRuntime{Request: CloudAgentRequest{CanvasID: "agent-canvas"}}
	adapter := &canvasCommandAdapter{repo: s.repo, state: state, userID: "user", canvasID: "agent-canvas"}
	call := canvasCommandCall(t, "cat ./submap-1/text-1/content.txt", "")
	footprint := adapter.Footprint(context.Background(), toFacadeCall(call), "窗边的猫")
	if got := footprint["submap-1__text-1"]; len(got) != 1 || got[0] != "content" {
		t.Fatalf("完整交付必须记 content 字段：%+v", footprint)
	}
	if partial := adapter.Footprint(context.Background(), toFacadeCall(call), "窗边"); len(partial) != 0 {
		t.Fatalf("不完整交付不得记入账本：%+v", partial)
	}
	if err := adapter.RecordFields(context.Background(), "user", "agent-canvas", 1, footprint); err != nil {
		t.Fatal(err)
	}
	if state.CanvasRead == nil || state.CanvasRead.TargetFields["submap-1__text-1"]["content"] == "" {
		t.Fatalf("字段足迹未并入读账本：%+v", state.CanvasRead)
	}
}
