package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

func setupMultiRouteLogicalAgentFixture(t *testing.T) (*Service, *gorm.DB, cloudAgentMediaArgs) {
	t.Helper()
	s, db, baseArgs := agentMediaFixture(t)
	capability := DefaultModelCapabilityConfigForModel(string(model.ChannelInterfaceOpenAIImage), "gpt-image-2")
	capability.Image.Size = ImageSizeConfig{Parameter: "size", Values: []string{"1024x1024"}, Default: "1024x1024"}
	capability.Image.Quality = ImageQualityConfig{Supported: false}
	capability.Image.Resolution = ImageResolutionConfig{Supported: false}
	capabilityJSON := mustEncodeModelCapabilityConfig(t, capability)
	spec, err := CapabilitySpecFromModelCapabilityConfig(capability, "image")
	if err != nil {
		t.Fatal(err)
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&model.SystemSetting{Key: featureAvailabilitySettingKey, ValueJSON: `{"frontendModelsEnabled":true}`},
		&model.ModelChannel{ID: "channel-b", Scope: model.ChannelScopeSystem, Enabled: true, Name: "渠道B"},
		&model.ChannelModel{ID: "cm-route-a", ChannelID: "channel", ModelKey: "gpt-image-a", DisplayName: "图A", Capability: "image", Protocol: model.ChannelInterfaceOpenAIImage, CapabilityConfigJSON: capabilityJSON, BillingMode: "fixed_request", PriceConfigured: true, Enabled: true},
		&model.ChannelModelPriceTier{ID: "tier-route-a", ChannelModelID: "cm-route-a", SelectorKey: "{}", SelectorJSON: "{}", BillingMode: "fixed_request", UnitPriceMicrocredits: 10, PriceConfigured: true, Enabled: true},
		&model.ChannelModel{ID: "cm-route-b", ChannelID: "channel-b", ModelKey: "gpt-image-b", DisplayName: "图B", Capability: "image", Protocol: model.ChannelInterfaceOpenAIImage, CapabilityConfigJSON: capabilityJSON, BillingMode: "fixed_request", PriceConfigured: true, Enabled: true},
		&model.ChannelModelPriceTier{ID: "tier-route-b", ChannelModelID: "cm-route-b", SelectorKey: "{}", SelectorJSON: "{}", BillingMode: "fixed_request", UnitPriceMicrocredits: 10, PriceConfigured: true, Enabled: true},
		&model.LogicalModel{ID: "logical-multi-image", Code: "logical-multi-image", Name: "多路由图片模型", Capability: "image", Enabled: true, ActiveRevisionID: "rev-multi-1", PricePolicy: "channel"},
		&model.LogicalModelRevision{ID: "rev-multi-1", LogicalModelID: "logical-multi-image", Version: 1, CapabilitySpecJSON: string(specJSON), DefaultOptionsJSON: `{"size":"1024x1024"}`},
		&model.LogicalModelRoute{ID: "route-a", LogicalModelRevisionID: "rev-multi-1", ChannelModelID: "cm-route-a", Enabled: true, Priority: 10, Weight: 1},
		&model.LogicalModelRoute{ID: "route-b", LogicalModelRevisionID: "rev-multi-1", ChannelModelID: "cm-route-b", Enabled: true, Priority: 10, Weight: 1},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	s.invalidateRouteCatalog()
	cloudAgentProjectForDefaultModel(t, db, "logical-multi-image")
	args := baseArgs
	args.Mode = "image"
	args.LogicalModelID = ""
	args.ChannelID, args.ChannelModelKey = "", ""
	args.Duration, args.VideoGenerateAudio = 0, nil
	args.Size, args.ImageResolution, args.Quality = "1024x1024", "", ""
	args.ReferenceNodeIDs = []string{"cat"}
	args.SourceNodeID = ""
	return s, db, args
}

func TestCloudAgentMultiRouteApprovalPinsSelectedRouteOnEnqueue(t *testing.T) {
	s, db, args := setupMultiRouteLogicalAgentFixture(t)
	seenRoutes := map[string]int{}
	for i := range 12 {
		iterArgs := args
		iterArgs.NodeID = fmt.Sprintf("image-shot-%d", i)
		_, _, doc, _ := s.repo.CanvasDocumentMap("user", "agent-canvas")
		iterArgs.SnapshotHash = cloudAgentCanvasHash(doc)

		run, _ := agentMediaRun(t, s, iterArgs, "request_approval", fmt.Sprintf("multi-route-run-%d", i))
		if _, err := s.PiToolAdvance("user", run.ID, "worker-a", agentPiToolTaskID(t, s, run.ID), "media-call"); err != nil {
			t.Fatalf("iteration %d request approval: %v", i, err)
		}
		latest, err := s.repo.CloudAgent("user", run.ID)
		if err != nil {
			t.Fatal(err)
		}
		state, err := cloudAgentDecode(latest)
		if err != nil || state.Approval == nil || state.Approval.Prepared == nil || state.Approval.Prepared.PinnedRoute == nil {
			t.Fatalf("iteration %d missing prepared pinned route: %v", i, err)
		}
		pinned := state.Approval.Prepared.PinnedRoute
		if pub := state.Approval.Prepared.publicView(); pub.PinnedRoute != nil {
			t.Fatalf("publicView must strip PinnedRoute, got %+v", pub.PinnedRoute)
		}
		if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
			t.Fatalf("iteration %d approve: %v", i, err)
		}
		if _, err := s.PiToolAdvance("user", run.ID, "worker-a", agentPiToolTaskID(t, s, run.ID), "media-call"); err != nil {
			t.Fatalf("iteration %d enqueue: %v", i, err)
		}
		latest, _ = s.repo.CloudAgent("user", run.ID)
		state, _ = cloudAgentDecode(latest)
		if state.MediaTaskID == "" {
			t.Fatalf("iteration %d failed to enqueue approved multi-route task: events=%+v", i, state.Events)
		}
		task, err := s.repo.TaskForUser("user", state.MediaTaskID)
		if err != nil {
			t.Fatal(err)
		}
		if task.RouteID != pinned.RouteID || task.ChannelModelID != pinned.ChannelModelID || task.LogicalModelRevisionID != pinned.LogicalModelRevisionID {
			t.Fatalf("iteration %d drifted route: got (%q, %q, %q), want (%q, %q, %q)", i, task.RouteID, task.ChannelModelID, task.LogicalModelRevisionID, pinned.RouteID, pinned.ChannelModelID, pinned.LogicalModelRevisionID)
		}
		seenRoutes[task.RouteID]++
		if err := db.Model(&model.Task{}).Where("id = ?", task.ID).Update("status", model.TaskStatusSucceeded).Error; err != nil {
			t.Fatal(err)
		}
	}
	if len(seenRoutes) < 2 {
		var total int64
		db.Model(&model.Task{}).Where("type = ?", "canvas_image").Count(&total)
		t.Logf("note: only %v sampled across %d tasks; deterministic pinning still verified on every task", seenRoutes, total)
	}
}

