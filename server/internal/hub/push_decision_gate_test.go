package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

// decisionGateTestHub wraps assistantLink so an in-memory assistant.Service talks to the real Hub's
// NotifyRequest/deliverPushFrom pipeline while serving test conversation transcripts via DeviceCall.
type decisionGateTestHub struct {
	assistantLink
	itemsBySession map[string][]proto.Item
	sessions       []proto.Session
}

func (*decisionGateTestHub) InboxChanged(context.Context, assistantwire.InboxChanged) {}

func (*decisionGateTestHub) CredentialRevoked(context.Context, string) (bool, error) {
	return false, nil
}

func (*decisionGateTestHub) Tell(string, any) error { return nil }

func (d *decisionGateTestHub) Hello(ctx context.Context) (assistantwire.Hello, error) {
	h, err := d.assistantLink.Hello(ctx)
	if err != nil {
		return h, err
	}
	h.Locale = "en"
	return h, nil
}

func (d *decisionGateTestHub) DeviceCall(ctx context.Context, p assistantwire.DeviceCall) (json.RawMessage, error) {
	switch p.Method {
	case assistantwire.DeviceDevicesList:
		return json.Marshal(map[string]any{"devices": []assistantwire.Device{{ID: "mac", Name: "mac", Online: true, Reachable: true}}})
	case assistantwire.DeviceSessionsList:
		return json.Marshal(map[string]any{"sessions": d.sessions})
	case assistantwire.DeviceSessionItems:
		var req struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal(p.Params, &req)
		return json.Marshal(map[string]any{"items": d.itemsBySession[req.SessionID]})
	default:
		return d.assistantLink.DeviceCall(ctx, p)
	}
}

func readAssistantNotifications(t *testing.T, svc *assistant.Service) []assistantwire.NotificationRecord {
	t.Helper()
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/assistant/notifications", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assistant/notifications = %d %s", rec.Code, rec.Body.String())
	}
	var resp assistantwire.NotificationsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode notifications: %v", err)
	}
	return resp.Notifications
}

