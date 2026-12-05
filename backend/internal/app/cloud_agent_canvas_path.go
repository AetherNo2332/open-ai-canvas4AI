package app

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"yingce/backend/internal/canvas/capability"
)

type canvasCommandFS struct {
	canvasID string
	revision int64
	doc      map[string]any
	nodes    []canvasCommandNode
	byID     map[string]int
	byPath   map[string]int
	// projection 是字段级读集投影：nil 时字段索引 fail-open 到类型级声明全集，
	// 与读账本 ReadLedgerCapture 的 fail-closed 判据在调用侧合成。
	projection *canvasNodeFieldProjection
}

type canvasCommandNode struct {
	ID         string
	Node       map[string]any
	Type       string
	ScopeID    string
	LocalID    string
	Path       string
	Descriptor capability.Descriptor
	Known      bool
	Projection *canvasNodeFieldProjection
	models     *cloudAgentNodeModels
	readNode   map[string]any
}

func newCanvasCommandFS(canvasID string, doc map[string]any, revision int64, projections ...*canvasNodeFieldProjection) *canvasCommandFS {
	fs := &canvasCommandFS{canvasID: canvasID, revision: revision, doc: doc, byID: map[string]int{}, byPath: map[string]int{}}
	if len(projections) > 0 {
		fs.projection = projections[0]
	}
	for _, node := range creationMaps(doc["nodes"]) {
		id := strings.TrimSpace(stringValue(node["id"]))
		if id == "" {
			continue
		}
		entry := canvasCommandNode{ID: id, Node: node, Type: strings.TrimSpace(stringValue(node["type"])), Projection: fs.projection}
		entry.ScopeID = strings.TrimSpace(stringValue(node["scopeId"]))
		descriptor, known := cloudAgentNodeCapabilityForNode(node)
		if known {
			entry.Descriptor = descriptor
			entry.Type = descriptor.Type
			entry.Known = true
			if descriptor.VisualOnly {
				continue
			}
		}
		if entry.ScopeID != "" && strings.HasPrefix(id, entry.ScopeID+"__") {
			entry.LocalID = strings.TrimPrefix(id, entry.ScopeID+"__")
			entry.Path = "./" + entry.ScopeID + "/" + entry.LocalID + "/"
		} else {
			entry.Path = "./" + id + "/"
		}
		key := canvasCommandPathKey(entry.Path)
		if _, duplicate := fs.byPath[key]; duplicate {
			continue
		}
		fs.byPath[key] = len(fs.nodes)
		fs.byID[id] = len(fs.nodes)
		fs.nodes = append(fs.nodes, entry)
	}
	return fs
}

func canvasCommandPathKey(path string) string {
	path = strings.TrimSpace(path)
	path = strings.ReplaceAll(path, "\\", "/")
	for _, prefix := range []string{"./", "/"} {
		for strings.HasPrefix(path, prefix) {
			path = strings.TrimPrefix(path, prefix)
		}
	}
	for strings.Contains(path, "//") {
		path = strings.Replace(path, "//", "/", -1)
	}
	return strings.TrimSuffix(path, "/")
}

func (fs *canvasCommandFS) lookupNode(path string) (canvasCommandNode, bool) {
	key := canvasCommandPathKey(path)
	if index, ok := fs.byPath[key]; ok {
		return fs.nodes[index], true
	}
	// 裸 nodeID 也是合法目标：`new --run` 展开后的 `run <nodeID>` 由门面在
	// 执行期把 @new 替换成真实 ID，不能再要求模型先猜路径。
	if index, ok := fs.byID[strings.TrimSpace(path)]; ok {
		return fs.nodes[index], true
	}
	for _, entry := range fs.nodes {
		title := strings.TrimSpace(stringValue(entry.Node["title"]))
		if title != "" && strings.EqualFold(title, strings.TrimSpace(path)) {
			return entry, true
		}
	}
	return canvasCommandNode{}, false
}

func (fs *canvasCommandFS) lookupNodeID(id string) (canvasCommandNode, bool) {
	index, ok := fs.byID[id]
	if !ok {
		return canvasCommandNode{}, false
	}
	return fs.nodes[index], true
}

