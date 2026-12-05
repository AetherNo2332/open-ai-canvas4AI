package generation

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// WorkflowField 是云端工作流字段描述。Value 与 FieldValue 兼容来源项目
// 的两种命名；Source 可取 referenceImage/referenceVideo/referenceAudio/mask。
type WorkflowField struct {
	ID             string        `json:"id"`
	NodeID         string        `json:"nodeId"`
	ClassType      string        `json:"classType,omitempty"`
	FieldName      string        `json:"fieldName"`
	Value          interface{}   `json:"value,omitempty"`
	FieldValue     interface{}   `json:"fieldValue,omitempty"`
	FieldType      string        `json:"fieldType,omitempty"`
	Label          string        `json:"label,omitempty"`
	Role           string        `json:"role,omitempty"`
	SafeToOverride *bool         `json:"safeToOverride,omitempty"`
	OptionsSource  string        `json:"optionsSource,omitempty"`
	Options        []interface{} `json:"options,omitempty"`
	Min            interface{}   `json:"min,omitempty"`
	Max            interface{}   `json:"max,omitempty"`
	Step           interface{}   `json:"step,omitempty"`
	RandomEnabled  bool          `json:"randomEnabled,omitempty"`
	BindPrompt     bool          `json:"bindPrompt,omitempty"`
	// 指针用于区分“未配置（默认启用）”和明确传入 false。
	Enabled            *bool  `json:"enabled,omitempty"`
	Source             string `json:"source,omitempty"`
	SourceIndex        int    `json:"sourceIndex,omitempty"`
	ImageOrder         int    `json:"imageOrder,omitempty"`
	SourceFromUpstream bool   `json:"sourceFromUpstream,omitempty"`
	Required           bool   `json:"required,omitempty"`
	// nil 兼容旧配置；true 表示来源由字段名推断，false 表示用户在映射面板明确选择。
	SourceAutomatic *bool `json:"sourceAutomatic,omitempty"`
	// 仅在本次反序列化期间保留，用于区分旧数据缺字段与用户明确选择“保留默认值”。
	sourceConfigured bool
}

// SourceConfigured 暴露反序列化期间的来源配置标记，供工作流逻辑使用。
func (f WorkflowField) SourceConfigured() bool { return f.sourceConfigured }

// SetSourceConfigured 在归一化路径写入来源配置标记。
func (f *WorkflowField) SetSourceConfigured(v bool) { f.sourceConfigured = v }

// UnmarshalJSON 兼容来源项目的字段配置格式，在入口统一归一化。
func (f *WorkflowField) UnmarshalJSON(data []byte) error {
	type plainWorkflowField WorkflowField
	var parsed plainWorkflowField
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*f = WorkflowField(parsed)
	f.applyAliasedStrings(raw)
	f.applyAliasedBounds(raw)
	f.applyAliasedSourceFlags(raw)
	if f.ID == "" && f.NodeID != "" && f.FieldName != "" {
		f.ID = f.NodeID + "::" + f.FieldName
	}
	return nil
}

func (f *WorkflowField) applyAliasedStrings(raw map[string]json.RawMessage) {
	fillIfEmpty(&f.NodeID, raw, "node", "node_id", "nodeID")
	fillIfEmpty(&f.ClassType, raw, "class_type", "typeName", "nodeType")
	fillIfEmpty(&f.FieldName, raw, "input", "inputName", "input_name", "name")
	fillIfEmpty(&f.ID, raw, "fieldId", "field_id", "key")
	fillIfEmpty(&f.FieldType, raw, "type")
	fillIfEmpty(&f.Label, raw, "title")
	if len(f.Options) == 0 {
		if options, ok := workflowFieldRawSlice(raw, "options", "values", "choices", "enum", "fieldOptions", "field_options"); ok {
			f.Options = options
		}
	}
}

func (f *WorkflowField) applyAliasedBounds(raw map[string]json.RawMessage) {
	if f.Min == nil {
		f.Min = workflowFieldBound(raw, "min", "minValue", "min_value")
	}
	if f.Max == nil {
		f.Max = workflowFieldBound(raw, "max", "maxValue", "max_value")
	}
	if f.Step == nil {
		f.Step = workflowFieldBound(raw, "step", "stepValue", "step_value")
	}
	if !workflowFieldRawHas(raw, "fieldValue") {
		if value, ok := workflowFieldRawAny(raw, "defaultValue", "default_value", "default"); ok {
			f.FieldValue = value
		}
	}
	if !workflowFieldRawHas(raw, "sourceIndex") {
		f.SourceIndex = workflowFieldRawInt(raw, f.SourceIndex, "source_index", "index")
	}
	if !workflowFieldRawHas(raw, "imageOrder") {
		f.ImageOrder = workflowFieldRawInt(raw, f.ImageOrder, "image_order")
	}
}

