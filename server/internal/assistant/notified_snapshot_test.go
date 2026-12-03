package assistant

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

var notifiedNow = time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)

func notifiedRec(id string, ago time.Duration, mod func(*assistantwire.NotificationRecord)) assistantwire.NotificationRecord {
	r := assistantwire.NotificationRecord{ID: assistantwire.NotificationID(id), Kind: assistantwire.NotificationKindNotifyUser,
		Title: "Build finished", Body: "SECRET-BODY the full text of the message", At: notifiedNow.Add(-ago), PushLevel: assistantwire.LevelP1}
	if mod != nil {
		mod(&r)
	}
	return r
}

// The filters: what the owner was sent in the main space, inside the window, as a title only.
func TestNotifiedForSnapshotFilters(t *testing.T) {
	items := []assistantwire.NotificationRecord{
		notifiedRec("keep", time.Hour, nil),
		notifiedRec("old", notifiedSnapshotWindow+time.Minute, nil),
		notifiedRec("future", -time.Minute, nil),
		notifiedRec("space", time.Hour, func(r *assistantwire.NotificationRecord) { r.Space = "health"; r.Title = "Blood test result" }),
		notifiedRec("failed", time.Hour, func(r *assistantwire.NotificationRecord) { r.DeliveryFailed = true; r.Title = "Never arrived" }),
		notifiedRec("notitle", time.Hour, func(r *assistantwire.NotificationRecord) { r.Title = "  " }),
		notifiedRec("kind", time.Hour, func(r *assistantwire.NotificationRecord) { r.Kind = "from_a_newer_peer"; r.Title = "Unknown kind" }),
		notifiedRec("routine", 2*time.Hour, func(r *assistantwire.NotificationRecord) {
			r.Kind = assistantwire.NotificationKindRoutinePush
			r.Title = "Morning brief"
		}),
		notifiedRec("held", 30*time.Minute, func(r *assistantwire.NotificationRecord) {
			r.Held, r.HeldReason, r.PushLevel, r.Title = true, "secret-reason", assistantwire.LevelP0, "Disk\nalmost   full"
		}),
		notifiedRec("nolevel", 90*time.Minute, func(r *assistantwire.NotificationRecord) { r.PushLevel = "bogus"; r.Title = "No level" }),
	}
	got, total := notifiedForSnapshot(items, notifiedNow, time.UTC)
	if total != 4 {
		t.Fatalf("total = %d, want 4 (keep, routine, held, nolevel): %+v", total, got)
	}
	var titles []string
	for _, n := range got {
		titles = append(titles, n.Title)
	}
	if want := "Morning brief|No level|Build finished|Disk almost full"; strings.Join(titles, "|") != want {
		t.Fatalf("titles = %q, want %q (oldest first, one line each)", strings.Join(titles, "|"), want)
	}
	if got[1].Level != "" || got[3].Level != assistantwire.LevelP0 || !got[3].Held || got[2].Held {
		t.Fatalf("levels and held marks wrong: %+v", got)
	}
	text := prompts.RenderSnapshot(prompts.Snapshot{Now: notifiedNow, Zone: "UTC", Notified: got, NotifiedTotal: total})
	for _, leak := range []string{"SECRET-BODY", "secret-reason", "Blood test", "Never arrived", "Unknown kind"} {
		if strings.Contains(text, leak) {
			t.Errorf("the snapshot carries %q:\n%s", leak, text)
		}
	}
	if !strings.Contains(text, "- 最近通知过用户的") || !strings.Contains(text, "12-03 11:30 P0「Disk almost full」（静音没响）") {
		t.Errorf("section missing or wrong:\n%s", text)
	}
}

