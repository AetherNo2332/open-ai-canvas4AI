package gate

import (
	"testing"

	"yingce/backend/internal/canvascommand"
	"yingce/backend/internal/canvascommand/plan"
)

func TestGateApprovalEffectClassification(t *testing.T) {
	ops := []plan.Op{
		{ID: "op-1", Name: "edit", Effect: canvascommand.EffectDataWrite},
		{ID: "op-2", Name: "rm", Effect: canvascommand.EffectDestructive},
		{ID: "op-3", Name: "run", Effect: canvascommand.EffectGenerate},
		{ID: "op-4", Name: "cat", Effect: canvascommand.EffectNone},
		{ID: "op-5", Name: "head", Effect: canvascommand.EffectFilter},
	}
	if !RequiresApproval(canvascommand.EffectDataWrite) {
		t.Fatal("dataWrite 必须在审批后执行")
	}
	if !RequiresApproval(canvascommand.EffectDestructive) || !RequiresApproval(canvascommand.EffectGenerate) {
		t.Fatal("destructive / generate 必须逐 op 出卡")
	}
	targets := Targets(ops)
	if len(targets) != 3 || targets[0] != "op-1" || targets[1] != "op-2" || targets[2] != "op-3" {
		t.Fatalf("审批目标错误: %#v", targets)
	}
	items := ApprovalItems(ops)
	if len(items) != 3 || items[0].OpID != "op-1" || items[1].OpID != "op-2" || items[2].OpID != "op-3" {
		t.Fatalf("逐 op 出卡错误: %#v", items)
	}

	state := &plan.PlanState{}
	if got := Pending(ops, state); len(got) != 3 {
		t.Fatalf("未决策时应有三个 pending: %#v", got)
	}
	state.Decide("op-1", "approve")
	state.Decide("op-2", "reject")
	if got := Pending(ops, state); len(got) != 1 || got[0] != "op-3" {
		t.Fatalf("已决策的 op 不应再 pending: %#v", got)
	}
	state.Decide("op-3", "approve")
	if !Ready(ops, state) {
		t.Fatal("全部逐项决策后应整批放行")
	}
}

func TestGateAttachOpIDsKeepsOrder(t *testing.T) {
	ops := []plan.Op{
		{ID: "op-1", Name: "edit", Effect: canvascommand.EffectDataWrite},
		{ID: "op-2", Name: "rm", Effect: canvascommand.EffectDestructive},
	}
	items := []canvascommand.PreviewItem{
		{Operation: "edit", Summary: "写字段"},
		{Operation: "rm", Summary: "删除节点"},
	}
	attached := AttachOpIDs(ops, items)
	if len(attached) != 2 || attached[0].OpID != "op-1" || attached[1].OpID != "op-2" {
		t.Fatalf("op-N 未按顺序贴到预览卡: %#v", attached)
	}
}

func TestGateEnsureItemsKeepsPlanOrderWhenRunPrecedesWrites(t *testing.T) {
	ops := []plan.Op{
		{ID: "op-1", Name: "run", Effect: canvascommand.EffectGenerate},
		{ID: "op-2", Name: "edit", Effect: canvascommand.EffectDataWrite},
	}
	items := AttachOpIDs(ops, []canvascommand.PreviewItem{{Operation: "edit", Summary: "写字段"}})
	if len(items) != 1 || items[0].OpID != "op-2" {
		t.Fatalf("4AI 预览必须贴到字段写 op，而不是 generate op: %#v", items)
	}
	ordered := EnsureItems(ops, items)
	if len(ordered) != 2 || ordered[0].OpID != "op-1" || ordered[0].Summary != "提交生成式任务" || ordered[1].OpID != "op-2" {
		t.Fatalf("审批卡必须按计划顺序补齐 generate 卡: %#v", ordered)
	}
}
