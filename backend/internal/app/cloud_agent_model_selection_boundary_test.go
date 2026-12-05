package app

import (
	"testing"
)

func TestCloudAgentModelSelectionReadOnlyFrozenDispatch(t *testing.T) {
	s, db, _ := agentMediaFixture(t)
	request := agentTestRequest()
	request.PermissionMode = "request_approval"
	definition, err := s.ResolveAgentDefinition("canvas", "")
	if err != nil {
		t.Fatal(err)
	}
	definition.ReadOnly = true
	var readTools []string
	for _, name := range definition.BusinessTools {
		if definition.toolRegistrations()[name].appliesToDefinition(definition) {
			readTools = append(readTools, name)
		}
	}
	definition.BusinessTools = readTools
	registry, err := newAgentDefinitionRegistry([]AgentDefinition{definition})
	if err != nil {
		t.Fatal(err)
	}
	s.agentDefinitions = registry
	run, err := s.CreateCloudAgentRun("user", request, "")
	if err != nil {
		t.Fatal(err)
	}
	_, state := agentMediaBatchState(t, s, run.ID)
	if state.Capabilities.Tools["model_list"] != 2 {
		t.Fatal("real read-only frozen directory lost model_list")
	}
	for _, name := range []string{"generate_media", "canvas_apply_ops"} {
		if state.Capabilities.Tools[name] != 0 {
			t.Fatalf("read-only frozen directory exposed %s", name)
		}
	}
	beforeTasks, beforeOrders := selectionRecoveryMediaCounts(t, db)
	_, state = agentSettleToolStep(t, s, db, run.ID, "readonly-models", "model_list", `{"mode":"video","size":"9:16","durationSeconds":5,"referenceNodeIds":["hero","cat"]}`)
	selectionQueryReceipt(t, &state, "readonly-models")
	if state.ReadToolCalls != 1 {
		t.Fatalf("read-only query was not budgeted: %d", state.ReadToolCalls)
	}
	if tasks, orders := selectionRecoveryMediaCounts(t, db); tasks != beforeTasks || orders != beforeOrders {
		t.Fatal("read-only query created media or orders")
	}
}
