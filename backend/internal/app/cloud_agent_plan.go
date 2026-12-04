package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

type cloudAgentPlanItem struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

func cloudAgentPendingPlanItems(plan []cloudAgentPlanItem) []string {
	pending := make([]string, 0, len(plan))
	for _, item := range plan {
		if item.Status != "done" {
			pending = append(pending, item.Title)
		}
	}
	return pending
}

const cloudAgentPlanBlockMarker = "\n\n## 本轮待办清单\n\n"

func stripCloudAgentPlanBlock(system string) string {
	if i := strings.Index(system, cloudAgentPlanBlockMarker); i >= 0 {
		return system[:i]
	}
	return system
}

func isCloudAgentRuntimeContextMessage(message map[string]any) bool {
	if stringField(message, "role") != "user" {
		return false
	}
	return stringField(message, cloudAgentContextSourceKey) == "runtime"
}

func stripCloudAgentRuntimeContext(messages []map[string]any) []map[string]any {
	if len(messages) == 0 || !isCloudAgentRuntimeContextMessage(messages[len(messages)-1]) {
		return messages
	}
	var context cloudAgentRuntimeContext
	content := strings.TrimPrefix(stringField(messages[len(messages)-1], "content"), cloudAgentRuntimeContextMarker)
	if json.Unmarshal([]byte(content), &context) != nil || context.Kind != cloudAgentContextPlan {
		return messages
	}
	return messages[:len(messages)-1]
}

func attachCloudAgentPlan(canonical *canonicalAgentRequest, plan []cloudAgentPlanItem) {
	if canonical == nil {
		return
	}
	canonical.SystemPrompt = stripCloudAgentPlanBlock(canonical.SystemPrompt)
	canonical.Messages = stripCloudAgentRuntimeContext(canonical.Messages)
	if len(plan) == 0 {
		return
	}
	canonical.Messages = append(slices.Clone(canonical.Messages), cloudAgentRuntimeMessage(cloudAgentRuntimeContext{Kind: cloudAgentContextPlan, Items: plan}))
}

func cloudAgentPlanRequiresFirstApproval(state *cloudAgentRuntime, call cloudAgentCall) bool {
	if state == nil || state.Approval != nil || len(state.Plan) != 0 || state.Request.readOnlyProfile || state.Request.PermissionMode != "request_approval" {
		return false
	}
	_, ok := cloudAgentPlanApprovalPreview(call)
	return ok
}

func cloudAgentPlanApprovalPreview(call cloudAgentCall) (cloudAgentApprovalPreview, bool) {
	var args struct {
		Items []cloudAgentPlanItem `json:"items"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return cloudAgentApprovalPreview{}, false
	}
	items := make([]cloudAgentApprovalPreviewItem, 0, len(args.Items))
	for _, entry := range args.Items {
		title := strings.TrimSpace(entry.Title)
		if title == "" {
			continue
		}
		items = append(items, cloudAgentApprovalPreviewItem{Operation: "plan_step", Summary: truncateRunes(title, 240)})
	}
	if len(items) < 2 {
		return cloudAgentApprovalPreview{}, false
	}
	return cloudAgentApprovalPreview{
		Kind:        "plan",
		Title:       "确认执行计划",
		Description: fmt.Sprintf("Agent 把这轮任务拆成 %d 步。确认后才会开始执行；暂不执行则会让它改用别的做法。", len(items)),
		Items:       items,
	}, true
}

func cloudAgentApplyPlanUpdate(state *cloudAgentRuntime, call cloudAgentCall) (any, error) {
	var args struct {
		Items []cloudAgentPlanItem `json:"items"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, BadAuthRequest("工具参数必须是只含支持字段的JSON对象")
	}
	if len(args.Items) > 20 {
		return nil, BadAuthRequest("待办清单最多 20 项")
	}
	seen := map[string]bool{}
	for i := range args.Items {
		args.Items[i].ID = strings.TrimSpace(args.Items[i].ID)
		args.Items[i].Title = strings.TrimSpace(args.Items[i].Title)
		if args.Items[i].ID == "" || args.Items[i].Title == "" {
			return nil, BadAuthRequest("待办的 id 和 title 不能为空")
		}
		if seen[args.Items[i].ID] {
			return nil, BadAuthRequest("待办 id 重复：" + args.Items[i].ID)
		}
		seen[args.Items[i].ID] = true
		switch args.Items[i].Status {
		case "pending", "doing", "done":
		default:
			args.Items[i].Status = "pending"
		}
	}
	state.Plan = args.Items
	return map[string]any{"items": args.Items, "pendingTitles": cloudAgentPendingPlanItems(args.Items)}, nil
}

const (
	cloudAgentAskUserMaxOptions      = 6
	cloudAgentAskUserMinOptions      = 2
	cloudAgentAskUserMaxFields       = 16
	cloudAgentAskUserMaxFieldOptions = 8
	// cloudAgentAskUserMaxRounds 是对话层确认点的轮次上限：超出后强制走安全默认，
	// 防止同一个决策点被反复问到耗尽本轮预算。
	cloudAgentAskUserMaxRounds = 2
)