// When push grading is off (default), only three classes of pushes ring the phone:
//  1. Owner decision cards (categories 1-6, ask_user, needs_user, escalated cards);
//  2. Owner-subscribed alerts/reminders (category 7, scheduled/watch tasks, verified one-time owner_quote);
//  3. P0.
//
// Routine progress/result notify_user pushes do not ring APNs and land in assistant.notifications with held=true and
// an explicit held_reason.
func TestDecisionGateOffAllowsThreeClassesAndSuppressesRoutineNotifyUser(t *testing.T) {
	h, f := gradingHub(t)
	mainGradingProfile(h)
	attempts := gradingAttempts(h)

	// 1. Class 1: Owner decision cards (NotifyDecide + NotifyInput ask_user) ring.
	dec := assistantwire.Notification{
		ID:        "ntf_decide",
		Kind:      assistantwire.NotifyDecide,
		DeviceID:  "mac",
		SessionID: "main-conv",
		Title:     "Approve release",
		Body:      "Choose option A or B",
		Todo: &assistantwire.NotifyTodo{
			ID:        "todo_1",
			AskedAt:   time.Now().UTC(),
			Recommend: "Option A",
		},
	}
	out, err := h.deliverPushFrom(assistantwire.AssistantID, dec)
	if err != nil || heldOf(out) != "" {
		t.Fatalf("NotifyDecide with grading off: out=%+v err=%v, want pushed", out, err)
	}

	ix := proto.Interaction{
		ID:        "ix_ask_user",
		MachineID: "mac",
		SessionID: "main-conv",
		Kind:      proto.IxQuestion,
		ToolName:  "ask_user",
		Summary:   "Which database region?",
	}
	h.takeFleetInteractions([]proto.Interaction{ix})
	out, err = h.deliverPushFrom(assistantwire.AssistantID, assistantwire.Notification{
		ID:          "ntf_ask_user",
		Kind:        assistantwire.NotifyInput,
		DeviceID:    "mac",
		SessionID:   "main-conv",
		Level:       assistantwire.LevelP1,
		Interaction: &ix,
	})
	if err != nil || heldOf(out) != "" {
		t.Fatalf("ask_user NotifyInput with grading off: out=%+v err=%v, want pushed", out, err)
	}

	// 2. Class 2: Owner-subscribed scheduled task result (NotifyDone) rings.
	done := gradingNotifyUserPush("briefing-conv", "")
	done.ID = "ntf_done"
	done.Kind = assistantwire.NotifyDone
	done.Asked = false
	out, err = h.deliverPushFrom(assistantwire.AssistantID, done)
	if err != nil || heldOf(out) != "" {
		t.Fatalf("NotifyDone with grading off: out=%+v err=%v, want pushed", out, err)
	}

	// 3. Class 3: Explicit P0 notify_user rings.
	p0 := gradingNotifyUserPush("routine-conv", assistantwire.LevelP0)
	p0.ID = "ntf_p0"
	out, err = h.deliverPushFrom(assistantwire.AssistantID, p0)
	if err != nil || heldOf(out) != "" {
		t.Fatalf("P0 notify_user with grading off: out=%+v err=%v, want pushed", out, err)
	}

	if *attempts != 4 {
		t.Fatalf("allowed push attempts = %d, want 4", *attempts)
	}
	if calls := len(f.calls(t, 4)); calls != 4 {
		t.Fatalf("APNs calls for allowed classes = %d, want 4", calls)
	}

	// 4. Uncategorized notify_user (progress/result report from main or non-main) must NOT ring when grading is off.
	for _, sess := range []string{"main-conv", "routine-conv", "supervisor-conv"} {
		n := gradingNotifyUserPush(sess, "")
		n.ID = "ntf_progress_" + sess
		out, err = h.deliverPushFrom(assistantwire.AssistantID, n)
		if err != nil {
			t.Fatalf("deliverPushFrom(%s): %v", sess, err)
		}
		if heldOf(out) == "" {
			t.Fatalf("uncategorized notify_user from %s rang phone with push grading off (held=%q, want non-empty reason)", sess, heldOf(out))
		}
		if out.devices != 0 {
			t.Fatalf("uncategorized notify_user from %s reported devices=%d, want 0", sess, out.devices)
		}
	}
	if *attempts != 4 {
		t.Fatalf("uncategorized notify_user triggered phone push attempts: got %d, want 4", *attempts)
	}
	if calls := len(f.calls(t, 4)); calls != 4 {
		t.Fatalf("APNs calls after suppressed notify_user = %d, want still 4", calls)
	}
	// Held pushes under push grading off do not pollute push-grading ln_intercepts.
	if view := h.push.heldPushesView("", 0); len(view) != 0 {
		t.Fatalf("ln_intercepts = %+v, want empty when push grading is off", view)
	}
}

