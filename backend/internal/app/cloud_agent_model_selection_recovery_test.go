package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

// This fixture is extracted from the pre-selectionId-contract baseline, not a
// corrupted current directory. Resealing preserves its original tool identity.
func freezeLegacyModelSelectionTools(t *testing.T, state *cloudAgentRuntime) {
	t.Helper()
	raw, err := os.ReadFile("testdata/model-selection-v1-tools.json")
	if err != nil {
		t.Fatal(err)
	}
	var old struct {
		SourceCommit string           `json:"sourceCommit"`
		Tools        []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(raw, &old); err != nil {
		t.Fatal(err)
	}
	if old.SourceCommit != "fd5ed04cce20b5ff2ac9e6defb4a78832426739d" || len(old.Tools) != 2 {
		t.Fatal("wrong legacy contract fixture")
	}
	for _, schema := range old.Tools {
		name := schema["function"].(map[string]any)["name"].(string)
		for index, current := range state.Canonical.Tools {
			if current["function"].(map[string]any)["name"] == name {
				state.Canonical.Tools[index] = schema
			}
		}
		state.Capabilities.Tools[name] = 1
	}
	resealFrozenDirectoryHash(t, state)
}

func TestCloudAgentModelSelectionLegacyHistoryContinues(t *testing.T) {
	s, db, args := agentMediaFixture(t)
	request := agentTestRequest()
	root, err := s.CreateCloudAgentRun("user", request, "")
	if err != nil {
		t.Fatal(err)
	}
	completePiRunWithAssistantForTest(t, s, root.ID, "旧合同的可信历史")
	old, frozen := agentMediaBatchState(t, s, root.ID)
	freezeLegacyModelSelectionTools(t, &frozen)
	old = saveCloudAgentCompactionState(t, s, old, &frozen)
	before, err := s.repo.CloudAgent("user", old.ID)
	if err != nil {
		t.Fatal(err)
	}
	request.IdempotencyKey, request.Prompt, request.PermissionMode = "selection-contract-new-round", "继续生成镜头", "auto"
	child, err := s.CreateCloudAgentRun("user", request, root.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, state := agentMediaBatchState(t, s, child.ID)
	inherited := false
	for _, message := range state.Canonical.Messages {
		if message["role"] == "assistant" && strings.Contains(piAssistantText(message["content"]), "旧合同的可信历史") {
			inherited = true
		}
	}
	if !inherited || state.Capabilities.Tools["generate_media"] != 2 {
		t.Fatal("new round lost old history or retained the old executor")
	}
	legacy := agentMediaCall(args)
	parameters, ok := cloudAgentAdvertisedTool(&state, "generate_media")
	if !ok { // The complete frozen directory is authoritative before category disclosure.
		for _, schema := range state.Canonical.Tools {
			fn := schema["function"].(map[string]any)
			if fn["name"] == "generate_media" {
				parameters = fn["parameters"].(map[string]any)
			}
		}
	}
	if parameters == nil || validateCloudAgentToolArguments(parameters, legacy.Function.Arguments) == nil {
		t.Fatal("new round accepted legacy bare selection")
	}
	agentMediaReadRun(t, s, child.ID)
	_, state = agentSettleToolStep(t, s, db, child.ID, "history-models", "model_list", `{"mode":"video","durationSeconds":5,"size":"9:16","referenceNodeIds":["hero","cat"]}`)
	catalog := selectionQueryReceipt(t, &state, "history-models")
	wire, err := json.Marshal(catalog.Models[0].EffectiveSpecs)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(wire, &args); err != nil {
		t.Fatal(err)
	}
	args.SelectionID, args.ChannelID, args.ChannelModelKey = catalog.Models[0].SelectionID, "", ""
	call := agentMediaPublicCall(t, s, args)
	_, state = agentSettleBatch(t, s, db, child.ID, []cloudAgentCall{call})
	if state.MediaTaskID == "" {
		t.Fatalf("current contract could not submit: %+v", state.Events)
	}
	after, err := s.repo.CloudAgent("user", old.ID)
	if err != nil || after.StateJSON != before.StateJSON || after.Revision != before.Revision {
		t.Fatal("continuation rewrote frozen historical run")
	}
}

func TestCloudAgentModelSelectionLegacyFrozenExecution(t *testing.T) {
	for _, permission := range []string{"auto", "request_approval"} {
		t.Run(permission, func(t *testing.T) {
			s, db, args := agentMediaFixture(t)
			run, state := agentMediaRun(t, s, args, permission)
			if permission == "request_approval" {
				if err := s.executeCloudAgentToolCall(run, &state); err != nil {
					t.Fatal(err)
				}
				run, state = agentMediaBatchState(t, s, run.ID)
				requireCloudAgentPreparedRecord(t, &state, "video-cm")
			}
			freezeLegacyModelSelectionTools(t, &state)
			run = saveCloudAgentCompactionState(t, s, run, &state)
			frozen, err := json.Marshal(state.Canonical.Tools)
			if err != nil {
				t.Fatal(err)
			}
			beforeTasks, beforeOrders := selectionRecoveryMediaCounts(t, db)
			restarted := New(s.repo, s.dataDir)
			restarted.mediaBatchClosed = true
			if _, err := restarted.PiAgentSnapshot("user", run.ID, run.LeaseOwner); err == nil {
				t.Fatal("old selection executor version was resumed under a new tool contract")
			} else {
				requireDirectoryUnavailable(t, err)
			}
			terminal, after := agentMediaBatchState(t, restarted, run.ID)
			if terminal.Status != "failed" {
				t.Fatalf("old execution still active: %s", terminal.Status)
			}
			actual, err := json.Marshal(after.Canonical.Tools)
			if err != nil || string(actual) != string(frozen) {
				t.Fatal("old frozen directory was silently upgraded")
			}
			if tasks, orders := selectionRecoveryMediaCounts(t, db); tasks != beforeTasks || orders != beforeOrders {
				t.Fatal("old contract created media or orders")
			}
		})
	}
}

func selectionRecoveryMediaCounts(t *testing.T, db *gorm.DB) (int64, int64) {
	t.Helper()
	var tasks, orders int64
	media := db.Model(&model.Task{}).Select("id").Where("type IN ?", []string{"canvas_image", "canvas_video", "canvas_audio"})
	if err := media.Count(&tasks).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.BillingOrder{}).Where("task_id IN (?)", media).Count(&orders).Error; err != nil {
		t.Fatal(err)
	}
	return tasks, orders
}

func TestCloudAgentModelSelectionServiceRestart(t *testing.T) {
	for _, batch := range []bool{false} {
		for _, logical := range []bool{false, true} {
			for _, revoke := range []bool{false, true} {
				t.Run(fmt.Sprintf("batch=%t/logical=%t/revoke=%t", batch, logical, revoke), func(t *testing.T) {
					s, db, run, state := cloudAgentSelectionEditFixture(t, batch, logical)
					original := cloudAgentSelectionEditRoutes(t, &state, batch)
					approvedAmounts := []int64{}
					if batch {
						for _, item := range state.MediaBatch.Items {
							approvedAmounts = append(approvedAmounts, item.Amount)
						}
					} else {
						approvedAmounts = append(approvedAmounts, state.Approval.Prepared.Quote.AmountMicrocredits)
					}
					if revoke {
						for _, selected := range original {
							if err := db.Model(&model.ChannelModel{}).Where("id = ?", selected.ChannelModelID).Update("enabled", false).Error; err != nil {
								t.Fatal(err)
							}
						}
					}
					restarted := New(s.repo, s.dataDir)
					restarted.mediaBatchClosed = true
					run, state = agentMediaBatchState(t, restarted, run.ID)
					if !reflect.DeepEqual(original, cloudAgentSelectionEditRoutes(t, &state, batch)) {
						t.Fatal("restart lost approved identities")
					}
					before := cloudAgentRevocationCounts(t, db)
					if err := restarted.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
						t.Fatal(err)
					}
					run, state = agentMediaBatchState(t, restarted, run.ID)
					callID, taskID := state.Calls[state.CallIndex].ID, state.PiToolBatchTaskID
					if _, err := restarted.PiToolAdvance("user", run.ID, run.LeaseOwner, taskID, callID); err != nil {
						t.Fatal(err)
					}
					if batch {
						for range len(original) + 1 {
							if _, err := restarted.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
								t.Fatal(err)
							}
						}
					}
					_, state = agentMediaBatchState(t, restarted, run.ID)
					ids := []string{state.MediaTaskID}
					if batch {
						ids = nil
						for _, item := range state.MediaBatch.Items {
							if item.taskID() != "" {
								ids = append(ids, item.taskID())
							}
						}
					}
					if revoke {
						if (!batch && state.MediaTaskID != "") || (batch && len(ids) != 0) {
							t.Fatal("revoked selection submitted after restart")
						}
						if batch {
							for _, item := range state.MediaBatch.Items {
								if item.Status != cloudAgentMediaBatchItemFailed || item.Error == "" {
									t.Fatalf("revoked batch did not report rejection: %+v", item)
								}
							}
						} else if logical {
							requirePinnedRouteRecoveryRejection(t, &state, callID)
						} else {
							requireCloudAgentSelectionRejection(t, &state, callID)
						}
						if got := cloudAgentRevocationCounts(t, db); got != before {
							t.Fatalf("rejected restore had effects: %+v -> %+v", before, got)
						}
						return
					}
					if len(ids) != len(original) {
						t.Fatalf("wrong task count: %v", ids)
					}
					var total int64
					for i, id := range ids {
						if id == "" {
							t.Fatal("missing restored media task")
						}
						task, err := restarted.repo.TaskForUser("user", id)
						if err != nil {
							t.Fatal(err)
						}
						if logical && (task.ChannelModelID != original[i].ChannelModelID || task.LogicalModelID != original[i].LogicalModelID || task.RouteID != original[i].RouteID || task.LogicalModelRevisionID != original[i].LogicalModelRevisionID) {
							t.Fatal("restored task changed pinned route")
						}
						if !logical {
							record, err := restarted.repo.ChannelModel(original[i].ChannelModelID)
							if err != nil {
								t.Fatal(err)
							}
							var input struct {
								Config struct {
									ChannelID       string `json:"channelId"`
									ChannelModelKey string `json:"channelModelKey"`
								} `json:"config"`
							}
							if err := json.Unmarshal([]byte(task.InputJSON), &input); err != nil {
								t.Fatal(err)
							}
							if task.Model != record.ModelKey || task.LogicalModelID != "" || input.Config.ChannelID != record.ChannelID || input.Config.ChannelModelKey != record.ModelKey {
								t.Fatal("restored task changed channel record")
							}
						}
						orders, err := restarted.repo.BillingOrdersByTaskIDs("user", []string{id})
						if err != nil || len(orders) != 1 || orders[id].AmountMicrocredits != approvedAmounts[i] {
							t.Fatalf("missing order: %v", err)
						}
						var tier model.ChannelModelPriceTier
						if err := db.First(&tier, "id = ?", orders[id].PriceTierID).Error; err != nil || tier.ChannelModelID != original[i].ChannelModelID {
							t.Fatalf("restored task billed wrong record: %+v %v", tier, err)
						}
						total += orders[id].AmountMicrocredits
					}
					after := cloudAgentRevocationCounts(t, db)
					if after.tasks-before.tasks != int64(len(ids)) || after.orders-before.orders != int64(len(ids)) || after.reserved-before.reserved != total || before.available-after.available != total {
						t.Fatalf("restore reservation mismatch: %+v -> %+v total=%d", before, after, total)
					}
					if _, err := restarted.PiToolAdvance("user", run.ID, run.LeaseOwner, taskID, callID); err != nil {
						t.Fatal(err)
					}
					if batch {
						if _, err := restarted.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
							t.Fatal(err)
						}
					}
					if replay := cloudAgentRevocationCounts(t, db); replay != after {
						t.Fatalf("replay repeated submission: %+v -> %+v", after, replay)
					}
				})
			}
		}
	}
}

func requirePinnedRouteRecoveryRejection(t *testing.T, state *cloudAgentRuntime, callID string) {
	t.Helper()
	found := false
	for _, event := range state.Events {
		if event.Type == "tool_failed" && event.Payload["callId"] == callID {
			found = true
		}
	}
	for _, message := range state.Canonical.Messages {
		if message["role"] != "tool" || message["tool_call_id"] != callID {
			continue
		}
		var result map[string]any
		if err := json.Unmarshal([]byte(stringField(message, "content")), &result); err != nil {
			t.Fatal(err)
		}
		if !found || result["phase"] != "admission" || result["taskSubmitted"] != false || !strings.Contains(stringField(result, "error"), "已批准的模型供应线路已变化或暂不可用") {
			t.Fatalf("missing pinned-route rejection: %+v", result)
		}
		return
	}
	t.Fatal("missing canonical pinned-route rejection")
}