func TestNotifiedForSnapshotIsBounded(t *testing.T) {
	var items []assistantwire.NotificationRecord
	for i := range 9 {
		i := i
		items = append(items, notifiedRec("n", time.Duration(9-i)*time.Minute, func(r *assistantwire.NotificationRecord) {
			r.Title = strings.Repeat("长", 100) + string(rune('a'+i))
		}))
	}
	got, total := notifiedForSnapshot(items, notifiedNow, time.UTC)
	if total != 9 || len(got) != notifiedSnapshotMax {
		t.Fatalf("total %d, listed %d, want 9 and %d", total, len(got), notifiedSnapshotMax)
	}
	for _, n := range got {
		if r := []rune(n.Title); len(r) > notifiedSnapshotTitle {
			t.Errorf("title has %d characters, limit %d", len(r), notifiedSnapshotTitle)
		}
	}
	if !got[len(got)-1].At.After(got[0].At) {
		t.Errorf("not oldest first: %+v", got)
	}
	text := prompts.RenderSnapshot(prompts.Snapshot{Now: notifiedNow, Zone: "UTC", Notified: got, NotifiedTotal: total})
	if !strings.Contains(text, "等 9 条") {
		t.Errorf("the total is not said:\n%s", text)
	}
}

// Read live: a notification recorded after the cached snapshot was taken is in the next message's snapshot.
func TestSnapshotNotifiedReadsTheBook(t *testing.T) {
	s := newTestService(t, newFakeHub())
	ctx := context.Background()
	if got, total := s.snapshotNotified(ctx, time.Now()); len(got) != 0 || total != 0 {
		t.Fatalf("empty book listed %+v", got)
	}
	s.recordNotification(ctx, notificationEntry{id: "ntf_a", pushLevel: assistantwire.LevelP1, kind: assistantwire.NotificationKindNotifyUser,
		title: "Report is ready", body: "SECRET-BODY", machineID: "mac", sessionID: "s1"})
	s.recordNotification(ctx, notificationEntry{id: "ntf_b", pushLevel: assistantwire.LevelP1, kind: assistantwire.NotificationKindNotifyUser,
		title: "Said in a space", body: "x", machineID: "mac", sessionID: "s2", space: "health"})
	got, total := s.snapshotNotified(ctx, time.Now())
	if total != 1 || len(got) != 1 || got[0].Title != "Report is ready" || got[0].Level != assistantwire.LevelP1 {
		t.Fatalf("snapshotNotified = %+v (%d), want the main-space notification only", got, total)
	}
}

// The recently notified line is the first thing left out over the budget, and nothing waiting for the owner goes
// before it.
func TestFitSnapshotLeavesRecentlyNotifiedOutFirst(t *testing.T) {
	var first prompts.SnapshotOmit
	snapshotOmits[0](&first)
	if !first.Notified || first != (prompts.SnapshotOmit{Notified: true}) {
		t.Fatalf("the first omission = %+v, want Notified alone", first)
	}
	notified := []prompts.SnapshotNotified{{At: notifiedNow, Level: "P1", Title: strings.Repeat("a", 60)}, {At: notifiedNow, Level: "P0", Title: strings.Repeat("b", 60)}}
	s := prompts.Snapshot{Now: notifiedNow, Zone: "UTC",
		Needs: []prompts.SnapshotAgent{{Label: "等你批准发布", Machine: "build-1", Session: "need-1", Line: "可以合并吗"}},
		KB:    "知识库条目\n"}
	without := runes(prompts.RenderSnapshot(s))
	s.KB = strings.Repeat("知", snapshotBudget-without-80) + "\n" // just under the budget without the line, over with it
	if n := runes(prompts.RenderSnapshot(s)); n > snapshotBudget {
		t.Fatalf("fixture is over the budget without the line (%d)", n)
	}
	s.Notified, s.NotifiedTotal = notified, 2
	if n := runes(prompts.RenderSnapshot(s)); n <= snapshotBudget {
		t.Fatalf("fixture has to be over the budget with the line (%d)", n)
	}
	got := fitSnapshot(s)
	if runes(got) > snapshotBudget {
		t.Fatalf("not fitted: %d characters", runes(got))
	}
	for _, want := range []string{"- 最近通知过用户的", "2 条，这份快照放不下，没列出来", "  - 需要你：", "可以合并吗", "- 知识库（kb_get 看详情）：", "知知知知"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "aaaa") || strings.Contains(got, "这份快照放不下，没列出来，要看用") {
		t.Errorf("the line was kept whole, or something else was left out first:\n%s", got)
	}
}
