package app

import (
	"strings"
)

func cloudAgentToolGateReason(req CloudAgentRequest, name string) string {
	if !cloudAgentPlatformToolNames()[name] {
		return "（平台已不支持该工具）"
	}
	if !cloudAgentToolNameSet(req)[name] {
		return "（本轮门控不可用：未绑定画布 / 未挂载技能 / 模型不支持看图等）"
	}
	return ""
}

// cloudAgentToolNameSet 返回本轮实际编译出来的工具名集合（基础集 ∪ 冻结声明，
// 已按各工具既有门控过滤）。走 native 运行时编译，与 4AI 基座 pi-native 技能面一致。
func cloudAgentToolNameSet(req CloudAgentRequest) map[string]bool {
	names := make(map[string]bool)
	for _, tool := range compileCloudAgentToolsForRuntime(req, cloudAgentSkillRuntimeNative) {
		function, _ := tool["function"].(map[string]any)
		if name, _ := function["name"].(string); name != "" {
			names[name] = true
		}
	}
	return names
}

// validateCloudAgentDeclaredTools 校验冻结的配方声明（req.PresetTools，可能来自技能
// 配方解析，也可能由创建方直接声明）。声明清单在通过校验后按平台全集顺序归一。
// 返回本轮编译出的工具名集合（基础集 ∪ 声明，已按各工具既有门控过滤），供调用方复用，
// 不必为同一个信息重复编译整张工具表。
//
// 规则（站不住报具体原因拒绝，严禁静默裁剪/回落）：
//  1. 每个声明的工具名必须存在于平台可编译全集（基础集 + 扩展域）；
//  2. 声明基础集里的工具属无害并集，允许。
//
// 没有"声明总数上限"规则：平台可编译全集本身即上界，声明结果必是其子集（规则 1 已保证），
// 数量校验恒不成立。
func validateCloudAgentDeclaredTools(req *CloudAgentRequest) (map[string]bool, error) {
	if len(req.PresetTools) == 0 {
		req.PresetTools = nil
		return cloudAgentToolNameSet(*req), nil
	}
	declared := cloudAgentPresetToolNames(req.PresetTools)
	if len(declared) == 0 {
		req.PresetTools = nil
		return cloudAgentToolNameSet(*req), nil
	}
	// 历史退役名单与未知拼写分开处理。
	active, _ := cloudAgentPresetDropRetiredTools(declared)
	declared = active
	if len(declared) == 0 {
		req.PresetTools = nil
		return cloudAgentToolNameSet(*req), nil
	}
	if unknown := cloudAgentUnknownDeclaredTools(declared); len(unknown) > 0 {
		return nil, BadAuthRequest("配方声明了平台没有的工具：" + strings.Join(unknown, "、") + "。工具名以 /agent/capabilities 的 baseTools 与 extensionTools 为准")
	}
	// 画布域等形态门控由 4AI 的 compileCloudAgentTools 单点裁决：未绑定画布时这类工具
	// 根本不进本轮编译结果，下面的 "编译不出来" 检查会逐名点名拒绝。这里不照搬
	// shortplay 的 RequiresCanvas Policy 表（4AI 无此表，禁止造平行门控）。
	req.PresetTools = cloudAgentOrderDeclaredTools(declared)
	// "能编译出来"的门控差异（如技能工具需要挂载技能、只读轮的门控）由调用方在
	// 冻结技能与权限之后跑这一步时自然体现：这里再按实际编译结果拦一道，
	// 保证下发出去的工具集与声明逐名对得上。
	compiled := cloudAgentToolNameSet(*req)
	var missing []string
	for _, name := range active {
		if !compiled[name] && !cloudAgentPresetContains(missing, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, BadAuthRequest("配方声明的工具在本轮编译不出来：" + strings.Join(missing, "、") + "。常见原因：未绑定画布、未挂载技能、模型不支持看图或内部只读配置禁用写工具")
	}
	return compiled, nil
}

// cloudAgentPresetToolNames 归一化配方声明的工具名：去空、去重、保持声明顺序。
func cloudAgentPresetToolNames(names []string) []string {
	out := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// cloudAgentPresetMissingTools 返回预执行用到、但配方 tools 里没声明的工具名。
// 预读是服务端代跑，工具不在声明里等于配方自相矛盾（模型既无法重跑也无法复核），
// 由调用方报错而不是悄悄补回。
func cloudAgentPresetMissingTools(preset cloudAgentPreset, tools []string) []string {
	declared := make(map[string]bool, len(preset.Tools))
	for _, name := range cloudAgentPresetToolNames(preset.Tools) {
		declared[name] = true
	}
	out := make([]string, 0, len(tools))
	for _, tool := range tools {
		name := strings.TrimSpace(tool)
		if name == "" || declared[name] || cloudAgentPresetContains(out, name) {
			continue
		}
		out = append(out, name)
	}
	return out
}

func cloudAgentPresetContains(names []string, want string) bool {
	for _, name := range names {
		if name == want {
			return true
		}
	}
	return false
}

// cloudAgentRetiredToolName 仅标识有明确迁移去向的旧工具名。
// Skill 读取已迁至 Worker 原生 read，旧 subagent 运行机制已退役；
// generate_media_batch 已并入 canvas 的 run 子命令（含 new --run）。
func cloudAgentRetiredToolName(name string) bool {
	switch name {
	case "spawn_subagent", "wait_subagents", "message_subagent", "subagent_status", "send_parent_message", "finish_subagent", "skill_read_file", "skill_search", "generate_media_batch":
		return true
	}
	return false
}

func cloudAgentPresetDropRetiredTools(declared []string) (active, dropped []string) {
	for _, name := range declared {
		if cloudAgentRetiredToolName(name) {
			dropped = append(dropped, name)
		} else {
			active = append(active, name)
		}
	}
	return active, dropped
}

// cloudAgentPresetAppendNote 在配方去向说明后追加一条数据性说明。
func cloudAgentPresetAppendNote(existing, note string) string {
	if strings.TrimSpace(note) == "" {
		return existing
	}
	if strings.TrimSpace(existing) == "" {
		return note
	}
	return existing + "；" + note
}

// cloudAgentPresetTrimDefinition 把冻结的配方声明裁剪进 4AI 的 AgentDefinition。
//
// 4AI 没有 shortplay 的 Scope.Declared / Registry.Definitions 声明面：本轮工具面由
// definition.BusinessTools 决定。这里按 req.PresetTools 取交集实现"只有声明才存在"
// 的裁剪；platform 基础控制工具由 CompileAgentCapabilities 自动补，不在这里重复。
// 预执行自身需要的画布命令面与两项只读能力卡工具必须保留，否则 preset 裁完会把
// prewarm 程序一起裁掉——这正是 03 报告标注的全量 403 / 技能断档风险。
func cloudAgentPresetTrimDefinition(definition AgentDefinition, req CloudAgentRequest) AgentDefinition {
	if len(req.PresetTools) == 0 && req.TaskProfile == "" && req.PresetNote == "" {
		return definition
	}
	declared := make(map[string]bool, len(req.PresetTools)+3)
	for _, name := range req.PresetTools {
		declared[name] = true
	}
	for _, name := range []string{cloudAgentCanvasToolName, "canvas_get_state", "canvas_list_node_types"} {
		declared[name] = true
	}
	kept := make([]string, 0, len(definition.BusinessTools))
	for _, name := range definition.BusinessTools {
		if declared[name] {
			kept = append(kept, name)
		}
	}
	definition.BusinessTools = kept
	return definition
}
