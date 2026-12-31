package cloudkeep

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

var keepT0 = time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)

// keepWorld is a made-up provider and computer: power and online change only through what the rules ask for and what a
// test does to it.
type keepWorld struct {
	t        *testing.T
	k        keep
	now      time.Time
	power    wire.CloudInstanceState
	online   bool
	unread   bool
	noReboot bool
	outage   bool
	// boots: a start brings the server and the computer up; heals: a restart does.
	boots, heals, connects bool
	did                    []wire.CloudActionKind
}

func newKeepWorld(t *testing.T, power wire.CloudInstanceState, online bool) *keepWorld {
	w := &keepWorld{t: t, now: keepT0, power: power, online: online, boots: true, heals: true}
	w.k.switchOn(keepT0, PerHour, PerDay)
	return w
}

// tick is one minute: the record goes through its stored form, as it does in the manager.
func (w *keepWorld) tick() step {
	w.t.Helper()
	w.now = w.now.Add(time.Minute)
	raw, err := json.Marshal(w.k)
	if err != nil {
		w.t.Fatal(err)
	}
	w.k = keep{}
	if err := json.Unmarshal(raw, &w.k); err != nil {
		w.t.Fatal(err)
	}
	inst := wire.CloudInstance{State: w.power, Actions: []wire.CloudActionKind{wire.CloudActionKindStart}}
	if !w.noReboot {
		inst.Actions = append(inst.Actions, wire.CloudActionKindReboot)
	}
	do := w.k.next(w.now, Seen{online: w.online, read: !w.unread, instance: inst, outage: w.outage})
	switch {
	case do.action == wire.CloudActionKindStart:
		if w.boots {
			w.power, w.online = wire.CloudInstanceStateRunning, true
		}
	case do.action == wire.CloudActionKindReboot:
		w.online = w.online || w.heals
	case do.reconnect:
		w.online = w.online || w.connects
	}
	if do.action != "" {
		w.did = append(w.did, do.action)
	}
	return do
}

func (w *keepWorld) run(d time.Duration) {
	for end := w.now.Add(d); w.now.Before(end); {
		w.tick()
	}
}

func (w *keepWorld) goesOff(power wire.CloudInstanceState) { w.power, w.online = power, false }

func (w *keepWorld) want(phase wire.CloudKeepPhase, reason wire.CloudKeepReason, writes int) {
	w.t.Helper()
	if w.k.Phase != phase || w.k.Reason != reason || len(w.did) != writes {
		w.t.Fatalf("%s %q after %d writes, want %s %q after %d\n%+v", w.k.Phase, w.k.Reason, len(w.did), phase, reason, writes, w.k)
	}
}

const (
	keepWatching = wire.CloudKeepPhaseWatching
	keepWaiting  = wire.CloudKeepPhaseWaiting
	keepUnknown  = wire.CloudKeepPhaseUnknown
	keepStopped  = wire.CloudKeepPhaseStopped
	powerOn      = wire.CloudInstanceStateRunning
	powerOff     = wire.CloudInstanceStateStopped
	powerTaken   = wire.CloudInstanceStatePreempted
)

func TestTakenBackComesBack(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	w.run(time.Hour)
	w.want(keepWatching, "", 0)
	w.goesOff(powerTaken)
	w.run(2 * time.Minute)
	w.want(keepWatching, "", 1)
	if !w.online {
		t.Fatal("still offline")
	}
}

// A free machine that must be started again every four hours is started every time, day after day.
func TestStartsAMachineThatEndsEveryFourHours(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	for range 18 { // three days
		w.run(4 * time.Hour)
		w.goesOff(powerOff)
		w.run(3 * time.Minute)
	}
	w.want(keepWatching, "", 18)
}

func TestUnknownPowerIsLeftAlone(t *testing.T) {
	for name, change := range map[string]func(*keepWorld){
		"says unknown": func(w *keepWorld) { w.goesOff(wire.CloudInstanceStateUnknown) },
		"no answer":    func(w *keepWorld) { w.goesOff(powerOff); w.unread = true },
	} {
		t.Run(name, func(t *testing.T) {
			w := newKeepWorld(t, powerOn, true)
			w.run(time.Hour)
			change(w)
			w.run(29 * time.Minute)
			w.want(keepUnknown, "", 0)
			if w.k.tell(w.now) {
				t.Fatal("told before half an hour")
			}
			w.run(5 * time.Hour)
			w.want(keepUnknown, "", 0)
			if !w.k.tell(w.now) || w.k.tell(w.now) {
				t.Fatal("want to be told exactly once")
			}
			w.unread, w.power = false, powerOff // readable again: it goes on by itself
			w.run(2 * time.Minute)
			w.want(keepWatching, "", 1)
		})
	}
}

func TestFlappingStops(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	w.run(time.Hour)
	for range 4 {
		w.goesOff(powerTaken)
		for i := 0; i < 90 && !w.online && w.k.Phase != keepStopped; i++ {
			w.tick()
		}
		if w.k.Phase == keepStopped {
			break
		}
		w.run(4 * time.Minute)
	}
	w.want(keepStopped, wire.CloudKeepReasonFlapping, 3)
	w.run(24 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonFlapping, 3)
}

func TestTurnedOffRightAfterOurStartAsks(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	w.run(time.Hour)
	w.goesOff(powerOff)
	w.run(15 * time.Minute)
	w.goesOff(powerOff)
	w.run(time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonTurnedOff, 1)
}

