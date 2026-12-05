package projection

import (
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestExternalRunProjection(t *testing.T) {
	now := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		status  assistantwire.TodoExternalRunStatus
		todosV2 bool
		phase   assistantwire.TodoPhase
		section assistantwire.TodoListSection
	}{
		{"running", assistantwire.TodoExternalRunStatusRunning, true, assistantwire.TodoPhaseWorking, assistantwire.TodoListSectionWorking},
		{"waiting", assistantwire.TodoExternalRunStatusWaiting, true, assistantwire.TodoPhaseNeedsYou, assistantwire.TodoListSectionNeedsYou},
		{"done", assistantwire.TodoExternalRunStatusDone, true, assistantwire.TodoPhaseReady, assistantwire.TodoListSectionJustFinished},
		{"failed", assistantwire.TodoExternalRunStatusFailed, true, assistantwire.TodoPhaseTodo, assistantwire.TodoListSectionTodo},
		{"cancelled", assistantwire.TodoExternalRunStatusCancelled, true, assistantwire.TodoPhaseTodo, assistantwire.TodoListSectionTodo},
		{"feature off", assistantwire.TodoExternalRunStatusRunning, false, assistantwire.TodoPhaseTodo, assistantwire.TodoListSectionTodo},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := Facts{
				ID: "todo_external", Title: "Release", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour),
				TodosV2: tc.todosV2,
				ExternalRun: &assistantwire.TodoExternalRun{
					Source: "workflow", RunID: "run-1", Status: tc.status, Summary: "Checks", UpdatedAt: now.Add(-time.Minute),
				},
			}
			got := View(f, now)
			if got.Phase != tc.phase || got.Section != tc.section {
				t.Fatalf("view = %+v, want phase=%s section=%s", got, tc.phase, tc.section)
			}
		})
	}
}

// externalLine checks a row's line key and its arguments exactly.
func externalLine(t *testing.T, name string, got *assistantwire.TodoLine, key assistantwire.TodoLineKey, args map[string]string) {
	t.Helper()
	if got == nil || got.Key != string(key) || len(got.Args) != len(args) {
		t.Fatalf("%s: line = %+v, want %s %v", name, got, key, args)
	}
	for k, v := range args {
		if got.Args[k] != v {
			t.Fatalf("%s: line = %+v, want %s %v", name, got, key, args)
		}
	}
}

func TestExternalRunWaitingAndEndLines(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	updated := now.Add(-time.Minute)
	canonicalIdle := func() *assistantwire.TodoDisplayState {
		return &assistantwire.TodoDisplayState{Section: "todo", Lifecycle: "open", ExecutionState: "idle"}
	}
	for _, tc := range []struct {
		name    string
		status  assistantwire.TodoExternalRunStatus
		summary string
		reason  assistantwire.TodoReason
		key     assistantwire.TodoLineKey
		args    map[string]string
	}{
		{"waiting with summary", assistantwire.TodoExternalRunStatusWaiting, "Approve the file write?", assistantwire.TodoReasonAgentAsks,
			assistantwire.TodoLineKeyAgentAsks, map[string]string{"run": "muse", "text": "Approve the file write?"}},
		{"waiting without summary", assistantwire.TodoExternalRunStatusWaiting, "", assistantwire.TodoReasonAgentAsks,
			assistantwire.TodoLineKeyAgentAsks, map[string]string{"run": "muse", "text": "waiting"}},
		{"running unchanged", assistantwire.TodoExternalRunStatusRunning, "Writing tests", assistantwire.TodoReasonAgentRunning,
			assistantwire.TodoLineKeyWorking, map[string]string{"run": "muse", "text": "Writing tests"}},
		{"failed with reason", assistantwire.TodoExternalRunStatusFailed, "Usage limit reached", assistantwire.TodoReasonRest,
			assistantwire.TodoLineKeyFinished, map[string]string{"run": "muse", "reason": "Usage limit reached"}},
		{"cancelled with reason", assistantwire.TodoExternalRunStatusCancelled, "Computer offline", assistantwire.TodoReasonRest,
			assistantwire.TodoLineKeyFinished, map[string]string{"run": "muse", "reason": "Computer offline"}},
		{"failed without reason", assistantwire.TodoExternalRunStatusFailed, "", assistantwire.TodoReasonRest,
			assistantwire.TodoLineKeyFinished, map[string]string{"run": "muse"}},
	} {
		for _, canonical := range []bool{false, true} {
			name := tc.name + " legacy"
			f := Facts{
				ID: "todo_external", Title: "Ensemble", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), TodosV2: true,
				ExternalRun: &assistantwire.TodoExternalRun{Source: "muse", RunID: "run-1", Status: tc.status, Summary: tc.summary, UpdatedAt: updated},
			}
			if canonical {
				name = tc.name + " canonical"
				f.Canonical = canonicalIdle()
			}
			got := View(f, now)
			if got.Reason != tc.reason {
				t.Fatalf("%s: reason = %q, want %q (view %+v)", name, got.Reason, tc.reason, got)
			}
			if tc.status == assistantwire.TodoExternalRunStatusWaiting {
				if got.Phase != assistantwire.TodoPhaseNeedsYou || got.Section != assistantwire.TodoListSectionNeedsYou || len(got.Asks) != 0 {
					t.Fatalf("%s: view = %+v, want needs_you with no asks", name, got)
				}
			}
			externalLine(t, name, got.Line, tc.key, tc.args)
			if !got.Since.Equal(updated) {
				t.Fatalf("%s: since = %v, want %v", name, got.Since, updated)
			}
		}
	}
}

