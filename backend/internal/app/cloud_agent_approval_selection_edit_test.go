package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

// Editing specs must not reinterpret the original selection using the project's
// current default, or re-sample a logical route chosen before approval.
func TestCloudAgentApprovalSpecEditPreservesSelection(t *testing.T) {
	for _, batch := range []bool{false} {
		for _, logical := range []bool{false, true} {
			t.Run(fmt.Sprintf("batch=%t/logical=%t", batch, logical), func(t *testing.T) {
				s, db, run, state := cloudAgentSelectionEditFixture(t, batch, logical)
				original := cloudAgentSelectionEditRoutes(t, &state, batch)
				if err := db.Model(&model.Project{}).Where("id = ?", "agent-default-project").
					Update("default_image_model", "channel-b::gpt-image-b").Error; err != nil {
					t.Fatal(err)
				}
				before := cloudAgentRevocationCounts(t, db)
				settings := CloudAgentMediaSettings{Size: "1024x1024"}
				if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", "", &settings); err != nil {
					t.Fatalf("spec-only edit lost approved selection: %v", err)
				}
				run, state = agentMediaBatchState(t, s, run.ID)
				edited := cloudAgentSelectionEditRoutes(t, &state, batch)
				if fmt.Sprint(original) != fmt.Sprint(edited) {
					t.Fatalf("edit changed approved identities: before=%v after=%v", original, edited)
				}
				if after := cloudAgentRevocationCounts(t, db); after != before {
					t.Fatalf("edit reserved or created tasks: before=%+v after=%+v", before, after)
				}
				for _, key := range []string{`"channelId"`, `"channelModelKey"`, `"logicalModelId"`, `"channelModelId"`} {
					if strings.Contains(state.Approval.Call.Function.Arguments, key) {
						t.Fatalf("edited public call leaked %s", key)
					}
				}
				if err := s.executeCloudAgentToolCall(run, &state); err != nil {
					t.Fatal(err)
				}
				if batch {
					for range len(original) {
						if _, err := s.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
							t.Fatal(err)
						}
					}
				}
				_, state = agentMediaBatchState(t, s, run.ID)
				ids := []string{state.MediaTaskID}
				if batch {
					ids = nil
					for _, item := range state.MediaBatch.Items {
						ids = append(ids, item.taskID())
					}
				}
				for i, id := range ids {
					if id == "" {
						t.Fatalf("edited approval failed to submit item %d", i)
					}
					task, err := s.repo.TaskForUser("user", id)
					if err != nil {
						t.Fatal(err)
					}
					want := original[i]
					if logical {
						if task.ChannelModelID != want.ChannelModelID || task.LogicalModelID != want.LogicalModelID || task.RouteID != want.RouteID || task.LogicalModelRevisionID != want.LogicalModelRevisionID {
							t.Fatalf("submission changed logical route: model=%s route=%s revision=%s want=%+v", task.ChannelModelID, task.RouteID, task.LogicalModelRevisionID, want)
						}
					} else {
						var input struct {
							Config struct {
								ChannelID       string `json:"channelId"`
								ChannelModelKey string `json:"channelModelKey"`
								PriceTierID     string `json:"priceTierId"`
							} `json:"config"`
						}
						if err := json.Unmarshal([]byte(task.InputJSON), &input); err != nil {
							t.Fatal(err)
						}
						if task.Model != "gpt-image-a" || task.LogicalModelID != "" || input.Config.ChannelID != "channel" ||
							input.Config.ChannelModelKey != "gpt-image-a" || input.Config.PriceTierID != "tier-route-a" {
							t.Fatalf("submission changed channel selection: model=%s logical=%s config=%+v", task.Model, task.LogicalModelID, input.Config)
						}
					}
					orders, err := s.repo.BillingOrdersByTaskIDs("user", []string{id})
					if err != nil || len(orders) != 1 || orders[id].AmountMicrocredits != 10 {
						t.Fatalf("edited task reservation differs: %+v %v", orders, err)
					}
				}
				after := cloudAgentRevocationCounts(t, db)
				total := int64(len(ids)) * 10
				if after.tasks != before.tasks+int64(len(ids)) || after.orders != before.orders+int64(len(ids)) ||
					after.available != before.available-total || after.reserved != before.reserved+total {
					t.Fatalf("edited submission financial effects: before=%+v after=%+v", before, after)
				}
			})
		}
	}
}