func TestCloudAgentPinnedRouteRejectsDriftBeforeEnqueue(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, s *Service, db *gorm.DB, pinned *pinnedLogicalRoute)
		want   string
	}{
		{
			name: "pinned route disabled",
			mutate: func(t *testing.T, s *Service, db *gorm.DB, pinned *pinnedLogicalRoute) {
				if err := db.Model(&model.LogicalModelRoute{}).Where("id = ?", pinned.RouteID).Update("enabled", false).Error; err != nil {
					t.Fatal(err)
				}
				s.invalidateRouteCatalog()
			},
			want: "供应线路已变化或暂不可用",
		},
		{
			name: "channel group access revoked",
			mutate: func(t *testing.T, s *Service, db *gorm.DB, pinned *pinnedLogicalRoute) {
				otherChannel := "channel-b"
				if pinned.ChannelModelID == "cm-route-b" {
					otherChannel = "channel"
				}
				group := &model.UserGroup{ID: "restricted-group", Code: "restricted", Name: "受限组", RatioBasisPoints: 10000}
				if err := db.Create(group).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&model.UserGroupChannel{GroupID: group.ID, ChannelID: otherChannel}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&model.User{}).Where("id = ?", "user").Update("user_group", group.Code).Error; err != nil {
					t.Fatal(err)
				}
				s.invalidateUserGroups()
			},
			want: "供应线路已变化或暂不可用",
		},
		{
			name: "logical model revision updated",
			mutate: func(t *testing.T, s *Service, db *gorm.DB, pinned *pinnedLogicalRoute) {
				var oldRev model.LogicalModelRevision
				if err := db.First(&oldRev, "id = ?", pinned.LogicalModelRevisionID).Error; err != nil {
					t.Fatal(err)
				}
				newRev := model.LogicalModelRevision{ID: "rev-multi-2", LogicalModelID: oldRev.LogicalModelID, Version: 2, CapabilitySpecJSON: oldRev.CapabilitySpecJSON, DefaultOptionsJSON: oldRev.DefaultOptionsJSON}
				if err := db.Create(&newRev).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&model.LogicalModelRoute{ID: "route-v2", LogicalModelRevisionID: newRev.ID, ChannelModelID: pinned.ChannelModelID, Enabled: true, Priority: 10, Weight: 1}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Model(&model.LogicalModel{}).Where("id = ?", oldRev.LogicalModelID).Update("active_revision_id", newRev.ID).Error; err != nil {
					t.Fatal(err)
				}
				s.invalidateRouteCatalog()
			},
			want: "模型版本已更新",
		},
		{
			name: "price tier replaced",
			mutate: func(t *testing.T, s *Service, db *gorm.DB, pinned *pinnedLogicalRoute) {
				if err := db.Where("id = ?", pinned.PriceTierID).Delete(&model.ChannelModelPriceTier{}).Error; err != nil {
					t.Fatal(err)
				}
				if err := db.Create(&model.ChannelModelPriceTier{
					ID: "tier-replacement", ChannelModelID: pinned.ChannelModelID, SelectorKey: "{}", SelectorJSON: "{}",
					BillingMode: "fixed_request", UnitPriceMicrocredits: 10, PriceConfigured: true, Enabled: true,
				}).Error; err != nil {
					t.Fatal(err)
				}
				s.invalidateRouteCatalog()
			},
			want: "模型价格档已变化",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, db, args := setupMultiRouteLogicalAgentFixture(t)
			run, _ := agentMediaRun(t, s, args, "request_approval", "pinned-drift-"+tc.name)
			if _, err := s.PiToolAdvance("user", run.ID, "worker-a", agentPiToolTaskID(t, s, run.ID), "media-call"); err != nil {
				t.Fatal(err)
			}
			latest, _ := s.repo.CloudAgent("user", run.ID)
			state, err := cloudAgentDecode(latest)
			if err != nil || state.Approval == nil || state.Approval.Prepared == nil || state.Approval.Prepared.PinnedRoute == nil {
				t.Fatalf("missing prepared approval: %v", err)
			}
			if err := s.DecideCloudAgentApproval("user", run.ID, state.Approval.ID, "approve", ""); err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, s, db, state.Approval.Prepared.PinnedRoute)

			if _, err := s.PiToolAdvance("user", run.ID, "worker-a", agentPiToolTaskID(t, s, run.ID), "media-call"); err != nil {
				t.Fatalf("enqueue tool advance returned unexpected error: %v", err)
			}
			var count int64
			db.Model(&model.Task{}).Where("type = ?", "canvas_image").Count(&count)
			if count != 0 {
				t.Fatalf("expected 0 tasks on drift %q, got %d", tc.name, count)
			}
			latest, _ = s.repo.CloudAgent("user", run.ID)
			state, _ = cloudAgentDecode(latest)
			lastMsg := state.Canonical.Messages[len(state.Canonical.Messages)-1]
			content, _ := lastMsg["content"].(string)
			if !strings.Contains(content, tc.want) {
				t.Fatalf("tool receipt = %q, want substring %q", content, tc.want)
			}
		})
	}
}

