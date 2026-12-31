// Package cloudkeep brings rented computers back (docs/design/machine-cloud-ops.md "Start and reconnect", "Keep
// online"): it follows one start until its computer is connected again (Recoveries), and keeps the computers their
// owner asked for online within fixed limits (Keeper). The manager is its Host: it reads providers, acts through its
// own gate and audit, and connects computers.
//
//persona:layer application
package cloudkeep

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

// Words is the prefix of the messages here (hub-extension_cloud.json).
const Words = "hub-extension_cloud."

// Host is what the manager does for this package.
type Host interface {
	// Bindings are every computer's link to its server.
	Bindings(ctx context.Context) ([]wire.CloudBinding, error)
	// Canonical is an extension's id now, after renames.
	Canonical(extension string) string
	// Look reads b's server at its provider now.
	Look(ctx context.Context, lang i18n.Lang, b wire.CloudBinding) Seen
	// Act starts (following the start up) or restarts b's server, as the loop. ErrRefused: the provider said no.
	// ErrLost: no answer came. Any other error: it did not go through.
	Act(ctx context.Context, b wire.CloudBinding, action wire.CloudActionKind) error
	Online(mid wire.CloudMachineID) bool
	// Reconnect asks for the computer's node to be connected again; false when that cannot be done from here.
	Reconnect(mid wire.CloudMachineID) bool
	Name(mid wire.CloudMachineID) string
	Lang() i18n.Lang
	// Idle: nothing may be done now.
	Idle() bool
	// Tell pushes a notification to the owner.
	Tell(ctx context.Context, n assistantwire.Notification)
	Logf(format string, args ...any)
}

// Recoveries follow starts: once a start was accepted, the server is read until it runs, then its computer's node is
// connected again, as the computer's own Reconnect does, until it is online. They live in memory only
// (wire.CloudRecovery): a restart of the manager forgets them, and the server's state and Reconnect say the rest.
type Recoveries struct {
	host Host
	live atomic.Int64

	mu   sync.Mutex
	runs map[wire.CloudMachineID]*run
	pace pace
}

// pace is the longest each half of a recovery may take, and how often it reads, looks and asks again.
type pace struct{ start, reconnect, startPoll, onlinePoll, retry time.Duration }

// NewRecoveries has nothing to follow yet.
func NewRecoveries(host Host) *Recoveries {
	return &Recoveries{host: host, runs: map[wire.CloudMachineID]*run{},
		pace: pace{start: 5 * time.Minute, reconnect: 2 * time.Minute, startPoll: 5 * time.Second, onlinePoll: 2 * time.Second, retry: 20 * time.Second}}
}

// Within has the recoveries begun from now on wait at most start for the server and reconnect for the computer, looking
// every poll.
func (r *Recoveries) Within(start, reconnect, poll time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pace = pace{start: start, reconnect: reconnect, startPoll: poll, onlinePoll: poll, retry: 5 * poll}
}

// run is one computer's recovery and what it says now; a later one replaces it.
type run struct {
	rec    wire.CloudRecovery
	cancel context.CancelFunc
}

// Of is mid's recovery in progress or last ended, nil when there is none.
func (r *Recoveries) Of(mid wire.CloudMachineID) *wire.CloudRecovery {
	r.mu.Lock()
	defer r.mu.Unlock()
	if it := r.runs[mid]; it != nil {
		rec := it.rec
		return &rec
	}
	return nil
}

// Live is how many recoveries are being followed now.
func (r *Recoveries) Live() int64 { return r.live.Load() }

func going(rec *wire.CloudRecovery) bool {
	return rec != nil && (rec.Phase == wire.CloudRecoveryPhaseStarting || rec.Phase == wire.CloudRecoveryPhaseReconnecting)
}

// Forget drops mid's recovery (its binding changed) and stops one still going: it reads and reconnects nothing more.
func (r *Recoveries) Forget(mid wire.CloudMachineID) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if it := r.runs[mid]; it != nil {
		it.cancel()
	}
	delete(r.runs, mid)
}

// set records rec when it is still b's computer's run.
func (r *Recoveries) set(mid wire.CloudMachineID, it *run, rec wire.CloudRecovery) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs[mid] == it {
		it.rec = rec
	}
}

// Begin follows b's server up after a start, for as long as ctx lives. One already going is answered instead.
func (r *Recoveries) Begin(ctx context.Context, lang i18n.Lang, b wire.CloudBinding) wire.CloudRecovery {
	r.mu.Lock()
	defer r.mu.Unlock()
	if it := r.runs[b.MachineID]; it != nil {
		if going(&it.rec) {
			return it.rec
		}
		it.cancel() // ended already; its context goes with it
	}
	ctx, cancel := context.WithCancel(ctx)
	it := &run{rec: wire.CloudRecovery{Phase: wire.CloudRecoveryPhaseStarting, StartedAt: time.Now().UTC()}, cancel: cancel}
	r.runs[b.MachineID] = it
	pace := r.pace
	r.live.Add(1)
	go func(rec wire.CloudRecovery) {
		defer r.live.Add(-1)
		r.follow(ctx, lang, b, it, rec, pace)
	}(it.rec)
	return it.rec
}

// follow runs one recovery to done or failed. Forgetting it ends ctx, and what it says after that is kept nowhere.
func (r *Recoveries) follow(ctx context.Context, lang i18n.Lang, b wire.CloudBinding, it *run, rec wire.CloudRecovery, pace pace) {
	mid := b.MachineID
	fail := func(key string) {
		rec.Phase = wire.CloudRecoveryPhaseFailed
		rec.Error = wire.CloudMessage(i18n.T(lang, Words+key, i18n.Args{"machine": r.host.Name(mid)}))
		r.set(mid, it, rec)
		r.host.Logf("cloud: start-and-reconnect of %s failed", mid)
	}
	var inst wire.CloudInstance
	for deadline := time.Now().Add(pace.start); ; {
		if seen := r.host.Look(ctx, lang, b); seen.read {
			if inst = seen.instance; inst.State == wire.CloudInstanceStateRunning {
				break
			}
			if inst.State == wire.CloudInstanceStateTerminated {
				fail("recovery_gone")
				return
			}
		}
		if time.Now().After(deadline) {
			fail("recovery_start_timeout")
			return
		}
		if !sleep(ctx, pace.startPoll) {
			fail("recovery_stopped")
			return
		}
	}
	rec.Phase = wire.CloudRecoveryPhaseReconnecting
	rec.IpChanged = len(inst.PublicIps) > 0 && b.PublicIp != "" && inst.PublicIps[0] != b.PublicIp
	r.set(mid, it, rec)
	var asked time.Time
	for deadline := time.Now().Add(pace.reconnect); ; {
		if ctx.Err() != nil {
			fail("recovery_stopped")
			return
		}
		if r.host.Online(mid) {
			rec.Phase = wire.CloudRecoveryPhaseDone
			r.set(mid, it, rec)
			r.host.Logf("cloud: start-and-reconnect of %s done", mid)
			return
		}
		if time.Now().After(deadline) {
			fail("recovery_offline")
			return
		}
		if time.Since(asked) >= pace.retry {
			if !r.host.Reconnect(mid) {
				fail("recovery_no_reconnect")
				return
			}
			asked = time.Now()
		}
		if !sleep(ctx, pace.onlinePoll) {
			fail("recovery_stopped")
			return
		}
	}
}

// sleep waits d, false when ctx ended first.
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
