package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"yingce/backend/internal/model"
)

// 单意图查询只暴露选择句柄、公开线路、有效规格与报价；渠道键、供应商键和原始能力树
// 都不进入模型可见结果。
func TestCloudAgentModelQueryContract(t *testing.T) {
	s, _, _ := agentMediaFixture(t)
	result, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: cloudAgentModelQueryDefaultLimit})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != "ok" || len(result.Models) == 0 {
		t.Fatalf("no candidates: %+v", result)
	}
	encoded, _ := json.Marshal(result)
	for _, forbidden := range []string{`"logicalModelId"`, `"channelId"`, `"channelModelKey"`, `"modelKey"`, `"providerModelKey"`, `"priceTiers"`, `"options"`, `"selection":`} {
		if strings.Contains(string(encoded), forbidden) {
			t.Fatalf("public result leaked %s: %s", forbidden, encoded)
		}
	}
	candidate := result.Models[0]
	if candidate.SelectionID == "" || candidate.DisplayName == "" || candidate.Quote == nil || candidate.Quote.Status != "available" {
		t.Fatalf("incomplete candidate: %+v", candidate)
	}
	if candidate.RouteLabel != "未命名线路" {
		t.Fatalf("route label must stay neutral without an explicit label: %q", candidate.RouteLabel)
	}
	for key := range candidate.EffectiveSpecs {
		switch key {
		case "size", "quality", "durationSeconds", "videoGenerateAudio", "imageResolution", "imageParameters":
		default:
			t.Fatalf("unexpected public spec key %q", key)
		}
	}
	selection, err := s.resolveCloudAgentSelectionID("user", candidate.SelectionID)
	if err != nil || selection.ChannelModelKey != "seedance-test" {
		t.Fatalf("selection does not resolve to the quoted record: %+v %v", selection, err)
	}
}

// 缺价格档的模型进入淘汰集合，不能伪装成"没有模型"；未授权记录不进入淘汰项。
func TestCloudAgentModelQueryExcludedAndNoMatch(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	var template model.ChannelModel
	if err := db.First(&template, "id = ?", "video-cm").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ChannelModel{ID: "no-tier", ChannelID: "channel", ModelKey: "no-tier", DisplayName: "无价格档", Capability: "video", Protocol: model.ChannelInterfaceVolcengineArkVideo, CapabilityConfigJSON: template.CapabilityConfigJSON, BillingMode: "", PriceConfigured: false, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	result, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewExcluded, Limit: cloudAgentModelQueryDefaultLimit})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Models) != 0 || len(result.ExcludedModels) == 0 {
		t.Fatalf("excluded view shape: %+v", result)
	}
	foundPriceTier := false
	for _, summary := range result.ExcludedSummary {
		if summary.Kind == "pricing_tier" && summary.Count > 0 {
			foundPriceTier = true
		}
	}
	if !foundPriceTier {
		t.Fatalf("missing pricing_tier summary: %+v", result.ExcludedSummary)
	}
	for _, item := range result.ExcludedModels {
		if item.DisplayName == "" || item.RouteLabel == "" || len(item.Reasons) == 0 {
			t.Fatalf("excluded item without public identity/reason: %+v", item)
		}
	}
	noMatch, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "audio"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: cloudAgentModelQueryDefaultLimit})
	if err != nil {
		t.Fatal(err)
	}
	if noMatch.Status != "no_match" || len(noMatch.Models) != 0 || noMatch.ResolvedIntent.Mode != "audio" {
		t.Fatalf("audio no-match contract: %+v", noMatch)
	}
}

// 只读规划能看到纯查询，但不能借此拿到生成或写工具；模型查询不再跨调用缓存。
func TestCloudAgentModelQueryReadOnly(t *testing.T) {
	req := agentTestRequest()
	req.PermissionMode = "request_approval"
	req.readOnlyProfile = true
	names := map[string]bool{}
	for _, tool := range compileCloudAgentTools(req) {
		function := tool["function"].(map[string]any)
		names[function["name"].(string)] = true
	}
	if !names["model_list"] {
		t.Fatal("read_only lost model_list")
	}
	for _, write := range []string{"generate_media", "canvas_apply_ops", "canvas_undo", "canvas_bind_asset"} {
		if names[write] {
			t.Fatalf("read_only exposed write tool %s", write)
		}
	}
	if cloudAgentReadToolCacheable("model_list") {
		t.Fatal("model_list must query fresh instead of replaying a cached result")
	}
	if !cloudAgentReadToolCacheable("canvas_get_state") || !cloudAgentReadToolCacheable("storyboard") {
		t.Fatal("unrelated read caches must keep their existing behavior")
	}
}

// 详情按句柄展开，且不接受分页参数（视图组合在入口处拒绝）。
func TestCloudAgentModelQueryDetailsAndViewValidation(t *testing.T) {
	s, _, _ := agentMediaFixture(t)
	list, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: cloudAgentModelQueryDefaultLimit})
	if err != nil || len(list.Models) == 0 {
		t.Fatalf("no candidates: %v %+v", err, list)
	}
	details, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewDetails, DetailIDs: []string{list.Models[0].SelectionID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(details.Models) != 1 || details.Models[0].Details == nil {
		t.Fatalf("details missing: %+v", details.Models)
	}
	if _, err := parseCloudAgentModelQueryOptions("details", 0, 20, []string{"x"}); err == nil {
		t.Fatal("details view accepted pagination parameters")
	}
	if _, err := parseCloudAgentModelQueryOptions("candidates", 0, 0, []string{"x"}); err == nil {
		t.Fatal("candidates view accepted detail handles")
	}
	if _, err := parseCloudAgentModelQueryOptions("bogus", 0, 0, nil); err == nil {
		t.Fatal("unknown view accepted")
	}
	if _, err := parseCloudAgentModelQueryOptions("candidates", 0, cloudAgentModelQueryMaxLimit+1, nil); err == nil {
		t.Fatal("limit above the documented maximum accepted")
	}
}

