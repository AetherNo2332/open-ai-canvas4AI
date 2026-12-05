// canvas 调试 CLI 的工具面：把人类输入归一成已注册工具名，再交给 agent 同一条
// 分派链执行。元命令只枚举工具与 schema，不修改 TOOL_SCHEMA.json，也不碰模型面清单。
package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type canvasCLIToolInvocation struct {
	Name      string
	Arguments string
}

// canvasCLIToolMeta 处理工具面的元命令：tools / tool list / tool schema <name>。
// handled=false 表示这条输入不是元命令，继续走工具调用或命令面。
func canvasCLIToolMeta(input string) (string, bool, error) {
	text := strings.TrimSpace(input)
	switch text {
	case "tool", "tools", "tool list", "tool ls", "tool help":
		items := make([]map[string]any, 0)
		for _, name := range canvasCLIToolNames() {
			items = append(items, map[string]any{"name": name, "kind": canvasCLIToolKind(name)})
		}
		encoded, err := json.Marshal(map[string]any{
			"tools": items,
			"usage": "输入 <工具名> [JSON 参数] 执行，例如 model list；tool schema <工具名> 查看参数",
		})
		return string(encoded), true, err
	}
	if !strings.HasPrefix(text, "tool schema ") {
		return "", false, nil
	}
	name := canvasCLIToolNameFromPhrase(strings.TrimSpace(strings.TrimPrefix(text, "tool schema ")))
	if name == "" {
		return "", true, BadAuthRequest("请提供工具名：tool schema <工具名>")
	}
	definition, ok := canvasCLIToolDefinition(name)
	if !ok {
		return "", true, BadAuthRequest(fmt.Sprintf("未知工具 %q；用 tool list 查看可用工具", name))
	}
	encoded, err := json.Marshal(definition)
	return string(encoded), true, err
}

// canvasCLIToolNames 返回 CLI 可调用的已注册工具，排除需要走计费/会话状态机的工具。
func canvasCLIToolNames() []string {
	req := CloudAgentRequest{CanvasID: "cli", PermissionMode: "auto", ContextScope: []string{"canvas"}}
	names := make([]string, 0)
	for _, tool := range compileCloudAgentTools(req) {
		function, _ := tool["function"].(map[string]any)
		name := stringValue(function["name"])
		if name == "" || !canvasCLIToolRunnable(name) {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// canvasCLIToolRunnable 判断工具能否由 CLI 直接调用：媒体生成、看图、会话与模型
// 控制面工具都需要各自的运行时上下文，CLI 不伪造这些上下文。
func canvasCLIToolRunnable(name string) bool {
	switch name {
	case "generate_media", "media_batch_control", "canvas_inspect_image",
		"finish_run", "ask_user", "plan_update", "agent_tools_control", "agent_tools_memory",
		"agent_tools_skills", "agent_tools_canvas_read", "agent_tools_image",
		"agent_tools_canvas_edit", "agent_tools_generation":
		return false
	}
	if isCloudAgentConversationTool(name) {
		return false
	}
	if _, ok := agentToolRegistry[name]; !ok {
		return false
	}
	return true
}

func canvasCLIToolKind(name string) string {
	if cloudAgentWrite(name) || cloudAgentCanvasWriteTool(name) {
		return "write"
	}
	return "read"
}

// canvasCLIToolDefinition 从已编译工具表取 schema，不另存一份。
func canvasCLIToolDefinition(name string) (map[string]any, bool) {
	req := CloudAgentRequest{CanvasID: "cli", PermissionMode: "auto", ContextScope: []string{"canvas"}}
	for _, tool := range compileCloudAgentTools(req) {
		function, _ := tool["function"].(map[string]any)
		if stringValue(function["name"]) != name || !canvasCLIToolRunnable(name) {
			continue
		}
		return map[string]any{
			"name":        name,
			"description": function["description"],
			"parameters":  function["parameters"],
		}, true
	}
	return nil, false
}

// canvasCLIResolveToolInvocation 判断一条输入是不是工具调用。
// 支持：`model list`、`model_list {...}`、`tool model_list {...}`；
// 工具名里的空格与连字符统一归一成下划线。
func canvasCLIResolveToolInvocation(input string) (canvasCLIToolInvocation, bool) {
	text := strings.TrimSpace(input)
	if text == "" {
		return canvasCLIToolInvocation{}, false
	}
	explicit := false
	for _, prefix := range []string{"tool ", "call "} {
		if strings.HasPrefix(text, prefix) {
			text = strings.TrimSpace(strings.TrimPrefix(text, prefix))
			explicit = true
			break
		}
	}
	if text == "" {
		return canvasCLIToolInvocation{}, false
	}
	namePart, arguments := text, "{}"
	if index := strings.IndexByte(text, '{'); index >= 0 {
		namePart = strings.TrimSpace(text[:index])
		arguments = strings.TrimSpace(text[index:])
	}
	name := canvasCLIToolNameFromPhrase(namePart)
	if name == "" || !canvasCLIToolRunnable(name) {
		return canvasCLIToolInvocation{}, false
	}
	if !explicit && !toolNameInList(name, canvasCLIToolNames()) {
		return canvasCLIToolInvocation{}, false
	}
	return canvasCLIToolInvocation{Name: name, Arguments: arguments}, true
}

// canvasCLICanonicalToolContent 从 canonical transcript 取回本调用的 tool message 正文。
// 这就是 Agent 上下文里同一条消息的 content，终端直接打印它，保证逐字同源。
func canvasCLICanonicalToolContent(state *cloudAgentRuntime, callID string) string {
	if state == nil || callID == "" {
		return ""
	}
	for index := len(state.Canonical.Messages) - 1; index >= 0; index-- {
		message := state.Canonical.Messages[index]
		if stringValue(message["role"]) != "tool" || stringValue(message["tool_call_id"]) != callID {
			continue
		}
		return stringValue(message["content"])
	}
	return ""
}

func toolNameInList(name string, names []string) bool {
	for _, candidate := range names {
		if candidate == name {
			return true
		}
	}
	return false
}

// canvasCLIToolNameFromPhrase 把 `model list` / `canvas-get-state` 归一成工具名。
// 开关或路径式参数属于命令面，不能当成工具名。
func canvasCLIToolNameFromPhrase(phrase string) string {
	fields := strings.Fields(phrase)
	if len(fields) == 0 {
		return ""
	}
	for _, field := range fields {
		if strings.HasPrefix(field, "-") {
			return ""
		}
	}
	name := strings.ToLower(strings.Join(fields, "_"))
	return strings.ReplaceAll(name, "-", "_")
}

// newCanvasCLIToolCall 校验参数对象后组装调用；调用 ID 由服务端发号。
func newCanvasCLIToolCall(invocation canvasCLIToolInvocation) (cloudAgentCall, error) {
	arguments := strings.TrimSpace(invocation.Arguments)
	if arguments == "" {
		arguments = "{}"
	}
	var object map[string]any
	if err := json.Unmarshal([]byte(arguments), &object); err != nil || object == nil {
		return cloudAgentCall{}, BadAuthRequest("工具参数必须是 JSON 对象")
	}
	call := cloudAgentCall{ID: canvasCLINextCallID()}
	call.Function.Name = invocation.Name
	call.Function.Arguments = arguments
	return call, nil
}