func TestCloudAgentApprovalSpecEditRejectsPinnedRouteDrift(t *testing.T) {
	for _, batch := range []bool{false} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			s, db, run, state := cloudAgentSelectionEditFixture(t, batch, true)
			original := cloudAgentSelectionEditRoutes(t, &state, batch)
			if err := db.Model(&model.LogicalModelRoute{}).Where("id = ?", original[0].RouteID).Update("enabled", false).Error; err != nil {
				t.Fatal(err)
			}
			s.invalidateRouteCatalog()
			before := cloudAgentRevocationCounts(t, db)
			settings := CloudAgentMediaSettings{Size: "1024x1024"}
			err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", "", &settings)
			if err == nil || !strings.Contains(err.Error(), "供应线路已变化或暂不可用") {
				t.Fatalf("spec edit must reject drift rather than choose another route: %v", err)
			}
			_, restored := agentMediaBatchState(t, s, run.ID)
			if restored.Approval.Decision != "" || fmt.Sprint(original) != fmt.Sprint(cloudAgentSelectionEditRoutes(t, &restored, batch)) {
				t.Fatal("failed edit consumed or changed original approval")
			}
			if after := cloudAgentRevocationCounts(t, db); after != before {
				t.Fatalf("rejected edit financial effects: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestCloudAgentApprovalSpecEditRequotesPinnedRoute(t *testing.T) {
	for _, batch := range []bool{false} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			s, db, run, state := cloudAgentSelectionEditFixture(t, batch, true)
			original := cloudAgentSelectionEditRoutes(t, &state, batch)
			updated := map[string]bool{}
			for _, pinned := range original {
				if updated[pinned.ChannelModelID] {
					continue
				}
				updated[pinned.ChannelModelID] = true
				// Replace the tier in this isolated fixture: selectors are unique
				// per model even when their old price tier is disabled.
				if err := db.Delete(&model.ChannelModelPriceTier{}, "id = ?", pinned.PriceTierID).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&model.ChannelModelPriceTier{ID: "repriced-" + pinned.ChannelModelID, ChannelModelID: pinned.ChannelModelID,
					SelectorKey: "{}", SelectorJSON: "{}", BillingMode: "fixed_request", UnitPriceMicrocredits: 20, PriceConfigured: true, Enabled: true}).Error; err != nil {
					t.Fatal(err)
				}
			}
			s.invalidateRouteCatalog()
			before := cloudAgentRevocationCounts(t, db)
			settings := CloudAgentMediaSettings{Size: "1024x1024"}
			if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", "", &settings); err != nil {
				t.Fatalf("explicit edit must reprice the retained route: %v", err)
			}
			run, state = agentMediaBatchState(t, s, run.ID)
			for i, edited := range cloudAgentSelectionEditRoutes(t, &state, batch) {
				want := original[i]
				if edited.LogicalModelID != want.LogicalModelID || edited.LogicalModelRevisionID != want.LogicalModelRevisionID ||
					edited.RouteID != want.RouteID || edited.ChannelModelID != want.ChannelModelID || edited.PriceTierID != "repriced-"+want.ChannelModelID {
					t.Fatalf("requote changed route or kept stale tier: got=%+v original=%+v", edited, want)
				}
				amount := state.Approval.Prepared
				if batch {
					if state.MediaBatch.Items[i].Amount != 20 {
						t.Fatalf("batch requote amount=%d", state.MediaBatch.Items[i].Amount)
					}
				} else if amount.Quote.AmountMicrocredits != 20 {
					t.Fatalf("single requote amount=%d", amount.Quote.AmountMicrocredits)
				}
			}
			if after := cloudAgentRevocationCounts(t, db); after != before {
				t.Fatalf("requote reserved before submission: before=%+v after=%+v", before, after)
			}
			if err := s.executeCloudAgentToolCall(run, &state); err != nil {
				t.Fatal(err)
			}
			if batch {
				for range len(original) {
					if _, err := s.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			_, state = agentMediaBatchState(t, s, run.ID)
			ids := []string{state.MediaTaskID}
			if batch {
				ids = nil
				for _, item := range state.MediaBatch.Items {
					ids = append(ids, item.taskID())
				}
			}
			for i, id := range ids {
				task, err := s.repo.TaskForUser("user", id)
				if err != nil || task.RouteID != original[i].RouteID || task.ChannelModelID != original[i].ChannelModelID {
					t.Fatalf("requote submission lost pinned route: id=%s err=%v", id, err)
				}
				orders, err := s.repo.BillingOrdersByTaskIDs("user", []string{id})
				if err != nil || len(orders) != 1 || orders[id].AmountMicrocredits != 20 || orders[id].PriceTierID != "repriced-"+original[i].ChannelModelID {
					t.Fatalf("requote reservation lost new tier/amount: %+v %v", orders, err)
				}
			}
		})
	}
}