func TestLimits(t *testing.T) {
	w := newKeepWorld(t, powerOff, false)
	w.boots = false
	w.run(59 * time.Minute)
	w.want(keepWaiting, "", PerHour)
	if w.k.NextAt != w.k.Tries[0].Add(time.Hour) {
		t.Fatalf("next at %s, first try %s", w.k.NextAt, w.k.Tries[0])
	}
	w.run(12 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonLimit, PerDay)
	w.run(48 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonLimit, PerDay)
	w.k.switchOn(w.now, 1, 2) // a person agrees to more
	w.run(12 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonLimit, PerDay+2)
}

func TestRunningButOffline(t *testing.T) {
	t.Run("reconnects first", func(t *testing.T) {
		w := newKeepWorld(t, powerOn, false)
		w.connects = true
		w.run(5 * time.Minute)
		w.want(keepWatching, "", 0)
	})
	t.Run("one restart", func(t *testing.T) {
		w := newKeepWorld(t, powerOn, false)
		w.run(5 * time.Minute)
		w.want(keepWatching, "", 1)
	})
	t.Run("a restart that does not help", func(t *testing.T) {
		w := newKeepWorld(t, powerOn, false)
		w.heals = false
		w.run(time.Hour)
		w.want(keepStopped, wire.CloudKeepReasonUnreachable, 1)
	})
	t.Run("no graceful restart", func(t *testing.T) {
		w := newKeepWorld(t, powerOn, false)
		w.noReboot = true
		w.run(time.Hour)
		w.want(keepStopped, wire.CloudKeepReasonUnreachable, 0)
	})
}

func TestStuck(t *testing.T) {
	w := newKeepWorld(t, wire.CloudInstanceStateStarting, false)
	w.run(14 * time.Minute)
	w.want(wire.CloudKeepPhaseActing, "", 0)
	w.run(3 * time.Minute)
	w.want(keepStopped, wire.CloudKeepReasonStuck, 0)
}

func TestShutDownInPersonaStaysDown(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	w.run(time.Hour)
	w.k.shutDown(w.now)
	w.run(2 * time.Minute) // on its way down, the computer is still online
	w.want(keepStopped, wire.CloudKeepReasonShutDown, 0)
	w.goesOff(powerOff)
	w.run(24 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonShutDown, 0)
	if w.k.tell(w.now) {
		t.Fatal("told of what the user did")
	}
	w.power, w.online = powerOn, true // started again by a person
	w.run(time.Minute)
	w.want(keepWatching, "", 0)
}

func TestGoneAndUninstalled(t *testing.T) {
	for reason, s := range map[wire.CloudKeepReason]Seen{
		wire.CloudKeepReasonGone:         Missing(),
		wire.CloudKeepReasonNotInstalled: Uninstalled(),
	} {
		k := keep{}
		k.switchOn(keepT0, PerHour, PerDay)
		if do := k.next(keepT0, s); do != (step{}) || k.Phase != keepStopped || k.Reason != reason {
			t.Errorf("%s: %v %s %s", reason, do, k.Phase, k.Reason)
		}
	}
	w := newKeepWorld(t, wire.CloudInstanceStateTerminated, false)
	w.tick()
	w.want(keepStopped, wire.CloudKeepReasonGone, 0)
}

func TestOutageHoldsThenGoesOn(t *testing.T) {
	w := newKeepWorld(t, powerOff, false)
	w.outage = true
	w.run(29 * time.Minute)
	w.want(wire.CloudKeepPhasePaused, "", 0)
	w.run(5 * time.Minute)
	w.want(keepWatching, "", 1)
	for _, c := range []struct {
		kept, down int
		want       bool
	}{{1, 1, false}, {2, 2, false}, {3, 1, false}, {3, 2, true}, {6, 2, false}, {6, 3, true}} {
		if outage(c.kept, c.down) != c.want {
			t.Errorf("outage(%d, %d) is not %v", c.kept, c.down, c.want)
		}
	}
}

func TestLostAnswerWaitsForTheState(t *testing.T) {
	w := newKeepWorld(t, powerOff, false)
	w.boots = false
	w.tick()
	w.k.failed(w.now, true)
	w.run(6 * time.Minute)
	w.want(keepWaiting, "", 1)
	w.power, w.online = powerOn, true // the lost start had worked
	w.run(time.Hour)
	w.want(keepWatching, "", 1)
}

func TestRefusedAndOff(t *testing.T) {
	w := newKeepWorld(t, powerOff, false)
	w.boots = false
	w.tick()
	w.k.refused(w.now)
	w.run(24 * time.Hour)
	w.want(keepStopped, wire.CloudKeepReasonRefused, 1)
	w.k.switchOff(w.now)
	w.run(24 * time.Hour)
	w.want(keepWatching, "", 1)
}

func TestStableRunForgetsFailures(t *testing.T) {
	w := newKeepWorld(t, powerOn, true)
	w.goesOff(powerTaken)
	w.run(5 * time.Minute)
	if w.k.Step != 1 {
		t.Fatalf("step %d", w.k.Step)
	}
	w.run(31 * time.Minute)
	if w.k.Step != 0 || w.k.ShortRuns != 0 || w.k.Started {
		t.Fatalf("not forgotten: %+v", w.k)
	}
	if got := w.k.view(w.now); got.TriesHour != 1 || got.TriesDay != 1 || got.LastAction != wire.CloudActionKindStart {
		t.Fatalf("wire %+v", got)
	}
}