func setupMultiRouteLogicalBatchFixture(t *testing.T, count int) (*Service, *gorm.DB, map[string]any) {
	t.Helper()
	s, db, _ := setupMultiRouteLogicalAgentFixture(t)
	s.mediaBatchMu.Lock()
	s.mediaBatchClosed = true
	s.mediaBatchMu.Unlock()
	project, _, doc, err := s.repo.CanvasDocumentMap("user", "agent-canvas")
	if err != nil {
		t.Fatal(err)
	}
	imageCap, _ := cloudAgentNodeCapabilityForType("image")
	nodes := creationMaps(doc["nodes"])
	connections := creationMaps(doc["connections"])
	items := make([]map[string]any, 0, count)
	for i := range count {
		nodeID := fmt.Sprintf("img-batch-%d", i)
		nodes = append(nodes, map[string]any{
			"id": nodeID, "type": "image", "title": fmt.Sprintf("分镜图 %d", i+1),
			"position": map[string]any{"x": 900, "y": float64(10 + i*260)}, "width": 320, "height": 320,
			"metadata": imageCap.Metadata(fmt.Sprintf("画一个清晰的测试分镜 %d", i+1)),
		})
		connections = append(connections, map[string]any{"id": fmt.Sprintf("edge-batch-%d", i), "fromNodeId": "cat", "toNodeId": nodeID})
		items = append(items, map[string]any{"nodeId": nodeID})
	}
	doc["nodes"] = nodes
	doc["connections"] = connections
	if err := s.repo.UpsertCanvasDocument(project, doc); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{
		"mode": "image", "size": "1024x1024",
		"concurrency": 2, "maxRetriesPerItem": 0, "items": items,
	}
	return s, db, args
}
