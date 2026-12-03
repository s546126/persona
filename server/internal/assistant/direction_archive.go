package assistant

import (
	"context"
	"slices"

	"github.com/nwverse/persona/server/internal/i18n"
)

// Only the manager's archive and deletion records establish that a conversation ended.
// A direction may have no conversation at all, or its computer may be offline with an empty inventory.
func (s *Service) inactiveDirectionLeaders(ctx context.Context, leaders []string) ([]string, error) {
	if len(leaders) == 0 {
		return nil, nil
	}
	deleted, err := s.deletedConversationsSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	archived, err := s.archiveSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	gone := map[string][]string{}
	for _, row := range deleted {
		if !row.Hidden && slices.Contains(leaders, row.ID) {
			gone[row.ID] = append(gone[row.ID], row.Machine)
		}
	}
	var inactive []string
	for _, id := range leaders {
		if archived[id] == nil && len(gone[id]) == 0 {
			continue
		}
		d, _, loaded := s.directionSnapshot(ctx, id)
		if !loaded {
			return nil, errDirectionUnavailable
		}
		if d.Outside != nil {
			continue
		}
		// Archives are keyed by conversation ID; deletion tombstones also name a computer.
		host := d.MachineID
		if archived[id] == nil && host == "" {
			cfg := s.settings(ctx)
			// A computer-specific tombstone cannot evict a member with no recorded host.
			if slices.Contains(cfg.Leaders, id) {
				continue
			}
			// A new pin needs a verifiable target, including when deletion raced admission.
			_, host, _ = s.leaderCandidateSession(ctx, cfg, id)
			if host == "" {
				inactive = append(inactive, id)
				continue
			}
		}
		if archived[id] != nil || slices.ContainsFunc(gone[id], func(machine string) bool {
			return s.sameMachine(machine, host)
		}) {
			inactive = append(inactive, id)
		}
	}
	return inactive, nil
}

// The caller holds the settings write lock. Recheck there so a pin or approval checked before an archive cannot undo it.
func (s *Service) checkDirectionsAvailable(ctx context.Context, ids []string) error {
	inactive, err := s.inactiveDirectionLeaders(ctx, ids)
	if err != nil {
		return err
	}
	if len(inactive) != 0 {
		return i18n.Err("assistant-conversations.inactive_direction")
	}
	return nil
}

// Older managers archived conversations without ending their directions. Recheck membership and evidence under
// the same lock used by archive, restore and pin. A restored, explicitly re-pinned chat keeps its new direction.
func (s *Service) repairDirectionLeaders(ctx context.Context) error {
	inactive, err := s.inactiveDirectionLeaders(ctx, s.settings(ctx).Leaders)
	if err != nil || len(inactive) == 0 {
		return err
	}
	_, err = s.updateSettings(ctx, func(v *Settings) error {
		var err error
		inactive, err = s.inactiveDirectionLeaders(ctx, v.Leaders)
		if err != nil || len(inactive) == 0 {
			return err
		}
		before := v.Leaders
		v.Leaders = slices.DeleteFunc(slices.Clone(before), func(id string) bool { return slices.Contains(inactive, id) })
		s.directionRolesChanged(ctx, before, v.Leaders)
		return nil
	})
	if err != nil || len(inactive) == 0 {
		return err
	}
	for _, id := range inactive {
		s.finishEndedDirection(context.WithoutCancel(ctx), id)
	}
	s.settingsChanged(ctx)
	return nil
}

// Until the first reconciliation after an upgrade, public snapshots can already omit confirmed inactive members.
// Unreadable evidence keeps the last known membership.
func (s *Service) listedDirectionLeaders(ctx context.Context, ids []string) []string {
	inactive, _ := s.inactiveDirectionLeaders(ctx, ids)
	if len(inactive) == 0 {
		return ids
	}
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(inactive, id) })
}
