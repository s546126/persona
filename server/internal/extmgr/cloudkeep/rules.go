package cloudkeep

// Keep online, the rules (docs/design/machine-cloud-ops.md "Keep online"): what keeping a rented computer online asks
// for next, and its limits, from what was seen and the time alone. The Keeper (keep.go) reads, asks next, writes the
// answer down, and only then acts.

import (
	"slices"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

const (
	// PerHour and PerDay are the starts and restarts allowed when the user named no limit.
	PerHour = 3
	PerDay  = 8

	// steady is how long a computer must stay online before earlier failures are forgotten.
	steady = 30 * time.Minute
	// shortRun is a run too short to count as back; flaps of them in a row and Persona stops.
	shortRun = 10 * time.Minute
	flaps    = 3
	// reconnectFirst is how long a running server's computer is only asked to connect again before a restart, and
	// connectOnly how long it is for a server that takes no graceful restart.
	reconnectFirst = 2 * time.Minute
	connectOnly    = 10 * time.Minute
	// settle is what a start or a restart has to bring the computer back: 5 minutes to run and 2 to connect.
	settle = 7 * time.Minute
	// moving is the longest a server may be on its way.
	moving = 15 * time.Minute
	// unknownLong is when an unreadable server is worth telling the user.
	unknownLong = 30 * time.Minute
	// outageHold is how long everything waits when many of one provider's computers are down at once.
	outageHold = 30 * time.Minute
)

// backoff is the wait after the first, second, … try of one outage.
var backoff = []time.Duration{time.Minute, 2 * time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}

// keep is one computer's record, stored as it is. The binding it was switched on for is in it: a computer linked to
// another server since is not kept by this record.
type keep struct {
	Machine  wire.CloudMachineID  `json:"machine_id"`
	Provider wire.CloudProviderID `json:"provider"`
	Account  wire.CloudAccountID  `json:"account"`
	Instance wire.CloudInstanceID `json:"instance"`
	// Extension is the provider's extension as the binding names it.
	Extension string `json:"extension"`

	On      bool `json:"on"`
	PerHour int  `json:"per_hour"`
	PerDay  int  `json:"per_day"`

	Phase  wire.CloudKeepPhase  `json:"phase"`
	Reason wire.CloudKeepReason `json:"reason,omitempty"`
	Since  time.Time            `json:"since"`

	// Tries are the starts and restarts of the last day, Step how many this outage has had.
	Tries      []time.Time          `json:"tries,omitempty"`
	Step       int                  `json:"step,omitempty"`
	NextAt     time.Time            `json:"next_at,omitzero"`
	LastAction wire.CloudActionKind `json:"last_action,omitempty"`
	LastAt     time.Time            `json:"last_at,omitzero"`

	UpSince      time.Time `json:"up_since,omitzero"`
	DownSince    time.Time `json:"down_since,omitzero"`
	MovingSince  time.Time `json:"moving_since,omitzero"`
	UnknownSince time.Time `json:"unknown_since,omitzero"`
	PausedSince  time.Time `json:"paused_since,omitzero"`
	// Started: Persona's own start is what the server last came up from. Ran: it was seen running since.
	Started bool `json:"started,omitempty"`
	Ran     bool `json:"ran,omitempty"`
	// Restarted: this outage has had its one restart.
	Restarted bool `json:"restarted,omitempty"`
	ShortRuns int  `json:"short_runs,omitempty"`
	// Told: the user was told of the phase it is in.
	Told bool `json:"told,omitempty"`
}

// Seen is what was just read of a computer's server at its provider: Answered, Missing, Uninstalled, or the zero Seen
// for a provider that could not be asked or did not answer.
type Seen struct {
	read     bool
	instance wire.CloudInstance

	missing, uninstalled bool

	online    bool // the computer is connected: its provider was not asked
	following bool // an earlier start is still being followed up
	outage    bool // too many of the provider's kept computers are down at once
}

// Answered is a provider that said how the server is.
func Answered(inst wire.CloudInstance) Seen { return Seen{read: true, instance: inst} }

// Missing is a provider that has no such server.
func Missing() Seen { return Seen{missing: true} }

// Uninstalled is a provider whose extension is gone.
func Uninstalled() Seen { return Seen{uninstalled: true} }

// takes reports whether the server offers action now.
func (s Seen) takes(action wire.CloudActionKind) bool {
	return slices.Contains(s.instance.Actions, action)
}

// step is what to ask for now: a start or a restart of the server, or only that its computer connects again.
type step struct {
	action    wire.CloudActionKind // start or reboot; "" for none
	reconnect bool
}

// switchOn begins (or begins again) with nothing held against the computer: the person who switches it on agrees to its
// starts anew.
func (k *keep) switchOn(now time.Time, perHour, perDay int) {
	*k = keep{Machine: k.Machine, Extension: k.Extension, Provider: k.Provider, Account: k.Account, Instance: k.Instance,
		On: true, PerHour: perHour, PerDay: perDay, Phase: wire.CloudKeepPhaseWatching, Since: now}
}

// switchOff ends it. The limits stay for the next time.
func (k *keep) switchOff(now time.Time) {
	k.On = false
	k.enter(now, wire.CloudKeepPhaseWatching, "")
	k.NextAt = time.Time{}
}

// shutDown is a person shutting the server down in Persona: it stays down until it is started again. The computer is
// often still online for a moment, which is not it coming back.
func (k *keep) shutDown(now time.Time) {
	if !k.On {
		return
	}
	k.stop(now, wire.CloudKeepReasonShutDown)
	if k.UpSince.IsZero() && k.DownSince.IsZero() {
		k.UpSince = now
	}
}

// next takes what was seen and says what to do. A try is counted here, before it is made, so a manager that dies in
// between never makes more than the limits allow.
func (k *keep) next(now time.Time, s Seen) step {
	if !k.On {
		return step{}
	}
	k.forget(now)
	if s.online {
		k.up(now)
		return step{}
	}
	k.down(now)
	if k.Phase == wire.CloudKeepPhaseStopped {
		return step{}
	}
	switch {
	case s.uninstalled:
		return k.stop(now, wire.CloudKeepReasonNotInstalled)
	case s.missing, s.read && s.instance.State == wire.CloudInstanceStateTerminated:
		return k.stop(now, wire.CloudKeepReasonGone)
	case s.following:
		k.enter(now, wire.CloudKeepPhaseActing, "")
		return step{}
	case !s.read, s.instance.State == wire.CloudInstanceStateUnknown:
		if k.UnknownSince.IsZero() {
			k.UnknownSince = now
		}
		k.enter(now, wire.CloudKeepPhaseUnknown, "")
		return step{}
	}
	k.UnknownSince = time.Time{}
	if s.outage && (k.PausedSince.IsZero() || now.Sub(k.PausedSince) < outageHold) {
		if k.PausedSince.IsZero() {
			k.PausedSince = now
		}
		k.enter(now, wire.CloudKeepPhasePaused, "")
		return step{}
	}
	if !s.outage {
		k.PausedSince = time.Time{}
	}
	switch s.instance.State {
	case wire.CloudInstanceStateRunning:
		return k.running(now, s)
	case wire.CloudInstanceStateStopped, wire.CloudInstanceStatePreempted:
		return k.off(now, s)
	default: // starting, stopping, rebooting
		return k.wait(now)
	}
}

// running is a server that is on whose computer is not connected: connect again, then one graceful restart.
func (k *keep) running(now time.Time, s Seen) step {
	k.Ran, k.MovingSince = true, time.Time{}
	offline := now.Sub(k.DownSince)
	if offline < reconnectFirst || k.LastAt.After(k.DownSince) && now.Sub(k.LastAt) < settle {
		k.enter(now, wire.CloudKeepPhaseActing, "")
		return step{reconnect: true}
	}
	if k.ShortRuns >= flaps {
		return k.stop(now, wire.CloudKeepReasonFlapping)
	}
	if !s.takes(wire.CloudActionKindReboot) && offline < connectOnly {
		k.enter(now, wire.CloudKeepPhaseActing, "")
		return step{reconnect: true}
	}
	if !s.takes(wire.CloudActionKindReboot) || k.Restarted {
		return k.stop(now, wire.CloudKeepReasonUnreachable)
	}
	return k.try(now, wire.CloudActionKindReboot)
}

// off is a server that is shut down or was taken back.
func (k *keep) off(now time.Time, s Seen) step {
	if k.ShortRuns >= flaps {
		return k.stop(now, wire.CloudKeepReasonFlapping)
	}
	// Off again soon after Persona's own start, and not taken back by the vendor: someone may want it off.
	if s.instance.State == wire.CloudInstanceStateStopped && k.Started && k.Ran && now.Sub(k.LastAt) < steady {
		return k.stop(now, wire.CloudKeepReasonTurnedOff)
	}
	if !s.takes(wire.CloudActionKindStart) {
		return k.wait(now)
	}
	k.MovingSince = time.Time{}
	return k.try(now, wire.CloudActionKindStart)
}

// wait gives a server that is on its way, or takes no start yet, its time.
func (k *keep) wait(now time.Time) step {
	if k.MovingSince.IsZero() {
		k.MovingSince = now
	}
	if now.Sub(k.MovingSince) >= moving {
		return k.stop(now, wire.CloudKeepReasonStuck)
	}
	k.enter(now, wire.CloudKeepPhaseActing, "")
	return step{}
}

// try counts a start or a restart when the limits allow one now.
func (k *keep) try(now time.Time, action wire.CloudActionKind) step {
	if len(k.Tries) >= k.PerDay {
		return k.stop(now, wire.CloudKeepReasonLimit)
	}
	if hour := k.within(now, time.Hour); len(hour) >= k.PerHour {
		if free := hour[len(hour)-k.PerHour].Add(time.Hour); free.After(k.NextAt) {
			k.NextAt = free
		}
	}
	if now.Before(k.NextAt) {
		k.enter(now, wire.CloudKeepPhaseWaiting, "")
		return step{}
	}
	k.Tries = append(k.Tries, now)
	k.NextAt = now.Add(backoff[min(k.Step, len(backoff)-1)])
	k.Step++
	k.LastAction, k.LastAt = action, now
	if action == wire.CloudActionKindStart {
		k.Started, k.Ran = true, false
	} else {
		k.Restarted = true
	}
	k.enter(now, wire.CloudKeepPhaseActing, "")
	return step{action: action}
}

// refused is the provider saying no to the start or the restart: asking again would get the same answer.
func (k *keep) refused(now time.Time) { k.stop(now, wire.CloudKeepReasonRefused) }

// failed is a try that did not go through. lost: its answer never came, so it may have worked all the same, and the
// next one waits until the server's state has had time to show it.
func (k *keep) failed(now time.Time, lost bool) {
	if lost && k.NextAt.Before(now.Add(settle)) {
		k.NextAt = now.Add(settle)
	}
	k.enter(now, wire.CloudKeepPhaseWaiting, "")
}

// tell reports whether the user should hear of the phase now, once for each time it is entered: a stop they did not
// ask for, or a provider that has not answered for a while.
func (k *keep) tell(now time.Time) bool {
	due := k.Phase == wire.CloudKeepPhaseStopped && k.Reason != wire.CloudKeepReasonShutDown ||
		k.Phase == wire.CloudKeepPhaseUnknown && now.Sub(k.UnknownSince) >= unknownLong
	if !k.On || !due || k.Told {
		return false
	}
	k.Told = true
	return true
}

// trouble reports whether the computer counts as down for its provider's outage: offline, and not because Persona
// stopped looking after it.
func (k *keep) trouble(s Seen) bool {
	return k.On && !s.online && k.Phase != wire.CloudKeepPhaseStopped
}

// outage reports whether down of kept computers of one provider look like the provider's own trouble: more than a
// third, once there are enough of them to tell.
func outage(kept, down int) bool { return kept >= flaps && down*3 > kept }

// view is the record as the apps get it, without its line of text.
func (k *keep) view(now time.Time) wire.CloudKeep {
	out := wire.CloudKeep{MachineID: k.Machine, On: k.On, PerHour: k.PerHour, PerDay: k.PerDay, Phase: k.Phase, Reason: k.Reason,
		TriesHour: len(k.within(now, time.Hour)), TriesDay: len(k.within(now, 24*time.Hour)), Since: k.Since,
		LastAction: k.LastAction, LastAt: k.LastAt}
	if k.Phase == wire.CloudKeepPhaseWaiting {
		out.NextAt = k.NextAt
	}
	return out
}

// up is a computer that is online.
func (k *keep) up(now time.Time) {
	if k.UpSince.IsZero() {
		k.UpSince = now
	}
	k.Ran = true
	k.DownSince, k.MovingSince, k.UnknownSince, k.PausedSince = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	stable := now.Sub(k.UpSince) >= steady
	if stable {
		k.Step, k.ShortRuns, k.Started, k.NextAt = 0, 0, false, time.Time{}
	}
	back := k.Reason == wire.CloudKeepReasonShutDown && k.UpSince.After(k.Since) || stable && now.Sub(k.Since) >= steady
	if k.Phase != wire.CloudKeepPhaseStopped || back {
		k.enter(now, wire.CloudKeepPhaseWatching, "")
	}
}

// down notes the moment a computer went offline and how long it had been online.
func (k *keep) down(now time.Time) {
	if !k.UpSince.IsZero() {
		if now.Sub(k.UpSince) < shortRun {
			k.ShortRuns++
		} else {
			k.ShortRuns = 0
		}
		k.UpSince, k.DownSince, k.Restarted = time.Time{}, now, false
	}
	if k.DownSince.IsZero() {
		k.DownSince = now
	}
}

func (k *keep) stop(now time.Time, reason wire.CloudKeepReason) step {
	k.enter(now, wire.CloudKeepPhaseStopped, reason)
	k.NextAt = time.Time{}
	return step{}
}

func (k *keep) enter(now time.Time, phase wire.CloudKeepPhase, reason wire.CloudKeepReason) {
	if k.Phase == phase && k.Reason == reason {
		return
	}
	k.Phase, k.Reason, k.Since, k.Told = phase, reason, now, false
}

// within are the tries of the last d.
func (k *keep) within(now time.Time, d time.Duration) []time.Time {
	i := slices.IndexFunc(k.Tries, func(t time.Time) bool { return now.Sub(t) < d })
	if i < 0 {
		return nil
	}
	return k.Tries[i:]
}

func (k *keep) forget(now time.Time) { k.Tries = slices.Clone(k.within(now, 24*time.Hour)) }