func (fs *canvasCommandFS) children(submapID string) []canvasCommandNode {
	children := make([]canvasCommandNode, 0, 4)
	for _, entry := range fs.nodes {
		if entry.ScopeID == submapID {
			children = append(children, entry)
		}
	}
	return children
}

func (fs *canvasCommandFS) topLevel() []canvasCommandNode {
	nodes := make([]canvasCommandNode, 0, len(fs.nodes))
	for _, entry := range fs.nodes {
		if entry.ScopeID == "" {
			nodes = append(nodes, entry)
		}
	}
	return nodes
}

// resolveFieldPath 解析字段文件。返回节点、字段名与是否命中。
func (fs *canvasCommandFS) resolveFieldPath(path string) (canvasCommandNode, string, error) {
	key := canvasCommandPathKey(path)
	segments := strings.Split(key, "/")
	if len(segments) == 2 {
		if entry, ok := fs.lookupNode(segments[0]); ok {
			if field, ok := canvasCommandFieldByName(entry, segments[1]); ok {
				return entry, field, nil
			}
			if canvasCommandLooksLikeFieldFile(segments[1]) {
				return entry, "", canvasCommandFieldNotFound(entry, segments[1])
			}
		}
		if entry, ok := fs.lookupNode(key); ok {
			return entry, "", canvasCommandDirectoryError(entry)
		}
	}
	if len(segments) == 3 {
		if parent, ok := fs.lookupNodeID(segments[0]); ok && parent.Type == "submap" {
			for _, child := range fs.children(parent.ID) {
				if child.LocalID == segments[1] {
					if field, ok := canvasCommandFieldByName(child, segments[2]); ok {
						return child, field, nil
					}
					return child, "", canvasCommandFieldNotFound(child, segments[2])
				}
			}
		}
	}
	if len(segments) == 1 {
		if entry, ok := fs.lookupNode(key); ok {
			return entry, "", canvasCommandDirectoryError(entry)
		}
	}
	return canvasCommandNode{}, "", canvasCommandError("command", "not_found", canvasCommandPathMissing(fs, path))
}

func canvasCommandLooksLikeFieldFile(name string) bool {
	for _, ext := range []string{".txt", ".md", ".json", ".list", ".num", ".bool"} {
		if strings.HasSuffix(strings.ToLower(name), ext) {
			return true
		}
	}
	return false
}

func canvasCommandDirectoryError(entry canvasCommandNode) error {
	names := canvasCommandFieldFileNames(entry)
	listing := "（没有字段文件）"
	if len(names) > 0 {
		listing = strings.Join(names, "、")
	}
	return canvasCommandError("command", "invalid_value", fmt.Sprintf("%s 是节点目录，不是文件。可用字段文件：%s。例如：cat %s%s", entry.Path, listing, entry.Path, firstOr(names, "title.txt")))
}

func canvasCommandFieldNotFound(entry canvasCommandNode, name string) error {
	names := canvasCommandFieldFileNames(entry)
	return canvasCommandError("command", "not_found", fmt.Sprintf("%s 下没有字段文件 %s；可用：%s", entry.Path, name, strings.Join(names, "、")))
}

func canvasCommandPathMissing(fs *canvasCommandFS, path string) string {
	entries := make([]string, 0, len(fs.nodes))
	for _, entry := range fs.nodes {
		if entry.ScopeID == "" {
			entries = append(entries, entry.Path)
		}
	}
	listing := "（画布上没有节点）"
	if len(entries) > 0 {
		listing = strings.Join(entries, "、")
	}
	return fmt.Sprintf("路径 %s 不在当前画布；可用节点目录：%s。节点是目录（./<节点ID>/），字段是目录里的文件（./<节点ID>/<字段>.<ext>）；submap 子节点写作 ./<submapID>/<localId>/<字段>.<ext>。先运行 canvas ls 或 canvas find <pattern> 取真实路径", path, listing)
}

func firstOr(values []string, fallback string) string {
	if len(values) > 0 {
		return values[0]
	}
	return fallback
}