// 详情必须只投影启用价档与真实能力分段，而不是顶层 inputs/options。
func TestCloudAgentModelDetailsProjectBillableCombinations(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	if err := db.Create(&model.ChannelModelPriceTier{ID: "disabled-tier", ChannelModelID: "video-cm", SelectorKey: `{"vquality":"disabled-marker"}`, SelectorJSON: `{"vquality":"disabled-marker"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: false, Resolution: "disabled-marker"}).Error; err != nil {
		t.Fatal(err)
	}
	list, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil || len(list.Models) == 0 {
		t.Fatalf("candidates: %v %+v", err, list)
	}
	details, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewDetails, DetailIDs: []string{list.Models[0].SelectionID}})
	if err != nil || len(details.Models) != 1 || details.Models[0].Details == nil {
		t.Fatalf("details: %v %+v", err, details)
	}
	detail := details.Models[0].Details
	if len(detail.BillableCombinations) == 0 {
		t.Fatal("billable combinations missing")
	}
	inputs, ok := detail.InputConstraints.(map[string]InputConstraint)
	if !ok || inputs["image"].Max <= 0 {
		t.Fatalf("real reference limits missing: %#v", detail.InputConstraints)
	}
	options, ok := detail.OptionConstraints.(map[string]OptionConstraint)
	if !ok || len(options) == 0 {
		t.Fatalf("real option constraints missing: %#v", detail.OptionConstraints)
	}
	if _, exists := options["durationSeconds"]; !exists {
		t.Fatalf("public duration constraint missing: %#v", options)
	}
	if _, exists := options["quality"]; !exists {
		t.Fatalf("public quality constraint missing: %#v", options)
	}
	if _, leaked := options["videoSeconds"]; leaked {
		t.Fatalf("internal duration key leaked: %#v", options)
	}
	if _, leaked := options["vquality"]; leaked {
		t.Fatalf("internal quality key leaked: %#v", options)
	}
	for _, combination := range detail.BillableCombinations {
		if stringValue(combination["billingMode"]) == "" {
			t.Fatalf("combination without billing mode: %+v", combination)
		}
		if stringValue(combination["resolution"]) == "disabled-marker" {
			t.Fatalf("disabled price tier leaked: %+v", combination)
		}
	}
}

// 组价只按行数换算单行金额，未成功核价的候选使 complete=false，不伪造完整总价。
func TestCloudAgentGroupQuoteRowCount(t *testing.T) {
	catalog := &cloudAgentModelQueryResult{Models: []cloudAgentModelCandidate{{SelectionID: "s1", Quote: &cloudAgentModelQuote{Status: "available", AmountMicrocredits: 100, Estimated: true}}, {SelectionID: "s2"}}}
	group := cloudAgentGroupQuote(catalog, 3)
	if group == nil || group["rowCount"] != 3 || group["complete"] != false {
		t.Fatalf("group quote: %+v", group)
	}
	quotes := group["quotes"].([]map[string]any)
	if len(quotes) != 1 || quotes[0]["amountMicrocredits"] != int64(300) || quotes[0]["estimated"] != true {
		t.Fatalf("row quote: %+v", quotes)
	}
	if cloudAgentGroupQuote(catalog, 0) != nil || cloudAgentGroupQuote(nil, 2) != nil {
		t.Fatal("invalid group quote should be nil")
	}
}

// 改价后同参重查必须反映当前价格档，而不是复用旧结果。
func TestCloudAgentModelQueryReflectsPriceChange(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	first, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil || len(first.Models) == 0 || first.Models[0].Quote == nil {
		t.Fatalf("first query: %v %+v", err, first)
	}
	before := first.Models[0].Quote.AmountMicrocredits
	if err := db.Model(&model.ChannelModelPriceTier{}).Where("id = ?", "video-tier").Update("unit_price_microcredits", 7).Error; err != nil {
		t.Fatal(err)
	}
	second, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "video"}, map[string]any{}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil || len(second.Models) == 0 || second.Models[0].Quote == nil {
		t.Fatalf("second query: %v %+v", err, second)
	}
	if second.Models[0].Quote.AmountMicrocredits == before {
		t.Fatalf("price change not reflected: %d", before)
	}
}

// 从真实 cloudAgentQueryModels 入口读取分镜多行：相同意图合组、不同时长分组、
// 缺行单独报告，组价按行数换算而不是把单行价格当整批。
func TestCloudAgentModelQueryStoryboardRealEntry(t *testing.T) {
	s, db, _, _ := storyboardMediaFixture(t)
	canvas, _, doc, err := s.repo.CanvasDocumentMap("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	nodes, _ := creationObjects(doc["nodes"])
	board := nodes["board"]
	if board == nil {
		t.Fatal("storyboard fixture missing board")
	}
	metadata, _ := board["metadata"].(map[string]any)
	storyboard, _ := metadata["storyboard"].(map[string]any)
	rows, _ := storyboard["rows"].([]any)
	if len(rows) != 1 {
		t.Fatalf("unexpected fixture rows: %d", len(rows))
	}
	base, _ := rows[0].(map[string]any)
	for _, sample := range []struct {
		id      string
		seconds float64
	}{{"row-5b", 5}, {"row-10", 10}} {
		clone := map[string]any{}
		for key, value := range base {
			clone[key] = value
		}
		clone["id"], clone["durationSeconds"] = sample.id, sample.seconds
		rows = append(rows, clone)
	}
	storyboard["rows"] = rows
	if err := s.repo.UpsertCanvasDocument(canvas, doc); err != nil {
		t.Fatal(err)
	}
	out, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowIds":["row","row-5b","row-10","missing-row"]}`)
	if err != nil {
		t.Fatalf("real storyboard query failed: %v", err)
	}
	result, _ := out.(map[string]any)
	groups, _ := result["groups"].([]map[string]any)
	if len(groups) != 2 {
		t.Fatalf("expected 5s/10s to form two groups, got %d: %+v", len(groups), groups)
	}
	rowResults, _ := result["rows"].([]any)
	issues, grouped := 0, 0
	for _, item := range rowResults {
		entry, _ := item.(map[string]any)
		if entry["issue"] != nil {
			issues++
			continue
		}
		grouped++
	}
	if issues != 1 || grouped != 3 {
		t.Fatalf("per-row status wrong: issues=%d grouped=%d rows=%+v", issues, grouped, rowResults)
	}
	priced := 0
	for _, group := range groups {
		quote, _ := group["quote"].(map[string]any)
		if quote == nil {
			continue
		}
		priced++
		rowCount := group["rowCount"].(int)
		if quote["rowCount"] != rowCount || quote["complete"] != true {
			t.Fatalf("group quote shape: %+v rowCount=%d", quote, rowCount)
		}
		quotes, _ := quote["quotes"].([]map[string]any)
		if len(quotes) == 0 {
			t.Fatalf("priced group without candidate quotes: %+v", quote)
		}
		for _, item := range quotes {
			if item["amountMicrocredits"].(int64) <= 0 {
				t.Fatalf("non-positive group amount: %+v", item)
			}
		}
	}
	if priced == 0 {
		t.Fatal("no group reached a real quote")
	}
	if result["parsedComplete"] != false || result["failedRows"] != 1 || result["requestedRows"] != 4 || result["resolvedRows"] != 3 {
		t.Fatalf("request completeness missing: %+v", result)
	}
	singlePerRow := func(rowID string) map[string]int64 {
		out, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowIds":["`+rowID+`"]}`)
		if err != nil {
			t.Fatalf("single-row query %s failed: %v", rowID, err)
		}
		groups, _ := out.(map[string]any)["groups"].([]map[string]any)
		catalog, _ := groups[0]["catalog"].(*cloudAgentModelQueryResult)
		prices := map[string]int64{}
		for _, model := range catalog.Models {
			if model.Quote != nil {
				prices[model.SelectionID] = model.Quote.AmountMicrocredits
			}
			for _, field := range model.DefaultedFields {
				if field == "durationSeconds" {
					t.Fatalf("row duration must not be a model default field: %+v", model)
				}
			}
		}
		return prices
	}
	base5, base10 := singlePerRow("row-5b"), singlePerRow("row-10")
	if len(base5) == 0 {
		t.Fatal("5s single-row quote missing")
	}
	twoRows, tenRow := false, false
	for _, group := range groups {
		rowCount := group["rowCount"].(int)
		ids, _ := group["rowIds"].([]string)
		if len(ids) != rowCount {
			t.Fatalf("rowIds/rowCount mismatch: %+v", group)
		}
		resolved, _ := group["resolvedSpecs"].(map[string]any)
		seconds, _ := resolved["durationSeconds"].(int)
		catalog, _ := group["catalog"].(*cloudAgentModelQueryResult)
		for _, model := range catalog.Models {
			for _, field := range model.DefaultedFields {
				if field == "durationSeconds" {
					t.Fatalf("row duration must not be a model default field: %+v", model)
				}
			}
		}
		quote, _ := group["quote"].(map[string]any)
		switch {
		case rowCount == 2:
			twoRows = true
			if seconds != 5 {
				t.Fatalf("two-row group duration = %d, want 5: %+v", seconds, group)
			}
			if quote == nil || quote["complete"] != true || quote["rowCount"] != 2 {
				t.Fatalf("two-row group quote: %+v", group)
			}
			for _, item := range quote["quotes"].([]map[string]any) {
				base, known := base5[item["selectionId"].(string)]
				if !known {
					t.Fatalf("two-row group carries unknown selection: %+v", item)
				}
				if item["amountMicrocredits"].(int64) != base*2 {
					t.Fatalf("group amount is not 2x single-row amount: %+v base=%d", item, base)
				}
			}
		case rowCount == 1 && seconds == 10:
			tenRow = true
			if len(base10) == 0 {
				if quote != nil {
					t.Fatalf("unsupported 10s row still priced: %+v", quote)
				}
				if group["quoteStatus"] == nil || group["quoteStatus"] == "priced" {
					t.Fatalf("missing reason for unpriced 10s group: %+v", group)
				}
				continue
			}
			if quote == nil {
				t.Fatalf("10s group should be priced: %+v", group)
			}
			for _, item := range quote["quotes"].([]map[string]any) {
				base, known := base10[item["selectionId"].(string)]
				if !known || item["amountMicrocredits"].(int64) != base {
					t.Fatalf("10s group amount mismatch: %+v base=%d", item, base)
				}
			}
		}
	}
	if !twoRows || !tenRow {
		t.Fatalf("grouping incomplete: twoRows=%v tenRow=%v groups=%+v", twoRows, tenRow, groups)
	}
	if _, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowIds":["row-5b"],"durationSeconds":15}`); err == nil {
		t.Fatal("multi-row query accepted explicit durationSeconds")
	}
	if err := db.Model(&model.ChannelModel{}).Where("id = ?", "video-cm").Update("enabled", false).Error; err != nil {
		t.Fatal(err)
	}
	blockedOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowIds":["row","row-5b"]}`)
	if err != nil {
		t.Fatalf("blocked storyboard query failed: %v", err)
	}
	for _, group := range blockedOut.(map[string]any)["groups"].([]map[string]any) {
		if group["quote"] != nil || group["quoteStatus"] != "no_match" {
			t.Fatalf("disabled model group must report no_match: %+v", group)
		}
	}
	if err := db.Model(&model.ChannelModel{}).Where("id = ?", "video-cm").Update("enabled", true).Error; err != nil {
		t.Fatal(err)
	}
	excludedOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","view":"excluded","storyboardNodeId":"board","storyboardRowIds":["row-5b"]}`)
	if err != nil {
		t.Fatalf("excluded storyboard query failed: %v", err)
	}
	for _, group := range excludedOut.(map[string]any)["groups"].([]map[string]any) {
		if group["quote"] != nil || group["quoteStatus"] != "view_without_quotes" {
			t.Fatalf("excluded view must not report quotes: %+v", group)
		}
	}
	noMatchOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"audio"}`)
	if err != nil {
		t.Fatalf("no-match query failed: %v", err)
	}
	if result, ok := noMatchOut.(*cloudAgentModelQueryResult); !ok || result.Status != "no_match" || result.Page == nil {
		t.Fatalf("no-match contract: %#v", noMatchOut)
	}
}

// 真正 storyboardRowId 入口：行时长属于行事实，不是模型默认；显式给全其余规格时
// basis 必须仍是 explicit_intent；details 与 billableCombinations 只出现公开键。
func TestCloudAgentStoryboardSingleRowProvenanceAndQuoteStates(t *testing.T) {
	s, db, _, _ := storyboardMediaFixture(t)
	canvas, _, doc, err := s.repo.CanvasDocumentMap("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	nodes, _ := creationObjects(doc["nodes"])
	board := nodes["board"]
	metadata, _ := board["metadata"].(map[string]any)
	storyboard, _ := metadata["storyboard"].(map[string]any)
	rows, _ := storyboard["rows"].([]any)
	base, _ := rows[0].(map[string]any)
	clone := func(id string, seconds float64) {
		item := map[string]any{}
		for key, value := range base {
			item[key] = value
		}
		item["id"], item["durationSeconds"] = id, seconds
		rows = append(rows, item)
	}
	clone("row-5b", 5)
	clone("row-10b", 10)
	storyboard["rows"] = rows
	if err := s.repo.UpsertCanvasDocument(canvas, doc); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ChannelModelPriceTier{ID: "tier-10", ChannelModelID: "video-cm", SelectorKey: `{"videoSeconds":"10"}`, SelectorJSON: `{"videoSeconds":"10"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	out, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowId":"row-5b","size":"9:16","quality":"720p","videoGenerateAudio":false}`)
	if err != nil {
		t.Fatalf("true single-row query failed: %v", err)
	}
	single, _ := out.(*cloudAgentModelQueryResult)
	if single == nil || len(single.Models) == 0 {
		t.Fatalf("true single-row query returned no candidate: %#v", out)
	}
	singleJSON, err := json.Marshal(single)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Models []struct {
			DefaultedFields []string `json:"defaultedFields"`
			Quote           struct {
				Basis string `json:"basis"`
			} `json:"quote"`
		} `json:"models"`
	}
	if err := json.Unmarshal(singleJSON, &decoded); err != nil {
		t.Fatalf("serialized single-row result is not valid JSON: %v", err)
	}
	for _, item := range decoded.Models {
		for _, field := range item.DefaultedFields {
			if field == "durationSeconds" {
				t.Fatalf("serialized defaultedFields contains row duration: %s", singleJSON)
			}
		}
		if len(item.DefaultedFields) != 0 {
			t.Fatalf("fully explicit request still reports defaults: %s", singleJSON)
		}
		if item.Quote.Basis != "explicit_intent" {
			t.Fatalf("serialized basis = %q, want explicit_intent", item.Quote.Basis)
		}
	}
	detailsOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","view":"details","detailSelectionIds":["`+single.Models[0].SelectionID+`"],"storyboardNodeId":"board","storyboardRowId":"row-5b","size":"9:16","quality":"720p","videoGenerateAudio":false}`)
	if err != nil {
		t.Fatalf("single-row details failed: %v", err)
	}
	details, _ := detailsOut.(*cloudAgentModelQueryResult)
	if details == nil || len(details.Models) != 1 || details.Models[0].Details == nil {
		t.Fatalf("single-row details shape: %#v", detailsOut)
	}
	detailsJSON, err := json.Marshal(details.Models)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(detailsJSON), `"videoSeconds"`) || strings.Contains(string(detailsJSON), `"vquality"`) {
		t.Fatalf("details leaked internal keys: %s", detailsJSON)
	}
	var detailDecoded []struct {
		DefaultedFields []string `json:"defaultedFields"`
		Quote           struct {
			Basis string `json:"basis"`
		} `json:"quote"`
	}
	if err := json.Unmarshal(detailsJSON, &detailDecoded); err != nil {
		t.Fatal(err)
	}
	for _, item := range detailDecoded {
		for _, field := range item.DefaultedFields {
			if field == "durationSeconds" {
				t.Fatalf("details defaultedFields contains row duration: %s", detailsJSON)
			}
		}
		if item.Quote.Basis != "explicit_intent" {
			t.Fatalf("details basis = %q, want explicit_intent", item.Quote.Basis)
		}
	}
	outAll, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowIds":["row","row-5b","row-10b"]}`)
	if err != nil {
		t.Fatalf("multi-row query failed: %v", err)
	}
	groups, _ := outAll.(map[string]any)["groups"].([]map[string]any)
	if len(groups) != 2 {
		t.Fatalf("expected 5s/10s groups, got %d: %+v", len(groups), groups)
	}
	singleQuote := func(rowID string) int64 {
		singleOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","storyboardNodeId":"board","storyboardRowId":"`+rowID+`"}`)
		if err != nil {
			t.Fatalf("single %s quote failed: %v", rowID, err)
		}
		models := singleOut.(*cloudAgentModelQueryResult).Models
		if len(models) == 0 || models[0].Quote == nil {
			t.Fatalf("single %s has no quote", rowID)
		}
		return models[0].Quote.AmountMicrocredits
	}
	base5, base10 := singleQuote("row-5b"), singleQuote("row-10b")
	for _, group := range groups {
		rowCount := group["rowCount"].(int)
		ids, _ := group["rowIds"].([]string)
		resolved, _ := group["resolvedSpecs"].(map[string]any)
		seconds, _ := resolved["durationSeconds"].(int)
		quote, _ := group["quote"].(map[string]any)
		if quote == nil {
			t.Fatalf("group without quote: %+v", group)
		}
		quotes := quote["quotes"].([]map[string]any)
		if len(quotes) != 1 {
			t.Fatalf("unexpected candidates: %+v", quotes)
		}
		amount := quotes[0]["amountMicrocredits"].(int64)
		switch {
		case rowCount == 2 && seconds == 5:
			if len(ids) != 2 || ids[0] != "row" || ids[1] != "row-5b" {
				t.Fatalf("two-row ids: %+v", ids)
			}
			if amount != base5*2 {
				t.Fatalf("two-row amount = %d, want %d", amount, base5*2)
			}
		case rowCount == 1 && seconds == 10:
			if len(ids) != 1 || ids[0] != "row-10b" {
				t.Fatalf("10s row ids: %+v", ids)
			}
			if amount != base10 {
				t.Fatalf("10s amount = %d, want %d", amount, base10)
			}
		default:
			t.Fatalf("unexpected group: %+v", group)
		}
	}
	emptyOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","offset":999,"storyboardNodeId":"board","storyboardRowIds":["row-5b"]}`)
	if err != nil {
		t.Fatalf("empty page query failed: %v", err)
	}
	for _, group := range emptyOut.(map[string]any)["groups"].([]map[string]any) {
		if group["quote"] != nil || group["quoteStatus"] != "empty_page" {
			t.Fatalf("empty page must not report a quote: %+v", group)
		}
	}
}