func (f *WorkflowField) applyAliasedSourceFlags(raw map[string]json.RawMessage) {
	if !workflowFieldRawHas(raw, "required") {
		f.Required = workflowFieldRawBool(raw, f.Required, "isRequired", "is_required")
	}
	if !workflowFieldRawHas(raw, "randomEnabled") {
		f.RandomEnabled = workflowFieldRawBool(raw, f.RandomEnabled, "random_enabled")
	}
	if !workflowFieldRawHas(raw, "bindPrompt") {
		f.BindPrompt = workflowFieldRawBool(raw, f.BindPrompt, "bind_prompt")
	}
	sourceConfigured := workflowFieldRawHas(raw, "source") || workflowFieldRawHas(raw, "bind") || workflowFieldRawHas(raw, "from")
	fillIfEmpty(&f.Source, raw, "bind", "from")
	if f.BindPrompt && strings.TrimSpace(f.Source) == "" && !sourceConfigured {
		f.Source = "prompt"
	}
	sourceFromUpstreamConfigured := workflowFieldRawHas(raw, "sourceFromUpstream") || workflowFieldRawHas(raw, "source_from_upstream")
	f.sourceConfigured = sourceConfigured || sourceFromUpstreamConfigured
	if !workflowFieldRawHas(raw, "sourceFromUpstream") && workflowFieldRawHas(raw, "source_from_upstream") {
		f.SourceFromUpstream = workflowFieldRawBool(raw, f.SourceFromUpstream, "source_from_upstream")
	}
	if !sourceConfigured && !sourceFromUpstreamConfigured && strings.TrimSpace(f.Source) == "" {
		f.Source = WorkflowDynamicSource(f.FieldName, f.FieldType)
	}
	if !sourceConfigured && !sourceFromUpstreamConfigured && !f.SourceFromUpstream {
		switch strings.ToLower(strings.TrimSpace(f.FieldType)) {
		case "image", "video", "audio":
			f.SourceFromUpstream = true
		}
	}
}

func fillIfEmpty(target *string, raw map[string]json.RawMessage, keys ...string) {
	if *target == "" {
		*target = workflowFieldRawString(raw, keys...)
	}
}

func workflowFieldBound(raw map[string]json.RawMessage, keys ...string) interface{} {
	if value, ok := workflowFieldRawAny(raw, keys...); ok {
		return value
	}
	value, _ := workflowFieldRawNestedAny(raw, keys...)
	return value
}

func workflowFieldRawHas(raw map[string]json.RawMessage, key string) bool {
	_, ok := raw[key]
	return ok
}

func workflowFieldRawString(raw map[string]json.RawMessage, keys ...string) string {
	for _, key := range keys {
		value, ok := raw[key]
		if !ok {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) == nil && strings.TrimSpace(text) != "" {
			return strings.TrimSpace(text)
		}
		var generic interface{}
		if json.Unmarshal(value, &generic) == nil && generic != nil {
			text = strings.TrimSpace(fmt.Sprint(generic))
			if text != "" && text != "<nil>" {
				return text
			}
		}
	}
	return ""
}

func workflowFieldRawAny(raw map[string]json.RawMessage, keys ...string) (interface{}, bool) {
	for _, key := range keys {
		value, ok := raw[key]
		if !ok || string(value) == "null" {
			continue
		}
		var decoded interface{}
		if json.Unmarshal(value, &decoded) == nil {
			return decoded, true
		}
	}
	return nil, false
}

func workflowFieldRawSlice(raw map[string]json.RawMessage, keys ...string) ([]interface{}, bool) {
	value, ok := workflowFieldRawAny(raw, keys...)
	if !ok {
		return nil, false
	}
	if items, ok := value.([]interface{}); ok {
		return items, true
	}
	if object, ok := value.(map[string]interface{}); ok {
		for _, key := range []string{"choices", "options", "values", "enum"} {
			if items, ok := object[key].([]interface{}); ok {
				return items, true
			}
		}
	}
	return nil, false
}

func workflowFieldRawNestedAny(raw map[string]json.RawMessage, keys ...string) (interface{}, bool) {
	for _, containerKey := range []string{"options", "values", "choices", "range", "fieldOptions", "field_options"} {
		value, ok := workflowFieldRawAny(raw, containerKey)
		if !ok {
			continue
		}
		if found, ok := workflowNestedFieldValue(value, keys...); ok {
			return found, true
		}
	}
	return nil, false
}