// canvasCommandField 是字段文件声明，兼容新 Fields 与旧 PatchFields。
type canvasCommandField struct {
	Key       string
	Kind      string
	Extension string
	Label     string
	Writable  bool
	Reference bool
	Field     *capability.Field
	Patch     *capability.PatchField
}

func canvasCommandFields(entry canvasCommandNode) []canvasCommandField {
	if !entry.Known {
		return nil
	}
	// 字段声明以 capability 为真源，节点级可见性由注入的投影决定；
	// 读路径与写路径共用这一个索引，不另建字段表。
	active := canvasShellActiveFields(entry, entry.Projection)
	fields := make([]canvasCommandField, 0, len(entry.Descriptor.Fields)+len(entry.Descriptor.PatchFields))
	seen := map[string]bool{}
	for _, key := range entry.Descriptor.Fields.Ordered() {
		if _, ok := active[key]; !ok {
			continue
		}
		field := entry.Descriptor.Fields[key]
		copied := field
		fields = append(fields, canvasCommandField{
			Key: key, Kind: canvasCommandFieldKind(field.Kind), Extension: canvasCommandFieldKindExtension(field.Kind), Label: field.Label,
			Writable: field.Writable || field.Editable, Reference: field.Reference, Field: &copied,
		})
		if key == "model" || key == "generationSpec" {
			if patch, ok := entry.Descriptor.PatchFields[key]; ok {
				fields[len(fields)-1].Field = nil
				fields[len(fields)-1].Patch = &patch
			}
		}
		seen[key] = true
	}
	keys := make([]string, 0, len(entry.Descriptor.PatchFields))
	for key := range entry.Descriptor.PatchFields {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := entry.Descriptor.PatchFields[keys[i]], entry.Descriptor.PatchFields[keys[j]]
		if left.Order != right.Order {
			return left.Order < right.Order
		}
		return keys[i] < keys[j]
	})
	for _, key := range keys {
		if seen[key] {
			continue
		}
		patch := entry.Descriptor.PatchFields[key]
		copied := patch
		fields = append(fields, canvasCommandField{
			Key: key, Kind: canvasCommandPatchKind(patch.Kind), Extension: canvasCommandPatchExtension(patch), Label: patch.Label,
			Writable: entry.Descriptor.CanUpdate, Patch: &copied,
		})
	}
	if entry.readNode != nil && cloudAgentNodeModelMode(entry.Node, entry.Descriptor, nil) != "" {
		info := capability.PatchField{Kind: "object", Path: "metadata.modelInfo"}
		fields = append(fields, canvasCommandField{Key: "modelInfo", Kind: "object", Extension: ".json", Label: "当前模型选择状态", Patch: &info})
	}
	for _, file := range canvasShellSyntheticFieldFiles(entry.Descriptor) {
		fields = append(fields, canvasCommandField{Key: strings.TrimSuffix(file.Name, ".json"), Kind: "object", Extension: ".json", Label: file.Label})
	}
	for _, product := range canvasShellProductFiles(entry) {
		fields = append(fields, canvasCommandField{Key: "result", Kind: "object", Extension: product.Ext, Label: "当前媒体产物"})
	}
	return fields
}

func canvasCommandFieldKindExtension(kind string) string {
	switch kind {
	case capability.KindStrings:
		return ".list"
	case capability.KindMap, capability.KindCollection:
		return ".json"
	case capability.KindNumber:
		return ".num"
	case capability.KindBoolean:
		return ".bool"
	default:
		return ".txt"
	}
}

func canvasCommandPatchExtension(field capability.PatchField) string {
	switch field.Kind {
	case "array":
		if field.Items != nil && field.Items.Kind == "string" {
			return ".list"
		}
		return ".json"
	case "number":
		return ".num"
	case "boolean":
		return ".bool"
	default:
		return ".txt"
	}
}

func canvasCommandFieldKind(kind string) string {
	switch kind {
	case capability.KindString:
		return "string"
	case capability.KindNumber:
		return "number"
	case capability.KindBoolean:
		return "boolean"
	case capability.KindStrings, capability.KindCollection:
		return "array"
	case capability.KindMap:
		return "object"
	default:
		return "string"
	}
}

