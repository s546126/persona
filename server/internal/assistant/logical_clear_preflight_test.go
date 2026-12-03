package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/nwverse/persona/server/internal/conversationlog"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
)

type memClearSwitchStore struct {
	*memLogicalStore
	switches map[string]*db.ConversationSwitch
	begun    int
}

func (m *memClearSwitchStore) BeginConversationSwitch(_ context.Context, _, _ string, op db.ConversationSwitch) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.begun++
	if m.switches == nil {
		m.switches = map[string]*db.ConversationSwitch{}
	}
	accepted := op
	accepted.Phase = "accepted"
	m.switches[op.OperationID] = &accepted
	return nil
}

func (m *memClearSwitchStore) ConversationSwitch(_ context.Context, _, _, opID string) (*db.ConversationSwitch, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	op := m.switches[opID]
	if op == nil {
		return nil, nil
	}
	cp := *op
	return &cp, nil
}

func (m *memClearSwitchStore) ResolveConversationDelivery(context.Context, string, string, string, int64, string, string) error {
	return nil
}
func (m *memClearSwitchStore) RequeueConversationInput(context.Context, string, string, string, int64, string) error {
	return nil
}
func (m *memClearSwitchStore) RecordConversationPreparedCandidate(context.Context, db.ConversationPreparedCandidate) error {
	return nil
}
func (m *memClearSwitchStore) ConversationPreparedCandidates(context.Context) ([]db.ConversationPreparedCandidate, error) {
	return nil, nil
}
func (m *memClearSwitchStore) ConversationPreparedCandidateDone(context.Context, string, string) error {
	return nil
}
func (m *memClearSwitchStore) PutConversationHandoff(context.Context, string, string, string, json.RawMessage) error {
	return nil
}
func (m *memClearSwitchStore) ConversationPreparation(context.Context, string, string, string) (json.RawMessage, bool, error) {
	return nil, false, nil
}
func (m *memClearSwitchStore) ConversationPendingHandoff(context.Context, string, string, string) (json.RawMessage, error) {
	return nil, nil
}
func (m *memClearSwitchStore) ClearConversationPreparedSupervision(context.Context, string, string, string) error {
	return nil
}
func (m *memClearSwitchStore) ClaimConversationPreparation(context.Context, string, string, string, string) (bool, error) {
	return false, nil
}
func (m *memClearSwitchStore) ConversationPreparedSession(context.Context, string, string, string, string, int64) (string, error) {
	return "", nil
}
func (m *memClearSwitchStore) ResolveConversationPreparation(context.Context, string, string, string, string, string) error {
	return nil
}
func (m *memClearSwitchStore) ConversationUnresolvedInput(context.Context, string, string) (*db.ConversationInput, error) {
	return nil, nil
}
func (m *memClearSwitchStore) ConversationInputPending(context.Context, string, string) (bool, error) {
	return false, nil
}
func (m *memClearSwitchStore) AcceptIdleConversationSwitch(context.Context, string, string, string, int64) (bool, error) {
	return true, nil
}
func (m *memClearSwitchStore) CancelConversationSwitch(context.Context, string, string, string, int64, string) (bool, error) {
	return true, nil
}
func (m *memClearSwitchStore) NoteConversationSwitchError(context.Context, string, string, string, string) error {
	return nil
}
func (m *memClearSwitchStore) ConversationClosures(context.Context) ([][2]string, error) {
	return nil, nil
}
func (m *memClearSwitchStore) ConversationClosureDone(context.Context, string, string) error {
	return nil
}

var _ logicalSwitchStore = (*memClearSwitchStore)(nil)

func newClearPreflightFixture(t *testing.T, row proto.Session, turnState map[string]any) (*Service, *memClearSwitchStore, clearTestDevices) {
	t.Helper()
	base := &memStore{}
	st := &memClearSwitchStore{
		memLogicalStore: &memLogicalStore{
			Store: base,
			convs: map[[2]string]*db.LogicalConversation{
				{"server", "lead-chat"}: {
					MachineID: "server",
					SessionID: "lead-chat",
					Epoch:     1,
					Segments: []conversationlog.Segment{
						reloadSegment("seg-1", 1, "lead-chat", "agy", "agy", "active"),
					},
				},
			},
		},
	}
	devices := clearTestDevices{fleetDevs: newFleetDevs(), announced: true}
	node := devices.add("server", "Fixture")
	row.SessionID = "lead-chat"
	row.Assistant = true
	if row.Cwd == "" {
		row.Cwd = "/home/u/.persona/assistant"
	}
	if row.Agent == "" {
		row.Agent = "agy"
	}
	if row.Launcher == "" {
		row.Launcher = "agy"
	}
	devices.setSessions("server", []proto.Session{row})
	node.call = func(method string, _ json.RawMessage) (any, error) {
		switch method {
		case DeviceSessionGet:
			return map[string]any{"session": row, "ok": true}, nil
		case "assistant.segment.turn":
			return turnState, nil
		case "assistant.segment.check":
			return segmentTarget{Registered: true, Engine: "agy", SupervisionPolicy: true, Prepare: true}, nil
		default:
			return map[string]bool{"ok": true}, nil
		}
	}
	f := newFakeHub().withMachine()
	f.mu.Lock()
	f.known["lead-chat"] = true
	f.mu.Unlock()
	f.setSessions("server", row)
	s := newServiceOn(t, f, st)
	setSettings(t, s, func(cfg *Settings) {
		cfg.MachineID = "server"
		cfg.Main = "main-chat"
		cfg.Leaders = []string{"lead-chat"}
	})
	s.devs = &logicalDevices{Devices: devices, s: s}
	return s, st, devices
}