// 图片 size preset × resolution：合法默认映射与联动；2k 无启用价档不得成为候选。
func TestCloudAgentImageSizeResolutionLinkage(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceGrokImage), "combo-image")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"16:9", "9:16"}, Default: "9:16", Presets: []ImageSizePreset{
		{Tier: "1k", Ratio: "16:9", Size: "1024x576", Width: 1024, Height: 576},
		{Tier: "2k", Ratio: "16:9", Size: "2048x1152", Width: 2048, Height: 1152},
		{Tier: "1k", Ratio: "9:16", Size: "576x1024", Width: 576, Height: 1024},
		{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	}}
	capability.Image.Resolution = ImageResolutionConfig{Supported: true, Values: []string{"1k", "2k"}, Default: "1k"}
	for index := range capability.Image.Parameters {
		if capability.Image.Parameters[index].Name == "imageResolution" {
			capability.Image.Parameters[index].Pricing = true
		}
	}
	if err := db.Create(&model.ChannelModel{ID: "combo-image", ChannelID: "channel", ModelKey: "combo-image", DisplayName: "组合图片", Capability: "image", Protocol: model.ChannelInterfaceGrokImage, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "fixed_request", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tier := range []model.ChannelModelPriceTier{
		{ID: "image-1k", ChannelModelID: "combo-image", SelectorKey: `{"imageResolution":"1k"}`, SelectorJSON: `{"imageResolution":"1k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 2, PriceConfigured: true, Enabled: true},
		{ID: "image-2k", ChannelModelID: "combo-image", SelectorKey: `{"imageResolution":"2k"}`, SelectorJSON: `{"imageResolution":"2k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 4, PriceConfigured: true, Enabled: false},
	} {
		item := tier
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	allowedOut, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "image", Options: map[string]any{"size": "16:9", "imageResolution": "1k"}}, map[string]any{"size": "16:9", "imageResolution": "1k"}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil {
		t.Fatalf("enabled image combination failed: %v", err)
	}
	if len(allowedOut.Models) == 0 {
		t.Fatalf("enabled image combination is not a candidate: %+v", allowedOut)
	}
	candidate := allowedOut.Models[0]
	details, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "image", Options: map[string]any{"size": "16:9", "imageResolution": "1k"}}, map[string]any{"size": "16:9", "imageResolution": "1k"}, cloudAgentModelQueryOptions{View: cloudAgentModelViewDetails, DetailIDs: []string{candidate.SelectionID}})
	if err != nil || len(details.Models) != 1 || details.Models[0].Details == nil {
		t.Fatalf("image details failed: %v %+v", err, details)
	}
	detail := details.Models[0].Details
	size, _ := detail.ImageSize.(*CapabilityImageSize)
	if size == nil || len(size.Presets) != 4 {
		t.Fatalf("image size presets missing: %#v", detail.ImageSize)
	}
	if len(detail.BillableCombinations) != 1 {
		t.Fatalf("only the enabled resolution should be billable: %#v", detail.BillableCombinations)
	}
	blockedOut, err := s.cloudAgentModelQuery("user", ModelRequestIntent{Capability: "image", Options: map[string]any{"size": "9:16", "imageResolution": "2k"}}, map[string]any{"size": "9:16", "imageResolution": "2k"}, cloudAgentModelQueryOptions{View: cloudAgentModelViewCandidates, Limit: 20})
	if err != nil {
		t.Fatalf("disabled image combination failed: %v", err)
	}
	if len(blockedOut.Models) != 0 {
		t.Fatalf("disabled resolution became a candidate: %+v", blockedOut.Models)
	}
	pricingReason := false
	for _, summary := range blockedOut.ExcludedSummary {
		if summary.Kind == "pricing_tier" && summary.Count > 0 {
			pricingReason = true
		}
	}
	if !pricingReason {
		t.Fatalf("disabled resolution missing pricing reason: %+v", blockedOut.ExcludedSummary)
	}
}

// 能力四组合（quality×duration）只有一个启用价档：真实公开入口准入与详情一致。
func TestCloudAgentFourCombinationOnlyOneBillableTier(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceVolcengineArkVideo), "combo-video")
	if err := db.Create(&model.ChannelModel{ID: "combo-video", ChannelID: "channel", ModelKey: "combo-video", DisplayName: "组合视频", Capability: "video", Protocol: model.ChannelInterfaceVolcengineArkVideo, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "per_second", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tier := range []model.ChannelModelPriceTier{
		{ID: "video-720-5", ChannelModelID: "combo-video", SelectorKey: `{"vquality":"720p","videoSeconds":"5"}`, SelectorJSON: `{"vquality":"720p","videoSeconds":"5"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: true},
		{ID: "video-720-10", ChannelModelID: "combo-video", SelectorKey: `{"vquality":"720p","videoSeconds":"10"}`, SelectorJSON: `{"vquality":"720p","videoSeconds":"10"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: false},
		{ID: "video-1080-5", ChannelModelID: "combo-video", SelectorKey: `{"vquality":"1080p","videoSeconds":"5"}`, SelectorJSON: `{"vquality":"1080p","videoSeconds":"5"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: false},
		{ID: "video-1080-10", ChannelModelID: "combo-video", SelectorKey: `{"vquality":"1080p","videoSeconds":"10"}`, SelectorJSON: `{"vquality":"1080p","videoSeconds":"10"}`, BillingMode: "per_second", UnitPriceMicrocredits: 1, PriceConfigured: true, Enabled: false},
	} {
		item := tier
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	reloaded, err := s.repo.ChannelModel("combo-video")
	if err != nil {
		t.Fatal(err)
	}
	if len(reloaded.PriceTiers) != 4 {
		t.Fatalf("expected four persisted tiers, got %d: %+v", len(reloaded.PriceTiers), reloaded.PriceTiers)
	}
	for _, tier := range reloaded.PriceTiers {
		if tier.ChannelModelID != "combo-video" || tier.SelectorJSON == "" || tier.SelectorJSON == "{}" {
			t.Fatalf("tier fixture not persisted with selector: %+v", tier)
		}
	}
	query := func(quality string, seconds int) *cloudAgentModelQueryResult {
		out, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","quality":"`+quality+`","durationSeconds":`+fmt.Sprint(seconds)+`}`)
		if err != nil {
			t.Fatalf("query %s/%ds failed: %v", quality, seconds, err)
		}
		return out.(*cloudAgentModelQueryResult)
	}
	targetID := func(result *cloudAgentModelQueryResult) string {
		for _, candidate := range result.Models {
			selection, err := s.resolveCloudAgentSelectionID("user", candidate.SelectionID)
			if err == nil && selection.ChannelModelID == "combo-video" {
				return candidate.SelectionID
			}
		}
		return ""
	}
	enabled := query("720p", 5)
	selectionID := targetID(enabled)
	if selectionID == "" {
		t.Fatalf("enabled combination missing for combo-video: %+v", enabled.Models)
	}
	detailsOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","view":"details","detailSelectionIds":["`+selectionID+`"],"quality":"720p","durationSeconds":5}`)
	if err != nil {
		t.Fatalf("details failed: %v", err)
	}
	detail := detailsOut.(*cloudAgentModelQueryResult).Models[0].Details
	if detail == nil || len(detail.BillableCombinations) != 1 {
		t.Fatalf("details must expose exactly the enabled combination: %+v", detail)
	}
	selector, _ := detail.BillableCombinations[0]["selector"].(map[string]string)
	if selector["quality"] != "720p" || selector["durationSeconds"] != "5" {
		t.Fatalf("selector not public/expected: %#v (%T)", detail.BillableCombinations[0]["selector"], detail.BillableCombinations[0]["selector"])
	}
	options, ok := detail.OptionConstraints.(map[string]OptionConstraint)
	if !ok {
		t.Fatalf("option constraints missing: %#v", detail.OptionConstraints)
	}
	if len(options["quality"].Values) < 2 || len(options["durationSeconds"].Values) != 0 && options["durationSeconds"].Min == nil {
		t.Fatalf("quality/duration constraints missing: %#v", options)
	}
	for _, tc := range []struct {
		quality string
		seconds int
	}{
		{"720p", 10}, {"1080p", 5}, {"1080p", 10},
	} {
		result := query(tc.quality, tc.seconds)
		if targetID(result) != "" {
			t.Fatalf("disabled combination %s/%ds became a candidate", tc.quality, tc.seconds)
		}
		excludedOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"video","view":"excluded","quality":"`+tc.quality+`","durationSeconds":`+fmt.Sprint(tc.seconds)+`}`)
		if err != nil {
			t.Fatalf("excluded query failed: %v", err)
		}
		excluded := excludedOut.(*cloudAgentModelQueryResult)
		found := false
		for _, item := range excluded.ExcludedModels {
			if item.DisplayName != "组合视频" {
				continue
			}
			for _, reason := range item.Reasons {
				if reason.Kind == "pricing_tier" {
					found = true
				}
			}
		}
		if !found {
			t.Fatalf("disabled combination %s/%ds missing pricing_tier reason: %+v", tc.quality, tc.seconds, result.ExcludedSummary)
		}
	}
}

// 稀疏 preset 配对：查询与提交必须同拒，且查询不产生任务/账单；合法配对正常报价。
func TestCloudAgentSparseImagePresetQueryMatchesSubmit(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceGrokImage), "sparse-image")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"16:9", "9:16"}, Default: "16:9", Presets: []ImageSizePreset{
		{Tier: "1k", Ratio: "16:9", Size: "1024x576", Width: 1024, Height: 576},
		{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	}}
	capability.Image.Resolution = ImageResolutionConfig{Supported: true, Values: []string{"1k", "2k"}, Default: "1k"}
	for index := range capability.Image.Parameters {
		if capability.Image.Parameters[index].Name == "imageResolution" {
			capability.Image.Parameters[index].Pricing = true
		}
	}
	if err := db.Create(&model.ChannelModel{ID: "sparse-image", ChannelID: "channel", ModelKey: "sparse-image", DisplayName: "稀疏图片", Capability: "image", Protocol: model.ChannelInterfaceGrokImage, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "fixed_request", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tier := range []model.ChannelModelPriceTier{
		{ID: "sparse-1k", ChannelModelID: "sparse-image", SelectorKey: `{"imageResolution":"1k"}`, SelectorJSON: `{"imageResolution":"1k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 2, PriceConfigured: true, Enabled: true},
		{ID: "sparse-2k", ChannelModelID: "sparse-image", SelectorKey: `{"imageResolution":"2k"}`, SelectorJSON: `{"imageResolution":"2k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 4, PriceConfigured: true, Enabled: true},
	} {
		item := tier
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	intent := ModelRequestIntent{Capability: "image", Options: map[string]any{"size": "16:9", "imageResolution": "2k"}}
	input := quoteInput(intent, "sparse-image")
	input["config"].(map[string]any)["channelId"] = "channel"
	if err := s.ValidateTaskCapability(input); err == nil {
		t.Fatal("submit-path capability validation accepted the missing preset pairing")
	}
	var tasksBefore, ordersBefore int64
	if err := db.Model(&model.Task{}).Count(&tasksBefore).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&ordersBefore).Error; err != nil {
		t.Fatal(err)
	}
	missingOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"image","size":"16:9","imageResolution":"2k"}`)
	if err != nil {
		t.Fatalf("missing pairing query failed: %v", err)
	}
	missing := missingOut.(*cloudAgentModelQueryResult)
	for _, candidate := range missing.Models {
		selection, resolveErr := s.resolveCloudAgentSelectionID("user", candidate.SelectionID)
		if resolveErr == nil && selection.ChannelModelID == "sparse-image" {
			t.Fatalf("missing preset pairing became a candidate: %+v", candidate)
		}
	}
	excludedOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"image","view":"excluded","size":"16:9","imageResolution":"2k"}`)
	if err != nil {
		t.Fatalf("excluded view failed: %v", err)
	}
	sizeReason := false
	for _, item := range excludedOut.(*cloudAgentModelQueryResult).ExcludedModels {
		if item.DisplayName != "稀疏图片" {
			continue
		}
		for _, reason := range item.Reasons {
			if reason.Kind == "option" && reason.Field == "size" && strings.TrimSpace(reason.Message) != "" {
				sizeReason = true
			}
		}
	}
	if !sizeReason {
		t.Fatalf("missing pairing has no capability exclusion: %+v", missing.ExcludedSummary)
	}
	var tasksAfter, ordersAfter int64
	if err := db.Model(&model.Task{}).Count(&tasksAfter).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&ordersAfter).Error; err != nil {
		t.Fatal(err)
	}
	if tasksBefore != tasksAfter || ordersBefore != ordersAfter {
		t.Fatalf("query produced side effects: tasks %d→%d orders %d→%d", tasksBefore, tasksAfter, ordersBefore, ordersAfter)
	}
	validOut, err := s.cloudAgentQueryModels("user", "agent-canvas", `{"mode":"image","size":"16:9","imageResolution":"1k"}`)
	if err != nil {
		t.Fatalf("valid pairing query failed: %v", err)
	}
	valid := validOut.(*cloudAgentModelQueryResult)
	found := false
	for _, candidate := range valid.Models {
		selection, resolveErr := s.resolveCloudAgentSelectionID("user", candidate.SelectionID)
		if resolveErr == nil && selection.ChannelModelID == "sparse-image" {
			found = true
			if candidate.Quote == nil || candidate.Quote.AmountMicrocredits <= 0 {
				t.Fatalf("valid pairing has no quote: %+v", candidate)
			}
		}
	}
	if !found {
		t.Fatalf("valid pairing missing from candidates: %+v", valid.Models)
	}
}

// 记录图片合法规格在 resolve 与 ValidateTaskCapability 前后的 config/capabilityOptions，
// 并断言共享报价最终 intent 与归一结果一致；不改变生产合同。
func TestCloudAgentImageCapabilityNormalizationEvidence(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceGrokImage), "evidence-image")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"16:9", "9:16"}, Default: "16:9", Presets: []ImageSizePreset{
		{Tier: "1k", Ratio: "16:9", Size: "1024x576", Width: 1024, Height: 576},
		{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	}}
	capability.Image.Resolution = ImageResolutionConfig{Supported: true, Values: []string{"1k", "2k"}, Default: "1k"}
	for index := range capability.Image.Parameters {
		if capability.Image.Parameters[index].Name == "imageResolution" {
			capability.Image.Parameters[index].Pricing = true
		}
	}
	if err := db.Create(&model.ChannelModel{ID: "evidence-image", ChannelID: "channel", ModelKey: "evidence-image", DisplayName: "归一图片", Capability: "image", Protocol: model.ChannelInterfaceGrokImage, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "fixed_request", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ChannelModelPriceTier{ID: "evidence-1k", ChannelModelID: "evidence-image", SelectorKey: `{"imageResolution":"1k"}`, SelectorJSON: `{"imageResolution":"1k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 2, PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	access, err := s.userGroupAccess("user")
	if err != nil {
		t.Fatal(err)
	}
	intent := ModelRequestIntent{Capability: "image", Options: map[string]any{"size": "16:9", "imageResolution": "1k"}}
	input := quoteInput(intent, "evidence-image")
	input["config"].(map[string]any)["channelId"] = "channel"
	snapshot := func(value map[string]any) (string, string) {
		config, _ := json.Marshal(value["config"])
		options, _ := json.Marshal(value["capabilityOptions"])
		return string(config), string(options)
	}
	configBefore, optionsBefore := snapshot(input)
	resolved, err := s.resolveSystemChannelModelSelection(access, input, "canvas_image", "")
	if err != nil {
		t.Fatalf("resolve failed: %v", err)
	}
	configAfterResolve, optionsAfterResolve := snapshot(resolved)
	if err := s.ValidateTaskCapability(resolved); err != nil {
		t.Fatalf("capability validation failed: %v", err)
	}
	configAfterValidate, optionsAfterValidate := snapshot(resolved)
	prepared, err := s.prepareChannelModelQuote("user", ChannelModelQuoteRequest{ChannelID: "channel", ModelKey: "evidence-image", Intent: intent})
	if err != nil {
		t.Fatalf("shared quote failed: %v", err)
	}
	effective, _ := json.Marshal(prepared.Intent.Options)
	t.Logf("config before=%s", configBefore)
	t.Logf("config after resolve=%s", configAfterResolve)
	t.Logf("config after validate=%s", configAfterValidate)
	t.Logf("capabilityOptions before=%s", optionsBefore)
	t.Logf("capabilityOptions after resolve=%s", optionsAfterResolve)
	t.Logf("capabilityOptions after validate=%s", optionsAfterValidate)
	t.Logf("effectiveSpecs=%s quote=%+v", effective, prepared.Quote)
	if prepared.Quote == nil || prepared.Quote.AmountMicrocredits <= 0 {
		t.Fatalf("shared quote missing: %+v", prepared.Quote)
	}
	var finalConfig map[string]any
	if err := json.Unmarshal([]byte(configAfterValidate), &finalConfig); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(finalConfig["imageResolution"]) != fmt.Sprint(prepared.Intent.Options["imageResolution"]) {
		t.Fatalf("shared quote used stale resolution: config=%v intent=%v", finalConfig["imageResolution"], prepared.Intent.Options["imageResolution"])
	}
}

// 图片公开查询 → 序列化 effectiveSpecs 原样回填 → 审批持久恢复 → 任务与账单预留相等。
func TestCloudAgentImageModelQueryApprovalRoundTrip(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceGrokImage), "roundtrip-image")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"16:9", "9:16"}, Default: "16:9", Presets: []ImageSizePreset{
		{Tier: "1k", Ratio: "16:9", Size: "1024x576", Width: 1024, Height: 576},
		{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	}}
	capability.Image.Resolution = ImageResolutionConfig{Supported: true, Values: []string{"1k", "2k"}, Default: "1k"}
	for index := range capability.Image.Parameters {
		if capability.Image.Parameters[index].Name == "imageResolution" {
			capability.Image.Parameters[index].Pricing = true
		}
	}
	if err := db.Create(&model.ChannelModel{ID: "roundtrip-image", ChannelID: "channel", ModelKey: "roundtrip-image", DisplayName: "往返图片", Capability: "image", Protocol: model.ChannelInterfaceGrokImage, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "fixed_request", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.ChannelModelPriceTier{ID: "roundtrip-1k", ChannelModelID: "roundtrip-image", SelectorKey: `{"imageResolution":"1k"}`, SelectorJSON: `{"imageResolution":"1k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 3, PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	query := `{"mode":"image","referenceNodeIds":["hero"],"size":"16:9","imageResolution":"1k"}`
	out, err := s.cloudAgentQueryModels("user", "agent-canvas", query)
	if err != nil {
		t.Fatal(err)
	}
	catalog, ok := out.(*cloudAgentModelQueryResult)
	if !ok || len(catalog.Models) != 1 {
		t.Fatalf("image query failed: %#v %v", out, err)
	}
	candidate := catalog.Models[0]
	wireSpecs, err := json.Marshal(candidate.EffectiveSpecs)
	if err != nil {
		t.Fatal(err)
	}
	_, _, doc, _ := s.repo.CanvasDocumentMap("user", "agent-canvas")
	args := cloudAgentMediaArgs{Mode: "image", Prompt: "静帧", NodeID: "image-roundtrip", Title: "静帧", SnapshotHash: cloudAgentCanvasHash(doc), ReferenceNodeIDs: []string{"hero"}}
	if err := json.Unmarshal(wireSpecs, &args); err != nil {
		t.Fatalf("copy effectiveSpecs failed: %v (%s)", err, wireSpecs)
	}
	args.SelectionID, args.ChannelID, args.ChannelModelKey = candidate.SelectionID, "", ""
	run, state := agentMediaRun(t, s, args, "request_approval")
	var fields map[string]any
	_ = json.Unmarshal([]byte(state.Calls[0].Function.Arguments), &fields)
	for _, key := range []string{"logicalModelId", "channelId", "channelModelKey"} {
		delete(fields, key)
	}
	raw, _ := json.Marshal(fields)
	state.Calls[0].Function.Arguments = string(raw)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if state.Approval == nil || state.Approval.Prepared == nil {
		t.Fatalf("missing image approval: %+v", state.Events)
	}
	if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	_, state = agentMediaBatchState(t, s, run.ID)
	if state.MediaTaskID == "" {
		t.Fatalf("approved image call did not create a task: %+v", state.Events)
	}
	task, err := s.repo.TaskForUser("user", state.MediaTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Type != "canvas_image" || task.Model != "roundtrip-image" {
		t.Fatalf("image task changed: type=%s model=%s", task.Type, task.Model)
	}
	var input map[string]any
	if err := json.Unmarshal([]byte(task.InputJSON), &input); err != nil {
		t.Fatal(err)
	}
	config := input["config"].(map[string]any)
	if config["channelId"] != "channel" || config["channelModelKey"] != "roundtrip-image" || config["priceTierId"] != "roundtrip-1k" {
		t.Fatalf("image route/tier changed: %+v", config)
	}
	if fmt.Sprint(config["imageResolution"]) != fmt.Sprint(candidate.EffectiveSpecs["imageResolution"]) {
		t.Fatalf("image resolution differs: config=%v public=%v", config["imageResolution"], candidate.EffectiveSpecs["imageResolution"])
	}
	if fmt.Sprint(config["size"]) != fmt.Sprint(candidate.EffectiveSpecs["size"]) {
		t.Fatalf("image size differs: config=%v public=%v", config["size"], candidate.EffectiveSpecs["size"])
	}
	orders, err := s.repo.BillingOrdersByTaskIDs("user", []string{task.ID})
	if err != nil || len(orders) != 1 {
		t.Fatalf("image billing orders: %+v %v", orders, err)
	}
	if orders[task.ID].AmountMicrocredits != candidate.Quote.AmountMicrocredits {
		t.Fatalf("image quote %d differs from reservation %d", candidate.Quote.AmountMicrocredits, orders[task.ID].AmountMicrocredits)
	}
}

// 缺 preset 配对经真实准备入口拒绝：字段为 size，任务/账单不增加。
func TestCloudAgentSparsePresetRealPrepareRejects(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceGrokImage), "sparse-image")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"16:9", "9:16"}, Default: "16:9", Presets: []ImageSizePreset{
		{Tier: "1k", Ratio: "16:9", Size: "1024x576", Width: 1024, Height: 576},
		{Tier: "2k", Ratio: "9:16", Size: "1152x2048", Width: 1152, Height: 2048},
	}}
	capability.Image.Resolution = ImageResolutionConfig{Supported: true, Values: []string{"1k", "2k"}, Default: "1k"}
	for index := range capability.Image.Parameters {
		if capability.Image.Parameters[index].Name == "imageResolution" {
			capability.Image.Parameters[index].Pricing = true
		}
	}
	if err := db.Create(&model.ChannelModel{ID: "sparse-image", ChannelID: "channel", ModelKey: "sparse-image", DisplayName: "稀疏图片", Capability: "image", Protocol: model.ChannelInterfaceGrokImage, CapabilityConfigJSON: mustEncodeModelCapabilityConfig(t, capability), BillingMode: "fixed_request", PriceConfigured: true, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	for _, tier := range []model.ChannelModelPriceTier{
		{ID: "sparse-1k", ChannelModelID: "sparse-image", SelectorKey: `{"imageResolution":"1k"}`, SelectorJSON: `{"imageResolution":"1k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 2, PriceConfigured: true, Enabled: true},
		{ID: "sparse-2k", ChannelModelID: "sparse-image", SelectorKey: `{"imageResolution":"2k"}`, SelectorJSON: `{"imageResolution":"2k"}`, BillingMode: "fixed_request", UnitPriceMicrocredits: 4, PriceConfigured: true, Enabled: true},
	} {
		item := tier
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	_, _, doc, _ := s.repo.CanvasDocumentMap("user", "agent-canvas")
	args := cloudAgentMediaArgs{Mode: "image", Prompt: "静帧", NodeID: "image-sparse", Title: "静帧", ChannelID: "channel", ChannelModelKey: "sparse-image", Size: "16:9", ImageResolution: "2k", SnapshotHash: cloudAgentCanvasHash(doc), ReferenceNodeIDs: []string{"hero"}}
	run, state := agentMediaRun(t, s, args, "auto")
	var tasksBefore, ordersBefore int64
	if err := db.Model(&model.Task{}).Count(&tasksBefore).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&ordersBefore).Error; err != nil {
		t.Fatal(err)
	}
	request, _, prepErr := s.prepareCloudAgentInternalMedia(run, &state, agentMediaCall(args), args)
	if prepErr != nil {
		t.Fatalf("prepare failed before create: %v", prepErr)
	}
	_, err := s.CreateTask("user", request)
	if err == nil {
		t.Fatal("CreateTask accepted the missing preset pairing")
	}
	var argumentErr *modelCapabilityArgumentError
	if !errors.As(err, &argumentErr) {
		t.Fatalf("expected typed capability error, got %T %v", err, err)
	}
	if argumentErr.Field != "size" {
		t.Fatalf("expected size field error, got %s/%s", argumentErr.Field, argumentErr.Issue)
	}
	var tasksAfter, ordersAfter int64
	if err := db.Model(&model.Task{}).Count(&tasksAfter).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Count(&ordersAfter).Error; err != nil {
		t.Fatal(err)
	}
	if tasksBefore != tasksAfter || ordersBefore != ordersAfter {
		t.Fatalf("rejected prepare had side effects: tasks %d→%d orders %d→%d", tasksBefore, tasksAfter, ordersBefore, ordersAfter)
	}
}

// generate_media 的权威描述不得再推荐旧三字段；旧字段只在拒绝说明中出现。
func TestGenerateMediaDescriptionsDoNotRecommendLegacySelection(t *testing.T) {
	raw, err := os.ReadFile("../../../agent/harness/TOOL_SCHEMA.json")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, forbidden := range []string{"旧式模型选择", "旧式渠道选择", "旧式渠道模型键"} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("tool contract still recommends legacy selection: %s", forbidden)
		}
	}
	if !strings.Contains(text, "selectionId") {
		t.Fatal("tool contract missing selectionId guidance")
	}
}