// A waiting external run only reads for an open, idle local axis: a local run or a close keeps its canonical section.
func TestExternalRunWaitingKeepsCanonicalLocalState(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	f := Facts{
		ID: "todo_external", Title: "Ensemble", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), TodosV2: true,
		Canonical:   &assistantwire.TodoDisplayState{Section: "working", Lifecycle: "open", ExecutionState: "running"},
		ExternalRun: &assistantwire.TodoExternalRun{Source: "muse", RunID: "run-1", Status: assistantwire.TodoExternalRunStatusWaiting, UpdatedAt: now},
	}
	if got := View(f, now); got.Section != assistantwire.TodoListSectionWorking {
		t.Fatalf("running local axis: view = %+v, want working", got)
	}
}

// The legacy fallback (no display state yet, a manager that has not written it) keeps the same gate as the canonical
// projection: a waiting external run reads as Needs you only while nothing local is under way, and the to-do's own
// decision keeps its row and its ask.
func TestExternalRunWaitingLegacyNeedsAnIdleLocalAxis(t *testing.T) {
	now := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	base := func() Facts {
		return Facts{
			ID: "todo_external", Title: "Review the draft", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour), TodosV2: true,
			ExternalRun: &assistantwire.TodoExternalRun{Source: "runner", RunID: "run-1", Status: assistantwire.TodoExternalRunStatusWaiting,
				Summary: "Approve the file write?", UpdatedAt: now.Add(-time.Minute)},
		}
	}

	idle := base()
	if got := View(idle, now); got.Section != assistantwire.TodoListSectionNeedsYou || got.Reason != assistantwire.TodoReasonAgentAsks {
		t.Fatalf("idle local axis: view = %+v, want needs_you agent_asks", got)
	}

	working := base()
	working.Agents = []Agent{{MachineID: "box", SessionID: "local-1"}}
	working.Sessions = []proto.Session{{MachineID: "box", SessionID: "local-1", Status: proto.StatusWorking, State: proto.StateWorking,
		Activity: "Running tests", UpdatedAt: now}}
	if got := View(working, now); got.Phase != assistantwire.TodoPhaseWorking || got.Section != assistantwire.TodoListSectionWorking {
		t.Fatalf("local run working: view = %+v, want working", got)
	}

	decides := base()
	decides.Supervision = &Supervision{State: reviewNeedsUser}
	decides.Ask = &Ask{Outcome: outcomeDecide, AskedAt: now.Add(-10 * time.Minute), Question: "Which date works?", Verdict: "Confirm the workshop date"}
	got := View(decides, now)
	if got.Section != assistantwire.TodoListSectionNeedsYou || got.Reason != assistantwire.TodoReasonOwnerDecides {
		t.Fatalf("own decision: view = %+v, want needs_you owner_decides", got)
	}
	if len(got.Asks) != 1 || got.Asks[0].Kind != assistantwire.OwnerAskKindDecision || got.Asks[0].Text != "Which date works?" {
		t.Fatalf("own decision: asks = %+v, want the to-do's decision", got.Asks)
	}
}