func workflowNestedFieldValue(value interface{}, keys ...string) (interface{}, bool) {
	if items, ok := value.([]interface{}); ok {
		for _, item := range items {
			if found, ok := workflowNestedFieldValue(item, keys...); ok {
				return found, true
			}
		}
		return nil, false
	}
	object, ok := value.(map[string]interface{})
	if !ok {
		return nil, false
	}
	for _, key := range keys {
		if found, exists := object[key]; exists && found != nil {
			return found, true
		}
	}
	if nested, exists := object["range"]; exists {
		return workflowNestedFieldValue(nested, keys...)
	}
	return nil, false
}

func workflowFieldRawInt(raw map[string]json.RawMessage, fallback int, keys ...string) int {
	value, ok := workflowFieldRawAny(raw, keys...)
	if !ok {
		return fallback
	}
	switch item := value.(type) {
	case float64:
		return int(item)
	case json.Number:
		if parsed, err := strconv.Atoi(string(item)); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(item)); err == nil {
			return parsed
		}
	}
	return fallback
}

func workflowFieldRawBool(raw map[string]json.RawMessage, fallback bool, keys ...string) bool {
	value, ok := workflowFieldRawAny(raw, keys...)
	if !ok {
		return fallback
	}
	switch item := value.(type) {
	case bool:
		return item
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(item)); err == nil {
			return parsed
		}
	}
	return fallback
}

// WorkflowDynamicSource 根据字段名和类型推断旧工作流的画布动态绑定来源。
func WorkflowDynamicSource(name string, fieldType string) string {
	return WorkflowDynamicSourceForMode(name, fieldType, "")
}

// WorkflowDynamicSourceForMode 根据字段名、类型和模式推断画布动态绑定来源。
func WorkflowDynamicSourceForMode(name string, fieldType string, mode string) string {
	if source := WorkflowNamedDynamicSource(name, mode); source != "" {
		return source
	}
	switch strings.ToUpper(strings.TrimSpace(fieldType)) {
	case "IMAGE":
		return "referenceImage"
	case "VIDEO":
		return "referenceVideo"
	case "AUDIO":
		return "referenceAudio"
	default:
		return ""
	}
}

var workflowDynamicSourceAliases = map[string]string{
	"ratio": "aspectRatio", "aspectratio": "aspectRatio", "imageaspectratio": "aspectRatio",
	"imageratio": "aspectRatio", "videoaspectratio": "aspectRatio", "videoratio": "aspectRatio",
	"videoresolution": "vquality", "videoquality": "vquality", "vquality": "vquality",
	"size": "size", "imagesize": "size", "imageresolution": "size",
	"batch": "count", "batchsize": "count", "count": "count", "numimages": "count",
	"numberofimages": "count", "imagecount": "count", "imagescount": "count",
	"quality": "quality", "duration": "videoSeconds", "seconds": "videoSeconds",
	"durationseconds": "videoSeconds", "videoseconds": "videoSeconds", "videoduration": "videoSeconds",
	"videodurationseconds": "videoSeconds", "videolength": "videoSeconds", "clipduration": "videoSeconds",
	"generateaudio": "videoGenerateAudio", "videogenerateaudio": "videoGenerateAudio",
	"watermark": "videoWatermark", "videowatermark": "videoWatermark",
	"audioformat": "audioFormat", "voice": "audioVoice", "audiovoice": "audioVoice",
	"audiospeed": "audioSpeed", "audioinstructions": "audioInstructions",
	"transparentbackground": "transparentBackground", "transparent": "transparentBackground",
}

// WorkflowNamedDynamicSource 根据归一化字段名映射画布参数来源。
func WorkflowNamedDynamicSource(name string, mode string) string {
	key := NormalizeFieldName(name)
	if strings.Contains(key, "mask") {
		return "mask"
	}
	if dimension := WorkflowDimensionNameSource(key); dimension != "" {
		return dimension
	}
	if key == "resolution" {
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "video":
			return "vquality"
		case "image":
			return "size"
		}
		return ""
	}
	return workflowDynamicSourceAliases[key]
}

// WorkflowDimensionNameSource 根据归一化字段名推断宽度或高度绑定。
func WorkflowDimensionNameSource(key string) string {
	prefixes := []string{"", "image", "video", "size", "output", "target", "latent", "frame", "canvas", "source", "resolution", "final"}
	for _, prefix := range prefixes {
		if key == prefix+"width" {
			return "width"
		}
		if key == prefix+"height" {
			return "height"
		}
	}
	if key == "pixelwidth" || key == "widthpixels" {
		return "width"
	}
	if key == "pixelheight" || key == "heightpixels" {
		return "height"
	}
	return ""
}

// NormalizeFieldName 去除下划线、横线、空格并转为小写。
func NormalizeFieldName(value string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(strings.TrimSpace(value)))
}
