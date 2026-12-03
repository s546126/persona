package assistant

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// The snapshot's "recently notified" section (#20904). Repeat notifications are held back only at delivery (the same
// related key interrupts at most once in 12 hours, push_decision), so the model itself did not know what it had just
// told the user and could send the same thing again in other words. The section lists the last few notifications from
// the durable log (notifications_log.go) so it can see them. It carries only what the owner already saw in their
// Notifications list, less: the title (clipped), the level and the time; never the body, never a held-back notice's
// reason, and nothing said in a space other than the main one (what is said there stays there, health.md).
const (
	notifiedSnapshotWindow = 12 * time.Hour // the delivery dedup window: older ones no longer suppress anything
	notifiedSnapshotMax    = 5
	notifiedSnapshotTitle  = 60 // runes of a title: enough to recognise the matter
)

// snapshotNotified is the notifications the snapshot lists at now (oldest first, at most notifiedSnapshotMax of the
// newest) and how many fell in the window. It reads the in-memory book on every message, not the cached snapshot's
// 45-second-old view: what was sent a moment ago is exactly what must not be sent again. nil when the log cannot be read.
func (s *Service) snapshotNotified(ctx context.Context, now time.Time) ([]prompts.SnapshotNotified, int) {
	s.notifs.mu.Lock()
	if err := s.loadNotificationsLocked(ctx); err != nil {
		s.notifs.mu.Unlock()
		return nil, 0
	}
	items := slices.Clone(s.notifs.items)
	s.notifs.mu.Unlock()
	loc := s.location(ctx)
	return notifiedForSnapshot(items, now, loc)
}

// notifiedForSnapshot applies the section's filters to the log's records: sent notifications of the main space inside
// the window, whose delivery did not fail (a failed push told nobody; the failure has its own follow-up).
func notifiedForSnapshot(items []assistantwire.NotificationRecord, now time.Time, loc *time.Location) ([]prompts.SnapshotNotified, int) {
	var all []prompts.SnapshotNotified
	for _, it := range items {
		if it.Space != "" || it.DeliveryFailed || it.At.IsZero() || it.At.After(now) || now.Sub(it.At) > notifiedSnapshotWindow {
			continue
		}
		if it.Kind != assistantwire.NotificationKindNotifyUser && it.Kind != assistantwire.NotificationKindRoutinePush {
			continue
		}
		title := clip(oneLine(strings.TrimSpace(it.Title)), notifiedSnapshotTitle-1) // clip adds an ellipsis: at most notifiedSnapshotTitle in all
		if title == "" {
			continue
		}
		level := it.PushLevel
		if level != assistantwire.LevelP0 && level != assistantwire.LevelP1 && level != assistantwire.LevelP2 {
			level = ""
		}
		all = append(all, prompts.SnapshotNotified{At: it.At.In(loc), Level: level, Title: title, Held: it.Held})
	}
	slices.SortStableFunc(all, func(a, b prompts.SnapshotNotified) int { return a.At.Compare(b.At) })
	total := len(all)
	if len(all) > notifiedSnapshotMax {
		all = all[len(all)-notifiedSnapshotMax:]
	}
	return all, total
}
