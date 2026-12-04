package app

import (
	"strings"
	"testing"
)

// U3 语义级退役守卫（2026-12-01）。
//
// legacy 在 2026-11-18（commit 21f30f265，schema v118 / 系统策略 v38）整段退役了
// 通用行表机制；判据见 docs/design/audit/11-storyboard-submap-equivalence.md §6：
// 节点类型 script/storyboard/batch-table、行级 actions 四件套、工具参数 rowId、
// 读侧工具 canvas_read_text/canvas_search。4AI 基座仍维护这条路线，上游同步若按
// theirs 整体取，旧形态会悄悄回到能力面而现有测试不会失败。
//
// 本守卫只回答「退役的东西有没有被同步带回 Agent 可见面」，不做纯删除式退役：
// ① 行表节点类型退出 Agent 可见面（不可发现 / 不可创建）；
// ② 但必须留在 Types()/Resolve()——冻结的 tool schema enum 与既有画布都依赖它；
// ③ 行级 actions 四件套不得出现在 Agent 可见 descriptor；
// ④ 生产工具目录与运行时 schema 不得出现已退役工具名；
// ⑤ 承接面（canvas 命令、storyboard 工具与其 split/九宫格语义）必须仍在场。
//
// 失败时不要改这条用例：先按 §6 判据表核对。确需恢复某项能力，先在
// 09-submap-model.md §0.1 记一条新决策，严禁「实现先回来、事后补理由」。
func TestRetiredRowTableSurfaceStaysRetired(t *testing.T) {
	// ① 行表节点类型退出 Agent 可见面。storyboard 在 legacy 是行表旧名，本仓
	// 现行形态是 storyboard 工具（read/write_rows/split/resplit），不是节点类型。
	agentTypes := map[string]bool{}
	for _, name := range canvasCapabilityRegistry.AgentTypes() {
		agentTypes[name] = true
	}
	for _, retired := range []string{"script", "storyboard", "batch-table"} {
		if agentTypes[retired] {
			t.Errorf("节点类型 %q 仍出现在 Agent 可见面：行表机制已于 2026-11-18 退役，现行形态是 submap + storyboard 工具", retired)
		}
	}

	// ② 自检：不能靠整类删除让守卫假绿。Types() 是 tool schema 的 nodeType enum
	// 来源，Resolve() 负责既有画布；把类型删掉是兼容性回归，不是退役。
	allTypes := map[string]bool{}
	for _, name := range canvasCapabilityRegistry.Types() {
		allTypes[name] = true
	}
	for _, name := range []string{"script", "batch-table"} {
		if !allTypes[name] {
			t.Errorf("节点类型 %q 从 Types() 消失：这是兼容性回归而非退役（schema enum 依赖 Types()）", name)
		}
		if _, ok := canvasCapabilityRegistry.Resolve(name); !ok {
			t.Errorf("节点类型 %q 无法解析既有画布节点", name)
		}
	}

	// ③ 行级 actions 四件套是行表模型可见面的专属标记，不得随声明字段回迁。
	retiredActions := map[string]bool{"read_rows": true, "append_row": true, "update_row": true, "remove_row": true}
	for _, descriptor := range canvasCapabilityRegistry.AgentList() {
		for _, action := range descriptor.Actions {
			if retiredActions[action] {
				t.Errorf("Agent 可见能力 %q 仍声明已退役行级 action %q", descriptor.Type, action)
			}
		}
	}

	// ④ 旧工具名不得出现在生产工具目录，也不得出现在运行时 schema。
	retiredTools := []string{
		"canvas_read_text", "canvas_search", "canvas_edit", "canvas_write",
		"canvas_read_storyboard", "canvas_create_storyboard", "canvas_edit_storyboard",
	}
	tools, raw := platformToolSchema(t)
	schema := string(raw)
	if len(schema) < 1000 {
		t.Fatalf("运行时工具 schema 只有 %d 字节，取不到真实 schema（守卫会假通过）", len(schema))
	}
	visible := map[string]bool{}
	for _, tool := range tools {
		function, _ := tool["function"].(map[string]any)
		name, _ := function["name"].(string)
		visible[name] = true
	}
	for _, name := range retiredTools {
		if visible[name] {
			t.Errorf("已退役工具 %q 仍在生产工具目录", name)
		}
		if strings.Contains(schema, `"`+name+`"`) {
			t.Errorf("运行时 schema 出现已退役工具名 %q", name)
		}
	}

	// ⑤ 承接面必须在场：退役不能变成纯能力丢失。storyboard 工具承载 split /
	// resplit 与九宫格拆镜；canvas 命令面承载 sed/heredoc 写入与 canvas_edit_text
	// 写判据。二者消失即为误伤，见用户 U3「严禁误伤」清单。
	for _, name := range []string{"canvas", "storyboard"} {
		if !visible[name] {
			t.Errorf("承接面 %q 不在模型可见面：退役变成纯能力丢失（误伤 split / 九宫格 / canvas_edit_text）", name)
		}
	}
}