func TestCloudAgentApprovalSpecEditRejectsRecreatedRecord(t *testing.T) {
	for _, batch := range []bool{false} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			s, db, run, state := cloudAgentSelectionEditFixture(t, batch, false)
			record, err := s.repo.ChannelModel("cm-route-a")
			if err != nil {
				t.Fatal(err)
			}
			if err := db.Delete(&model.ChannelModel{}, "id = ?", record.ID).Error; err != nil {
				t.Fatal(err)
			}
			record.ID = "replacement-a"
			if err := db.Create(record).Error; err != nil {
				t.Fatal(err)
			}
			before := cloudAgentRevocationCounts(t, db)
			settings := CloudAgentMediaSettings{Size: "1024x1024"}
			err = s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", "", &settings)
			if err == nil {
				t.Fatal("spec edit accepted a recreated record")
			}
			var fieldErr *cloudAgentFieldArgumentError
			if !errors.As(err, &fieldErr) || fieldErr.Field != "selectionId" || fieldErr.Issue != "model_query_required" {
				t.Fatalf("expected selectionId/model_query_required, got %T %v", err, err)
			}
			if after := cloudAgentRevocationCounts(t, db); after != before {
				t.Fatalf("recreated record edit financial effects: before=%+v after=%+v", before, after)
			}
		})
	}
}

func TestCloudAgentApprovalSpecEditChangesVideoDuration(t *testing.T) {
	for _, batch := range []bool{false} {
		t.Run(fmt.Sprintf("batch=%t", batch), func(t *testing.T) {
			var s *Service
			var run *model.CloudAgentExecution
			var state cloudAgentRuntime
			var db *gorm.DB
			if batch {
				s, db = agentMediaBatchFixture(t)
				args := agentMediaBatchArgs("v1")
				args["durationSeconds"] = 5
				run, state = agentMediaBatchRun(t, s, args, 2)
			} else {
				var args cloudAgentMediaArgs
				s, db, args = agentMediaFixture(t)
				args.Duration = 5
				run, state = agentMediaRun(t, s, args, "request_approval")
			}
			if err := s.executeCloudAgentToolCall(run, &state); err != nil {
				t.Fatal(err)
			}
			run, state = agentMediaBatchState(t, s, run.ID)
			if state.Approval == nil {
				t.Fatal("missing video approval")
			}
			before := cloudAgentRevocationCounts(t, db)
			duration, audio := 10, true
			settings := CloudAgentMediaSettings{Size: "9:16", Quality: "720p", DurationSeconds: &duration, VideoGenerateAudio: &audio}
			if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", "", &settings); err != nil {
				t.Fatal(err)
			}
			run, state = agentMediaBatchState(t, s, run.ID)
			if batch {
				item := state.MediaBatch.Items[0]
				if item.Amount != 10 || item.Duration != 10 {
					t.Fatalf("edited batch quote/spec not updated: amount=%d duration=%d", item.Amount, item.Duration)
				}
			} else if state.Approval.Prepared.Quote.AmountMicrocredits != 10 {
				t.Fatalf("edited single quote not updated: %+v", state.Approval.Prepared.Quote)
			}
			if after := cloudAgentRevocationCounts(t, db); after != before {
				t.Fatalf("spec edit had financial effects: before=%+v after=%+v", before, after)
			}
			if err := s.executeCloudAgentToolCall(run, &state); err != nil {
				t.Fatal(err)
			}
			if batch {
				if _, err := s.stepCloudAgentMediaBatch(context.Background(), "user", run.ID); err != nil {
					t.Fatal(err)
				}
			}
			_, state = agentMediaBatchState(t, s, run.ID)
			id := state.MediaTaskID
			if batch {
				id = state.MediaBatch.Items[0].taskID()
			}
			task, err := s.repo.TaskForUser("user", id)
			if err != nil || task.Model != "seedance-test" {
				t.Fatalf("edited generation missing or changed model: id=%s err=%v", id, err)
			}
			var input map[string]any
			if err := json.Unmarshal([]byte(task.InputJSON), &input); err != nil {
				t.Fatal(err)
			}
			if stringValue(input["config"].(map[string]any)["videoSeconds"]) != "10" {
				t.Fatal("submitted task lost edited duration")
			}
			orders, err := s.repo.BillingOrdersByTaskIDs("user", []string{id})
			if err != nil || len(orders) != 1 || orders[id].AmountMicrocredits != 10 {
				t.Fatalf("edited video reservation differs: %+v %v", orders, err)
			}
		})
	}
}