func canvasCommandPatchKind(kind string) string {
	switch kind {
	case "string":
		return "string"
	case "number":
		return "number"
	case "boolean":
		return "boolean"
	case "array":
		return "array"
	case "object":
		return "object"
	default:
		return "string"
	}
}

func canvasCommandFieldByName(entry canvasCommandNode, name string) (string, bool) {
	key := strings.TrimSpace(name)
	for _, field := range canvasCommandFields(entry) {
		if key == field.Key+canvasCommandFieldExtension(field) {
			return field.Key, true
		}
	}
	for _, ext := range []string{".txt", ".md", ".json", ".list", ".num", ".bool"} {
		if strings.HasSuffix(strings.ToLower(key), ext) {
			key = key[:len(key)-len(ext)]
			break
		}
	}
	// 供体把媒体提示词文件命名为 prompt.txt；4AI 的媒体提示词草稿落在
	// metadata.composerContent。媒体节点还有一个只读的已提交 prompt 字段，
	// 所以别名必须先于同名旧字段匹配，读写都落到草稿字段。
	if key == "prompt" && canvasCommandIsMediaNode(entry) {
		for _, field := range canvasCommandFields(entry) {
			if field.Key == "content" {
				return "content", true
			}
		}
	}
	for _, field := range canvasCommandFields(entry) {
		if field.Key == key || strings.EqualFold(field.Label, key) {
			return field.Key, true
		}
	}
	return "", false
}

func canvasCommandFieldExtension(field canvasCommandField) string {
	if field.Extension != "" {
		return field.Extension
	}
	return ".txt"
}

func canvasCommandIsMediaNode(entry canvasCommandNode) bool {
	switch entry.Type {
	case "image", "video", "audio":
		return true
	default:
		return false
	}
}

func canvasCommandFieldFileNames(entry canvasCommandNode) []string {
	fields := canvasCommandFields(entry)
	names := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, field := range fields {
		name := field.Key + canvasCommandFieldExtension(field)
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	if canvasCommandIsMediaNode(entry) && seen["content.txt"] && !seen["prompt.txt"] {
		names = append(names, "prompt.txt")
	}
	return names
}

func canvasCommandFieldValue(entry canvasCommandNode, key string) (any, bool) {
	if entry.Projection != nil {
		switch key {
		case "size":
			value, _ := entry.Projection.aspectRatioRead(entry.Node)
			return value, true
		case "params":
			value, err := entry.Projection.paramRead(entry.Node)
			return value, err == nil
		case "params.schema":
			text, err := entry.Projection.paramSchemaJSON(entry.Node)
			if err != nil {
				return map[string]any{"parameters": []any{}}, true
			}
			var value any
			if json.Unmarshal([]byte(text), &value) == nil {
				return value, true
			}
			return nil, false
		}
	}
	if key == "result" {
		for _, product := range canvasShellProductFiles(entry) {
			return map[string]any{"kind": product.Kind, "status": product.Status, "width": product.Width, "height": product.Height, "durationMs": product.DurationMs}, true
		}
	}
	if entry.readNode != nil {
		entry.Node = entry.readNode
		if field, _ := canvasCommandFieldByName(entry, key); field == "model" {
			meta, _ := entry.Node["metadata"].(map[string]any)
			if info, ok := meta["modelInfo"].(map[string]any); ok && info["status"] != "available" && info["status"] != "unset" {
				return info["message"], true
			}
		}
	}
	field, ok := canvasCommandFieldByName(entry, key)
	if !ok {
		return nil, false
	}
	for _, declaration := range canvasCommandFields(entry) {
		if declaration.Key != field {
			continue
		}
		if declaration.Field != nil {
			return declaration.Field.Value(entry.Node)
		}
		if declaration.Patch != nil {
			return canvasCommandPatchRead(entry, field, declaration.Patch.Path)
		}
	}
	return nil, false
}

func canvasCommandReadDotted(node map[string]any, path string) (any, bool) {
	var current any = node
	for _, part := range strings.Split(path, ".") {
		object, ok := current.(map[string]any)
		if !ok {
			return nil, false
		}
		current, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return current, true
}