type cloudAgentAskUserFieldOption struct {
	Label       string `json:"label"`
	Detail      string `json:"detail"`
	Recommended bool   `json:"recommended"`
}

type cloudAgentAskUserField struct {
	ID          string                         `json:"id"`
	Title       string                         `json:"title"`
	Type        string                         `json:"type"`
	Required    bool                           `json:"required"`
	AllowCustom bool                           `json:"allowCustom"`
	Section     string                         `json:"section"`
	Default     json.RawMessage                `json:"defaultValue"`
	Placeholder string                         `json:"placeholder"`
	Options     []cloudAgentAskUserFieldOption `json:"options"`
}

// cloudAgentAskUser 支持两种载荷：单问选择（question + options）与脚本化多轮字段问询
// （question + fields，外加 round / previousQuestionIds 声明轮次）。两种载荷共用同一个
// 工具名与 schema，不需要在模型可见面重复登记。questionId 由候选与字段定义稳定派生，
// 模型无需自己传；措辞改写不会改变确认点身份。
func cloudAgentAskUser(call cloudAgentCall) (any, error) {
	var args struct {
		Question string `json:"question"`
		Options  []struct {
			Label  string `json:"label"`
			Detail string `json:"detail"`
		} `json:"options"`
		Fields              []cloudAgentAskUserField `json:"fields"`
		AllowFreeform       *bool                    `json:"allowFreeform"`
		Round               int                      `json:"round"`
		MaxRounds           int                      `json:"maxRounds"`
		PreviousQuestionIDs []string                 `json:"previousQuestionIds"`
		RecordDecision      bool                     `json:"recordDecision"`
	}
	if err := decodeCloudAgentJSONObject(call.Function.Arguments, &args); err != nil {
		return nil, BadAuthRequest("工具参数必须是只含支持字段的JSON对象")
	}
	question := strings.TrimSpace(args.Question)
	if question == "" {
		return nil, BadAuthRequest("ask_user 必须给出 question：把要用户拍板的那一个问题一句话写清")
	}
	options := make([]map[string]any, 0, len(args.Options))
	for _, option := range args.Options {
		label := strings.TrimSpace(option.Label)
		if label == "" {
			continue
		}
		entry := map[string]any{"label": truncateRunes(label, 120)}
		if detail := strings.TrimSpace(option.Detail); detail != "" {
			entry["detail"] = truncateRunes(detail, 240)
		}
		options = append(options, entry)
	}
	if len(options) > cloudAgentAskUserMaxOptions {
		options = options[:cloudAgentAskUserMaxOptions]
	}
	fields, err := cloudAgentAskUserFields(args.Fields)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 && len(options) < cloudAgentAskUserMinOptions {
		return nil, BadAuthRequest("ask_user 至少要给 2 个候选项，或给至少 1 个 field 组成表单；若你自己能定，直接做完继续，不要问")
	}
	allowFreeform := true
	if args.AllowFreeform != nil {
		allowFreeform = *args.AllowFreeform
	}

	fingerprint := cloudAgentAskUserFingerprint(options, fields)
	questionID := cloudAgentAskUserQuestionID(fingerprint)
	currentRound := args.Round
	if currentRound < 1 {
		currentRound = 1
	}
	maxRounds := args.MaxRounds
	if maxRounds < 1 || maxRounds > cloudAgentAskUserMaxRounds {
		maxRounds = cloudAgentAskUserMaxRounds
	}
	duplicate := false
	for _, previous := range args.PreviousQuestionIDs {
		if previous == questionID {
			duplicate = true
			break
		}
	}

	payload := map[string]any{
		"phase":         "question",
		"kind":          "choice",
		"question":      truncateRunes(question, 400),
		"options":       options,
		"questionId":    questionID,
		"round":         currentRound,
		"maxRounds":     maxRounds,
		"allowFreeform": allowFreeform,
	}
	if len(fields) > 0 {
		payload["kind"] = "form"
		payload["fields"] = fields
		if args.RecordDecision {
			payload["recordDecision"] = true
		}
	}
	if duplicate || currentRound > maxRounds {
		payload["phase"] = "defaulted"
		payload["defaulted"] = true
		payload["reason"] = "repeated_confirmation_point"
		if currentRound > maxRounds {
			payload["reason"] = "confirmation_round_limit"
		}
		payload["text"] = "确认次数已达到上限或确认点已重复。请使用安全默认方案继续，不要再次询问；最终回复中列出采用的默认假设。"
		return payload, nil
	}
	return payload, nil
}