func cloudAgentSelectionEditFixture(t *testing.T, batch, logical bool) (*Service, *gorm.DB, *model.CloudAgentExecution, cloudAgentRuntime) {
	t.Helper()
	var s *Service
	var db *gorm.DB
	var run *model.CloudAgentExecution
	var state cloudAgentRuntime
	if batch {
		var args map[string]any
		s, db, args = setupMultiRouteLogicalBatchFixture(t, 2)
		if !logical {
			args["channelId"], args["channelModelKey"] = "channel", "gpt-image-a"
		}
		run, state = agentMediaBatchRun(t, s, args, 4)
	} else {
		var args cloudAgentMediaArgs
		s, db, args = setupMultiRouteLogicalAgentFixture(t)
		if !logical {
			args.ChannelID, args.ChannelModelKey = "channel", "gpt-image-a"
		}
		run, state = agentMediaRun(t, s, args, "request_approval")
	}
	if err := s.executeCloudAgentToolCall(run, &state); err != nil {
		t.Fatal(err)
	}
	run, state = agentMediaBatchState(t, s, run.ID)
	if state.Approval == nil || (!batch && state.Approval.Prepared == nil) || (batch && state.MediaBatch == nil) {
		t.Fatalf("missing approval fixture: %+v", state.Events)
	}
	return s, db, run, state
}

func cloudAgentSelectionEditRoutes(t *testing.T, state *cloudAgentRuntime, batch bool) []pinnedLogicalRoute {
	t.Helper()
	if !batch {
		prepared := state.Approval.Prepared
		if prepared.Selection == nil {
			t.Fatal("missing durable selection")
		}
		if prepared.PinnedRoute != nil {
			return []pinnedLogicalRoute{*prepared.PinnedRoute}
		}
		return []pinnedLogicalRoute{{ChannelModelID: prepared.Selection.ChannelModelID}}
	}
	routes := []pinnedLogicalRoute{}
	for _, item := range state.MediaBatch.Items {
		if item.PinnedRoute != nil {
			routes = append(routes, *item.PinnedRoute)
			continue
		}
		var args cloudAgentMediaArgs
		if err := json.Unmarshal([]byte(item.Arguments), &args); err != nil {
			t.Fatal(err)
		}
		if args.ChannelModelID == "" {
			t.Fatal("missing batch record identity")
		}
		routes = append(routes, pinnedLogicalRoute{ChannelModelID: args.ChannelModelID})
	}
	return routes
}
