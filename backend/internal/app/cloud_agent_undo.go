package app

import (
	"encoding/json"
	"errors"
	"reflect"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"
	"yingce/backend/internal/canvas/commands"
	"yingce/backend/internal/kernel"
	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// CloudAgentUndoResult is the user-facing result of undoing one Agent run.
type CloudAgentUndoResult struct {
	Revision        int64    `json:"revision"`
	RestoredNodeIDs []string `json:"restoredNodeIds"`
}

type cloudAgentUndoValue struct {
	raw     any
	present bool
}

type cloudAgentUndoEntry struct {
	base, final cloudAgentUndoValue
	// interleaved: between two of the run's mutations the entity changed outside
	// the run, so restoring base would also erase that outside edit.
	interleaved bool
}

// UndoCloudAgentRun reverts every canvas change one finished Agent run made,
// as a three-way merge: only entities the run changed are restored, so later
// user edits on other nodes survive. When an entity the run changed no longer
// holds the run's final value, someone edited it afterwards; the whole undo is
// refused with agent_undo_conflict and the canvas is not written. Submitted
// generation tasks are never undone, cancelled or refunded here.
func (s *Service) UndoCloudAgentRun(userID, runID, reason string) (*CloudAgentUndoResult, error) {
	if strings.TrimSpace(userID) == "" {
		return nil, Unauthorized("请先登录")
	}
	if strings.TrimSpace(runID) == "" {
		return nil, BadAuthRequest("缺少 Agent 运行 ID")
	}
	if len([]rune(reason)) > 2000 {
		return nil, BadAuthRequest("撤销理由过长")
	}

	s.storageMu.Lock()
	defer s.storageMu.Unlock()

	run, err := s.repo.CloudAgent(userID, runID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Agent 运行不存在")
		}
		return nil, err
	}
	if !cloudAgentRunFinished(run.Status) {
		return nil, creationConflict("Agent 仍在运行，结束后才能撤销本次修改")
	}
	var result *CloudAgentUndoResult
	err = s.repo.MutateCloudAgent(userID, runID, run.Revision, func(current *model.CloudAgentExecution, repo *repository.Repository) error {
		chain, err := cloudAgentUndoMutationChain(repo, userID, runID, current.CanvasID)
		if err != nil {
			return err
		}
		canvas, live, err := cloudAgentUndoLiveCanvas(repo, userID, current.CanvasID)
		if err != nil {
			return err
		}
		// 撤销锚点是画布版本号而不是内容哈希：这一版文档必须确实就是本轮最后一条
		// mutation 写入的那一版。版本号对不上说明画布之后又被改过，整笔撤销拒绝。
		if last := chain[len(chain)-1]; canvas.Revision != last.AfterRevision {
			return kernel.AgentUndoConflict("画布在这条 Agent 变更之后又被修改过，未执行撤销", nil)
		}
		next, restored, err := cloudAgentUndoDocument(chain, live)
		if err != nil {
			return err
		}
		previous := canvas.PayloadJSON
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		canvas.PayloadJSON = string(raw)
		if err := cloudAgentUndoSaveCanvas(repo, canvas, previous); err != nil {
			return err
		}
		if err := cloudAgentUndoMarkMutations(repo, userID, runID, chain); err != nil {
			return err
		}
		state, err := cloudAgentDecode(current)
		if err != nil {
			return err
		}
		state.event(runID, "canvas_undone", map[string]any{
			"canvasId":        current.CanvasID,
			"scope":           "run",
			"revision":        canvas.Revision,
			"restoredNodeIds": restored,
			"reason":          strings.TrimSpace(reason),
		})
		if err := cloudAgentSave(current, &state); err != nil {
			return err
		}
		result = &CloudAgentUndoResult{Revision: canvas.Revision, RestoredNodeIDs: restored}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// cloudAgentUndoMutationChain 读取本次运行的画布修改链，并拒绝提交过生成任务或
// 撤销锚点（before/after revision + before 原文）不完整的链。
func cloudAgentUndoMutationChain(repo *repository.Repository, userID, runID, canvasID string) ([]model.CloudAgentCanvasMutation, error) {
	chain, err := repo.CloudAgentCanvasMutationChain(userID, runID, canvasID)
	if err != nil {
		return nil, err
	}
	if len(chain) == 0 {
		return nil, NotFound("本次运行没有可撤销的画布修改")
	}
	for _, mutation := range chain {
		if mutation.HasSubmittedTask {
			return nil, BadAuthRequest("本次运行已提交生成任务，不能撤销；任务不会取消或退款")
		}
		if mutation.Status != "applied" || mutation.BeforeJSON == "" || mutation.BeforeRevision <= 0 || mutation.AfterRevision <= mutation.BeforeRevision {
			return nil, BadAuthRequest("本次运行有画布修改未保留完整撤销锚点，无法撤销")
		}
	}
	return chain, nil
}

// cloudAgentUndoLiveCanvas 读取当前画布与可撤销文档。
func cloudAgentUndoLiveCanvas(repo *repository.Repository, userID, canvasID string) (*model.CanvasProject, map[string]any, error) {
	canvas, err := repo.CanvasProjectForUser(userID, canvasID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, NotFound("画布不存在或无权访问")
		}
		return nil, nil, err
	}
	live, err := creationDocument(canvas.PayloadJSON)
	if err != nil {
		return nil, nil, err
	}
	return canvas, live, nil
}

// cloudAgentUndoSaveCanvas 保存撤销后的画布；并发冲突与编辑租约都归一为
// agent_undo_conflict。
func cloudAgentUndoSaveCanvas(repo *repository.Repository, canvas *model.CanvasProject, previous string) error {
	if err := saveCreationCanvasWithHistory(repo, canvas, previous); err != nil {
		if errors.Is(err, repository.ErrCreationConflict) {
			return kernel.AgentUndoConflict("画布刚刚发生了新的修改，请稍后重试撤销", nil)
		}
		var lease *repository.CanvasEditLeaseError
		if errors.As(err, &lease) {
			return kernel.AgentUndoConflict("有人正在编辑 Agent 修改过的节点，结束编辑后再撤销", map[string]any{"ids": []string{lease.NodeID}})
		}
		return err
	}
	return nil
}

// cloudAgentUndoMarkMutations 按倒序把本次运行的修改标记为已撤销。
func cloudAgentUndoMarkMutations(repo *repository.Repository, userID, runID string, chain []model.CloudAgentCanvasMutation) error {
	now := time.Now().UTC()
	for index := len(chain) - 1; index >= 0; index-- {
		if err := repo.MarkCloudAgentCanvasMutationUndone(userID, runID, chain[index].ID, now); err != nil {
			if errors.Is(err, repository.ErrCreationConflict) {
				return kernel.AgentUndoConflict("本次修改已被处理，请重新读取画布", nil)
			}
			return err
		}
	}
	return nil
}

func cloudAgentRunFinished(status string) bool {
	switch status {
	case "completed", "failed", "cancelled", "rejected":
		return true
	}
	return false
}

// cloudAgentUndoDocument folds the run's mutations into, per entity, the value
// before the run first touched it and the value it last left behind, then
// restores the former wherever the live canvas still holds the latter.
// The "after" side is the live document itself: the caller has already asserted
// canvas.Revision == the last mutation's AfterRevision, so the live document is
// exactly what this run wrote. Content comparison below is only entity-level
// diffing (ignoring browser bookkeeping), not a version-token check.
func cloudAgentUndoDocument(chain []model.CloudAgentCanvasMutation, live map[string]any) (map[string]any, []string, error) {
	entries, order, baseOrder, finalOrder, err := cloudAgentUndoEntriesFromChain(chain, live)
	if err != nil {
		return nil, nil, err
	}
	changes, restored, conflicts := cloudAgentUndoChanges(entries, order, cloudAgentUndoEntities(live))
	if len(conflicts) > 0 {
		ids := []string{}
		for _, key := range conflicts {
			_, id, _ := strings.Cut(key, ":")
			ids = append(ids, id)
		}
		return nil, nil, kernel.AgentUndoConflict("Agent 修改过的内容之后又被编辑过，未执行撤销", map[string]any{"entityKeys": conflicts, "ids": ids})
	}
	if len(changes.Entities) == 0 && len(changes.Fields) == 0 {
		return nil, nil, NotFound("本次运行的画布修改已经不存在，无需撤销")
	}
	next, err := commands.ApplyChanges(live, changes)
	if err != nil {
		return nil, nil, err
	}
	// Restore a reorder the run made only while the live canvas still shows it.
	liveOrder := cloudAgentUndoOrders(live)
	for _, field := range []string{"nodes", "connections"} {
		if ordered, ok := cloudAgentUndoRestoreOrder(next[field], baseOrder[field], finalOrder[field], liveOrder[field]); ok {
			next[field] = ordered
		}
	}
	return next, restored, nil
}

// cloudAgentUndoEntriesFromChain folds the run's mutations into one entry per
// entity: the value before the run first touched it (first mutation's
// BeforeJSON) and the value it last left behind (the live document, already
// revision-asserted by the caller). Mutation rows no longer carry an after
// snapshot field, and the revision anchor makes interleaving detection unnecessary.
func cloudAgentUndoEntriesFromChain(chain []model.CloudAgentCanvasMutation, live map[string]any) (map[string]*cloudAgentUndoEntry, []string, map[string][]string, map[string][]string, error) {
	if len(chain) == 0 {
		return nil, nil, nil, nil, NotFound("本次运行没有可撤销的画布修改")
	}
	before, err := creationDocument(chain[0].BeforeJSON)
	if err != nil {
		return nil, nil, nil, nil, BadAuthRequest("本次运行的撤销快照无效")
	}
	entries := map[string]*cloudAgentUndoEntry{}
	order := cloudAgentUndoFoldMutation(entries, []string{}, cloudAgentUndoEntities(before), cloudAgentUndoEntities(live))
	return entries, order, cloudAgentUndoOrders(before), cloudAgentUndoOrders(live), nil
}

func cloudAgentUndoFoldMutation(entries map[string]*cloudAgentUndoEntry, order []string, beforeEntities, afterEntities map[string]cloudAgentUndoValue) []string {
	keys := map[string]bool{}
	for key := range beforeEntities {
		keys[key] = true
	}
	for key := range afterEntities {
		keys[key] = true
	}
	for key := range keys {
		b, a := beforeEntities[key], afterEntities[key]
		if cloudAgentUndoSame(key, b, a) {
			continue
		}
		entry := entries[key]
		if entry == nil {
			entry = &cloudAgentUndoEntry{base: b}
			entries[key] = entry
			order = append(order, key)
		} else if !cloudAgentUndoSame(key, b, entry.final) {
			entry.interleaved = true
		}
		entry.final = a
	}
	return order
}

// cloudAgentUndoChanges builds the change set that restores each entity the run
// changed, provided the live canvas still shows the run's final state; any
// other entity is reported as a conflict.
func cloudAgentUndoChanges(entries map[string]*cloudAgentUndoEntry, order []string, liveEntities map[string]cloudAgentUndoValue) (commands.ChangeSet, []string, []string) {
	changes := commands.ChangeSet{Entities: []commands.EntityChange{}, Fields: map[string]commands.FieldChange{}}
	conflicts, restored := []string{}, []string{}
	sort.Strings(order)
	for _, key := range order {
		entry := entries[key]
		if cloudAgentUndoSame(key, entry.base, entry.final) {
			continue
		}
		if entry.interleaved || !cloudAgentUndoSame(key, liveEntities[key], entry.final) {
			conflicts = append(conflicts, key)
			continue
		}
		group, id, _ := strings.Cut(key, ":")
		if group == "node" {
			restored = append(restored, id)
		}
		if group == "project" {
			if entry.base.present {
				changes.Fields[id] = commands.FieldChange{Value: entry.base.raw}
			} else {
				changes.Fields[id] = commands.FieldChange{Delete: true}
			}
			continue
		}
		if entry.base.present {
			value, _ := entry.base.raw.(map[string]any)
			changes.Entities = append(changes.Entities, commands.EntityChange{Key: key, Value: value})
		} else {
			changes.Entities = append(changes.Entities, commands.EntityChange{Key: key, Delete: true})
		}
	}
	return changes, restored, conflicts
}

func cloudAgentUndoEntities(doc map[string]any) map[string]cloudAgentUndoValue {
	out := map[string]cloudAgentUndoValue{}
	for _, group := range []struct{ field, prefix string }{{"nodes", "node:"}, {"connections", "connection:"}} {
		for _, item := range creationMaps(doc[group.field]) {
			if id := stringValue(item["id"]); id != "" {
				out[group.prefix+id] = cloudAgentUndoValue{raw: item, present: true}
			}
		}
	}
	for key, value := range doc {
		if key == "nodes" || key == "connections" || cloudAgentCanvasUIKeys[key] {
			continue
		}
		out["project:"+key] = cloudAgentUndoValue{raw: value, present: true}
	}
	return out
}

func cloudAgentUndoSame(key string, left, right cloudAgentUndoValue) bool {
	if left.present != right.present {
		return false
	}
	if !left.present {
		return true
	}
	if strings.HasPrefix(key, "node:") {
		return creationHash(cloudAgentUndoNodeContent(left.raw)) == creationHash(cloudAgentUndoNodeContent(right.raw))
	}
	return creationHash(left.raw) == creationHash(right.raw)
}

func cloudAgentUndoNodeContent(node any) any {
	projected := creationMaps(cloudAgentCanvasContent(map[string]any{"nodes": []any{node}})["nodes"])
	if len(projected) != 1 {
		return node
	}
	return projected[0]
}

func cloudAgentUndoOrders(doc map[string]any) map[string][]string {
	out := map[string][]string{}
	for _, field := range []string{"nodes", "connections"} {
		ids := []string{}
		for _, item := range creationMaps(doc[field]) {
			ids = append(ids, stringValue(item["id"]))
		}
		out[field] = ids
	}
	return out
}

// relativeOrder keeps the ids present in both lists, in the order of from.
func cloudAgentUndoRelativeOrder(from, other []string) []string {
	keep := map[string]bool{}
	for _, id := range other {
		keep[id] = true
	}
	out := []string{}
	for _, id := range from {
		if keep[id] {
			out = append(out, id)
		}
	}
	return out
}

func cloudAgentUndoRestoreOrder(items any, base, final, live []string) ([]any, bool) {
	if reflect.DeepEqual(cloudAgentUndoRelativeOrder(base, final), cloudAgentUndoRelativeOrder(final, base)) {
		return nil, false
	}
	if !reflect.DeepEqual(cloudAgentUndoRelativeOrder(live, final), cloudAgentUndoRelativeOrder(final, live)) {
		return nil, false
	}
	rank := map[string]int{}
	for index, id := range base {
		rank[id] = index
	}
	list := creationMaps(items)
	// Base items move back into base order; items absent from base keep their slot.
	positions, ranked := []int{}, []map[string]any{}
	for index, item := range list {
		if _, ok := rank[stringValue(item["id"])]; ok {
			positions = append(positions, index)
			ranked = append(ranked, item)
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool { return rank[stringValue(ranked[i]["id"])] < rank[stringValue(ranked[j]["id"])] })
	out := make([]any, len(list))
	for index, item := range list {
		out[index] = item
	}
	for index, position := range positions {
		out[position] = ranked[index]
	}
	return out, true
}