func TestDirectionClearPreflightWithoutDB(t *testing.T) {
	t.Run("at-rest node statuses clear even with stale hub row or legacy unverified reason", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			rowStatus string
			turnState map[string]any
		}{
			{
				name:      "done node with unknown hub row and legacy unverified reason",
				rowStatus: proto.StatusUnknown,
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
			},
			{
				name:      "done node with stale working hub row and legacy unverified reason",
				rowStatus: proto.StatusWorking,
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
			},
			{
				name:      "interrupted node with unknown hub row",
				rowStatus: proto.StatusUnknown,
				turnState: map[string]any{"status": proto.StatusInterrupted},
			},
			{
				name:      "offline node with unknown hub row",
				rowStatus: proto.StatusUnknown,
				turnState: map[string]any{"status": proto.StatusOffline},
			},
			{
				name:      "idle node with stale working hub row",
				rowStatus: proto.StatusWorking,
				turnState: map[string]any{"status": proto.StatusIdle},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, st, _ := newClearPreflightFixture(t, proto.Session{Status: tc.rowStatus}, tc.turnState)
				status, out := clearTestPost(t, s, "lead-chat", "")
				if status != http.StatusOK || out["phase"] != "accepted" || st.begun != 1 {
					t.Fatalf("expected 200 accepted and switch begun, got HTTP %d begun=%d body=%v", status, st.begun, out)
				}
			})
		}
	})

	t.Run("running turn without turn ID still refuses with 409 segment_turn_unverified and never interrupts", func(t *testing.T) {
		s, st, devices := newClearPreflightFixture(
			t,
			proto.Session{Status: proto.StatusWorking},
			map[string]any{"status": proto.StatusWorking, "reason": "segment_turn_unverified"},
		)
		status, out := clearTestPost(t, s, "lead-chat", "")
		if status != http.StatusConflict || out["code"] != "segment_turn_unverified" || st.begun != 0 {
			t.Fatalf("expected 409 segment_turn_unverified, got HTTP %d begun=%d body=%v", status, st.begun, out)
		}
		if calls := devices.callsTo("server", "assistant.segment.interrupt"); len(calls) != 0 {
			t.Fatalf("must not call assistant.segment.interrupt: %s", calls)
		}
		if calls := devices.callsTo("server", "session.interrupt"); len(calls) != 0 {
			t.Fatalf("must not call session.interrupt: %s", calls)
		}
		if calls := devices.callsTo("server", "assistant.segment.prepare"); len(calls) != 0 {
			t.Fatalf("must not call assistant.segment.prepare: %s", calls)
		}
	})

	t.Run("unknown node status fails closed even when hub row says idle", func(t *testing.T) {
		s, st, _ := newClearPreflightFixture(
			t,
			proto.Session{Status: proto.StatusIdle},
			map[string]any{"status": proto.StatusUnknown, "reason": "segment_turn_unverified"},
		)
		status, out := clearTestPost(t, s, "lead-chat", "")
		if status != http.StatusConflict || out["code"] != "segment_turn_unverified" || st.begun != 0 {
			t.Fatalf("expected fail-closed 409 segment_turn_unverified, got HTTP %d begun=%d body=%v", status, st.begun, out)
		}
	})

	t.Run("node and hub non-turn busy states report specific refusal codes instead of segment_turn_unverified", func(t *testing.T) {
		for _, tc := range []struct {
			name      string
			row       proto.Session
			turnState map[string]any
			want      string
		}{
			{
				name:      "hub background work",
				row:       proto.Session{Status: proto.StatusDone, Background: []proto.BackgroundTask{{ID: "bg-1", Kind: "monitor"}}},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
				want:      "segment_background_work",
			},
			{
				name:      "hub queued input",
				row:       proto.Session{Status: proto.StatusDone, Queued: []string{"queued message"}},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
				want:      "busy",
			},
			{
				name:      "hub compaction running",
				row:       proto.Session{Status: proto.StatusDone, Compaction: &proto.Compaction{State: proto.CompactionRunning}},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
				want:      "busy",
			},
			{
				name:      "hub session starting",
				row:       proto.Session{Status: proto.StatusDone, Starting: true},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_turn_unverified"},
				want:      "busy",
			},
			{
				name:      "node reported background work on done status",
				row:       proto.Session{Status: proto.StatusDone},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "segment_background_work"},
				want:      "segment_background_work",
			},
			{
				name:      "node reported busy on done status",
				row:       proto.Session{Status: proto.StatusDone},
				turnState: map[string]any{"status": proto.StatusDone, "reason": "busy"},
				want:      "busy",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				s, st, _ := newClearPreflightFixture(t, tc.row, tc.turnState)
				status, out := clearTestPost(t, s, "lead-chat", "")
				if status != http.StatusConflict || out["code"] != tc.want || st.begun != 0 {
					t.Fatalf("expected 409 %s, got HTTP %d begun=%d body=%v", tc.want, status, st.begun, out)
				}
			})
		}
	})
}