// cloudAgentAskUserFields 把 JSON 表单字段映射成载荷的 fields[]。字段恒带
// id/title/type/required/allowCustom；section/defaultValue/placeholder/options 有值才带。
func cloudAgentAskUserFields(fields []cloudAgentAskUserField) ([]map[string]any, error) {
	if len(fields) > cloudAgentAskUserMaxFields {
		return nil, cloudAgentFieldError("fields", "item_count", fmt.Sprintf("表单字段最多 %d 个，请合并相关项", cloudAgentAskUserMaxFields))
	}
	result := make([]map[string]any, 0, len(fields))
	for _, field := range fields {
		if len(field.Options) > cloudAgentAskUserMaxFieldOptions {
			return nil, cloudAgentFieldError("fields.options", "item_count", fmt.Sprintf("单个字段的候选项最多 %d 个", cloudAgentAskUserMaxFieldOptions))
		}
		id, title := strings.TrimSpace(field.ID), strings.TrimSpace(field.Title)
		if id == "" || title == "" {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(field.Type))
		if !slices.Contains([]string{"segmented", "single_select", "multi_select", "textarea", "text"}, typ) {
			return nil, cloudAgentFieldError("fields.type", "invalid_value", "字段 type 只能是 segmented、single_select、multi_select、textarea 或 text")
		}
		entry := map[string]any{
			"id":          truncateRunes(id, 80),
			"title":       truncateRunes(title, 80),
			"type":        typ,
			"required":    field.Required,
			"allowCustom": field.AllowCustom,
		}
		if section := strings.TrimSpace(field.Section); section != "" {
			entry["section"] = truncateRunes(section, 40)
		}
		if defaultValue, ok := cloudAgentAskUserFieldDefault(field.Default); ok {
			entry["defaultValue"] = defaultValue
		}
		if placeholder := strings.TrimSpace(field.Placeholder); placeholder != "" {
			entry["placeholder"] = truncateRunes(placeholder, 200)
		}
		options := make([]map[string]any, 0, len(field.Options))
		for _, choice := range field.Options {
			label := strings.TrimSpace(choice.Label)
			if label == "" {
				continue
			}
			option := map[string]any{"label": truncateRunes(label, 100), "recommended": choice.Recommended}
			if detail := strings.TrimSpace(choice.Detail); detail != "" {
				option["detail"] = truncateRunes(detail, 180)
			}
			options = append(options, option)
		}
		if len(options) > 0 {
			entry["options"] = options
		}
		result = append(result, entry)
	}
	return result, nil
}

// cloudAgentAskUserFieldDefault 兼容字符串与字符串数组两种默认值写法，空值不进载荷。
func cloudAgentAskUserFieldDefault(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		value := strings.TrimSpace(single)
		if value == "" {
			return nil, false
		}
		return truncateRunes(value, 200), true
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		values := make([]string, 0, len(many))
		for _, item := range many {
			if value := strings.TrimSpace(item); value != "" {
				values = append(values, truncateRunes(value, 200))
			}
		}
		switch len(values) {
		case 0:
			return nil, false
		case 1:
			return values[0], true
		default:
			return values, true
		}
	}
	return nil, false
}

// cloudAgentAskUserFingerprint 由候选项与字段定义（而非问题措辞）派生确认点身份，
// 无害的改写不会重复消耗确认轮次。
func cloudAgentAskUserFingerprint(options []map[string]any, fields []map[string]any) string {
	parts := make([]string, 0, len(options)+len(fields))
	for _, option := range options {
		label := strings.ToLower(strings.Join(strings.Fields(stringValue(option["label"])), " "))
		detail := strings.ToLower(strings.Join(strings.Fields(stringValue(option["detail"])), " "))
		parts = append(parts, "option\x00"+label+"\x00"+detail)
	}
	for _, field := range fields {
		id := strings.ToLower(strings.Join(strings.Fields(stringValue(field["id"])), " "))
		typ := strings.ToLower(strings.Join(strings.Fields(stringValue(field["type"])), " "))
		parts = append(parts, "field\x00"+id+"\x00"+typ+"\x00"+stringValue(field["defaultValue"]))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func cloudAgentAskUserQuestionID(fingerprint string) string {
	if len(fingerprint) < 24 {
		return fingerprint
	}
	return "q-" + fingerprint[:24]
}

// skipRemainingCloudAgentCalls 结束本批剩余调用（ask_user / finish_run 之后本轮不再继续执行）。
// 末尾的 flush 让"本批前面的看图结果"仍能落在全部 tool 结果之后：这批调用到这里已经
// 完整（每个声明的 tool_call_id 都有回执），但本轮就此结束、不会再启动下一模型步骤，
// 少了这一步缓冲的图片会被丢掉。
//
// 起点是 state.CallIndex 而不是 CallIndex+1：调用方都已经先落过当前调用的回执，
// 而 cloudAgentToolResult 会把 CallIndex 推进一位（它指向的就是"下一个还没执行的调用"）。
// 用 +1 会正好漏掉紧跟其后的那个调用，让确定的 tool_call_id 没有回执——本轮虽然已经结束，
// 但落库的这轮 canonical 会自相矛盾。
func skipRemainingCloudAgentCalls(runID string, state *cloudAgentRuntime) {
	for index := state.CallIndex; index < len(state.Calls); index++ {
		cloudAgentToolResult(runID, state, state.Calls[index], map[string]any{"skipped": true}, BadAuthRequest("本轮已结束（等待用户决定），该调用未执行"))
	}
	cloudAgentFlushPendingImages(state)
}

func cloudAgentCanonicalWithPlan(state *cloudAgentRuntime) canonicalAgentRequest {
	canonical := state.Canonical
	attachCloudAgentPlan(&canonical, state.Plan)
	return canonical
}