// End-to-end Assistant + Hub with push grading off:
//   - ordinary notify_user progress update does NOT ring and lands in GET /api/v1/assistant/notifications with held=true and held_reason;
//   - owner-created scheduled/watch task calling notify_user STILL rings;
//   - owner-requested "tell me when X is ready" via verified owner_quote rings ONCE, and reusing the same quote or
//     forging a quote does NOT ring;
//   - explicit P0 notify_user rings;
//   - turning push grading ON preserves existing push-grading behavior (main chat pushes, non-main held as ln_p1_held).
func TestDecisionGateEndToEndAssistantAndHub(t *testing.T) {
	h, f := gradingHub(t)
	mainGradingProfile(h)
	attempts := gradingAttempts(h)

	now := time.Now().UTC()
	st := &settingsStore{vals: map[string][]byte{}}
	ctx := context.Background()
	if err := st.PutSetting(ctx, "assistant", assistant.Settings{
		MachineID: "mac",
		Main:      "main-conv",
		Timezone:  "UTC",
	}); err != nil {
		t.Fatal(err)
	}
	// Seed one owner-created watch task ("new mail alert") and one supervised to-do patrol task.
	if err := st.PutSetting(ctx, "assistant.tasks", []assistant.Task{
		{
			ID:           "rt_mail_watch",
			Title:        "New mail alert",
			Prompt:       "Check inbox and alert me on new mail",
			Repeat:       "interval",
			EveryMinutes: 15,
			Enabled:      true,
			Push:         assistantwire.PushAsked,
			RunMachineID: "mac",
			RunSessionID: "mail-watch-conv",
		},
		{
			ID:           "rt_todo_patrol",
			Title:        "Todo progress patrol",
			Prompt:       "Check task progress",
			Repeat:       "interval",
			EveryMinutes: 30,
			Enabled:      true,
			Push:         assistantwire.PushAsked,
			TodoID:       "todo_supervised_1",
			CreatedBy:    "assistant",
			RunMachineID: "mac",
			RunSessionID: "todo-patrol-conv",
		},
	}); err != nil {
		t.Fatal(err)
	}

	link := &decisionGateTestHub{
		assistantLink: assistantLink{h},
		sessions: []proto.Session{
			{MachineID: "mac", SessionID: "main-conv", Title: "Persona", Assistant: true},
			{MachineID: "mac", SessionID: "side-conv", Title: "Build check", Assistant: true},
			{MachineID: "mac", SessionID: "mail-watch-conv", Title: "New mail alert", Assistant: true},
			{MachineID: "mac", SessionID: "todo-patrol-conv", Title: "Todo progress patrol", Assistant: true},
		},
		itemsBySession: map[string][]proto.Item{
			"side-conv": {
				{Seq: 1, Role: "user", Kind: proto.KindText, Text: "Run the release build and tell me when the build is ready", TS: now.Add(-2 * time.Minute)},
				{Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "Starting the build now.", TS: now.Add(-time.Minute)},
			},
		},
	}
	svc := assistant.New(assistant.Options{
		Hub:   link,
		Store: func() assistant.Store { return st },
		Logf:  t.Logf,
	})

	callNotify := func(session string, args map[string]any) proto.ToolResult {
		t.Helper()
		raw, _ := json.Marshal(args)
		return svc.Tool(ctx, assistant.ToolCall{
			Name:      "notify_user",
			Arguments: raw,
			MachineID: "mac",
			SessionID: session,
		})
	}

	// 1. Ordinary progress update in main chat: does NOT ring, lands in notification list with held=true & held_reason.
	res := callNotify("main-conv", map[string]any{"title": "Progress update", "body": "Halfway through refactoring."})
	if res.IsError {
		t.Fatalf("ordinary notify_user returned error: %+v", res)
	}
	if *attempts != 0 {
		t.Fatalf("ordinary notify_user rang phone: attempts=%d, want 0", *attempts)
	}
	if len(res.Content) == 0 || strings.Contains(strings.ToLower(res.Content[0].Text), "sent to 1 device") {
		t.Fatalf("ordinary notify_user answer should say it did not ring phone, got %+v", res.Content)
	}

	// 2. Supervised to-do patrol notify_user (TodoID != ""): NOT an owner-subscribed alert -> does NOT ring.
	res = callNotify("todo-patrol-conv", map[string]any{"title": "Patrol update", "body": "Worker is still running tests."})
	if res.IsError {
		t.Fatalf("todo patrol notify_user returned error: %+v", res)
	}
	if *attempts != 0 {
		t.Fatalf("supervised to-do patrol notify_user rang phone: attempts=%d, want 0", *attempts)
	}

	// 3. Forged owner_quote (not in transcript): server rejects -> does NOT ring.
	res = callNotify("side-conv", map[string]any{
		"title":       "Status",
		"body":        "Routine check",
		"owner_quote": "notify me about every routine step",
	})
	if res.IsError {
		t.Fatalf("forged owner_quote returned error: %+v", res)
	}
	if *attempts != 0 {
		t.Fatalf("forged owner_quote rang phone: attempts=%d, want 0", *attempts)
	}

	// 4. Owner-subscribed watch task ("New mail alert") calling notify_user: RINGS!
	res = callNotify("mail-watch-conv", map[string]any{"title": "New mail", "body": "Invoice from vendor arrived."})
	if res.IsError {
		t.Fatalf("mail watch notify_user returned error: %+v", res)
	}
	if *attempts != 1 {
		t.Fatalf("owner-subscribed watch task notify_user did not ring: attempts=%d, want 1", *attempts)
	}

	// 5. Verified owner_quote ("tell me when the build is ready"): FIRST call RINGS, SECOND call reusing same quote does NOT ring!
	res = callNotify("side-conv", map[string]any{
		"title":       "Build ready",
		"body":        "Release build passed.",
		"owner_quote": "tell me when the build is ready",
	})
	if res.IsError {
		t.Fatalf("verified owner_quote notify_user returned error: %+v", res)
	}
	if *attempts != 2 {
		t.Fatalf("first verified owner_quote did not ring: attempts=%d, want 2", *attempts)
	}

	res = callNotify("side-conv", map[string]any{
		"title":       "Follow-up note",
		"body":        "Another note reusing old quote.",
		"owner_quote": "tell me when the build is ready",
	})
	if res.IsError {
		t.Fatalf("reused owner_quote notify_user returned error: %+v", res)
	}
	if *attempts != 2 {
		t.Fatalf("reused owner_quote rang a second time: attempts=%d, want still 2", *attempts)
	}

	// 6. Explicit P0 notify_user: RINGS!
	res = callNotify("side-conv", map[string]any{
		"title":      "Production outage",
		"body":       "Primary endpoint is down.",
		"push_level": "P0",
	})
	if res.IsError {
		t.Fatalf("P0 notify_user returned error: %+v", res)
	}
	if *attempts != 3 {
		t.Fatalf("P0 notify_user did not ring: attempts=%d, want 3", *attempts)
	}
	if calls := len(f.calls(t, 3)); calls != 3 {
		t.Fatalf("APNs calls = %d, want 3", calls)
	}

	// Verify notification log recorded ALL calls, with held=true and non-empty held_reason on suppressed entries.
	notifs := readAssistantNotifications(t, svc)
	byTitle := map[string]assistantwire.NotificationRecord{}
	for _, rec := range notifs {
		byTitle[rec.Title] = rec
	}
	for _, suppressed := range []string{"Progress update", "Patrol update", "Status", "Follow-up note"} {
		rec, ok := byTitle[suppressed]
		if !ok {
			t.Fatalf("missing suppressed notification %q in GET /api/v1/assistant/notifications: %+v", suppressed, notifs)
		}
		if !rec.Held || rec.HeldReason == "" {
			t.Fatalf("suppressed notification %q = {Held:%v HeldReason:%q}, want Held=true with explicit reason", suppressed, rec.Held, rec.HeldReason)
		}
	}
	for _, rang := range []string{"New mail", "Build ready", "Production outage"} {
		rec, ok := byTitle[rang]
		if !ok {
			t.Fatalf("missing ringing notification %q in GET /api/v1/assistant/notifications", rang)
		}
		if rec.Held {
			t.Fatalf("ringing notification %q unexpectedly marked Held=true (%q)", rang, rec.HeldReason)
		}
	}

	// 7. Turn push grading ON: existing push grading behavior must remain unchanged!
	// Main chat without push_level pushes (as P0); non-main without push_level is held with ln_p1_held.
	if err := h.push.setPushGrading(ctx, true); err != nil {
		t.Fatal(err)
	}
	res = callNotify("main-conv", map[string]any{"title": "Main grading on", "body": "Main notice with grading on."})
	if res.IsError {
		t.Fatalf("main notify_user with grading on failed: %+v", res)
	}
	if *attempts != 4 {
		t.Fatalf("main notify_user with push grading on did not push as before: attempts=%d, want 4", *attempts)
	}
	res = callNotify("side-conv", map[string]any{"title": "Side grading on", "body": "Side notice with grading on."})
	if res.IsError {
		t.Fatalf("side notify_user with grading on failed: %+v", res)
	}
	if *attempts != 4 {
		t.Fatalf("side notify_user with push grading on should be held: attempts=%d, want 4", *attempts)
	}
	notifsAfter := readAssistantNotifications(t, svc)
	var foundSide *assistantwire.NotificationRecord
	for i := range notifsAfter {
		if notifsAfter[i].Title == "Side grading on" {
			foundSide = &notifsAfter[i]
			break
		}
	}
	if foundSide == nil || !foundSide.Held || foundSide.HeldReason != interceptReasonP1 {
		t.Fatalf("side notify_user with push grading on = %+v, want Held=true HeldReason=%q", foundSide, interceptReasonP1)
	}
}
