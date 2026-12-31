package cloudkeep

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

const (
	// Key is the manager's settings row with every computer's record.
	Key = "machine_cloud_keep"
	// Actor is the audit's actor of what the loop does by itself.
	Actor = "keep_online"
	// Page is where the owner sees and changes it.
	Page = "/cloud"

	every = time.Minute
)

// Store is where the records are kept.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// ErrRefused and ErrLost are how Host.Act fails when asking again would get the same answer, and when what was asked may
// have been done all the same.
var (
	ErrRefused = errors.New("the provider refused")
	ErrLost    = errors.New("the provider's answer was lost")
)

// Keeper keeps computers online: every minute it looks at each one its owner switched on, decides by the rules, writes
// the decision down and only then acts. Its records outlive the manager.
type Keeper struct {
	host       Host
	recoveries *Recoveries

	mu sync.Mutex // the row's read-modify-write
}

// NewKeeper keeps nothing until Run or Round.
func NewKeeper(host Host, recoveries *Recoveries) *Keeper {
	return &Keeper{host: host, recoveries: recoveries}
}

type row struct {
	Keeps []keep `json:"keeps"`
}

// of reports whether k was switched on for the server b names.
func (r *Keeper) of(k keep, b wire.CloudBinding) bool {
	return k.Machine == b.MachineID && r.host.Canonical(k.Extension) == r.host.Canonical(b.Extension) && k.Provider == b.Provider &&
		k.Account == b.Account && k.Instance == b.Instance
}

// bindingOf is the link k was switched on for, false once the computer is linked to another server or to none.
func (r *Keeper) bindingOf(k keep, bindings []wire.CloudBinding) (wire.CloudBinding, bool) {
	i := slices.IndexFunc(bindings, func(b wire.CloudBinding) bool { return r.of(k, b) })
	if i < 0 {
		return wire.CloudBinding{}, false
	}
	return bindings[i], true
}

// edit reads the records, drops those whose link is gone, lets change edit the rest and writes them back when that
// changed anything.
func (r *Keeper) edit(ctx context.Context, store Store, bindings []wire.CloudBinding, change func(*row)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	var all row
	if _, err := store.Setting(ctx, Key, &all); err != nil {
		return err
	}
	before := slices.Clone(all.Keeps)
	all.Keeps = slices.DeleteFunc(all.Keeps, func(k keep) bool { _, ok := r.bindingOf(k, bindings); return !ok })
	change(&all)
	if len(before) == len(all.Keeps) && reflect.DeepEqual(before, all.Keeps) {
		return nil
	}
	return store.PutSetting(context.WithoutCancel(ctx), Key, all)
}

// List is every computer among bindings that was ever switched on, for the apps.
func (r *Keeper) List(ctx context.Context, store Store, bindings []wire.CloudBinding, lang i18n.Lang) ([]wire.CloudKeep, error) {
	out := []wire.CloudKeep{}
	r.mu.Lock()
	defer r.mu.Unlock()
	var all row
	if _, err := store.Setting(ctx, Key, &all); err != nil {
		return out, err
	}
	for _, k := range all.Keeps {
		if b, ok := r.bindingOf(k, bindings); ok {
			out = append(out, r.show(k, b, lang))
		}
	}
	return out, nil
}

// Set switches keeping b's computer online on, within the limits asked for (0 keeps the ones it has), or off. On is
// the owner's yes to those starts and restarts: the caller has made sure of it.
func (r *Keeper) Set(ctx context.Context, store Store, bindings []wire.CloudBinding, b wire.CloudBinding, in wire.CloudKeepRequest, lang i18n.Lang) (wire.CloudKeep, error) {
	now := time.Now().UTC()
	var out wire.CloudKeep
	err := r.edit(ctx, store, bindings, func(all *row) {
		i := slices.IndexFunc(all.Keeps, func(k keep) bool { return r.of(k, b) })
		if i < 0 {
			i = len(all.Keeps)
			all.Keeps = append(all.Keeps, keep{Machine: b.MachineID, Extension: b.Extension, Provider: b.Provider, Account: b.Account,
				Instance: b.Instance, PerHour: PerHour, PerDay: PerDay, Phase: wire.CloudKeepPhaseWatching, Since: now})
		}
		k := &all.Keeps[i]
		if in.On {
			hour := cmp.Or(in.PerHour, k.PerHour)
			k.switchOn(now, hour, max(hour, cmp.Or(in.PerDay, k.PerDay)))
		} else {
			k.switchOff(now)
		}
		out = r.show(*k, b, lang)
	})
	return out, err
}

// ShutDown notes that a person shut b's server down in Persona: it is not started again behind their back.
func (r *Keeper) ShutDown(ctx context.Context, store Store, b wire.CloudBinding) {
	bindings, err := r.host.Bindings(ctx)
	if err == nil {
		err = r.edit(ctx, store, bindings, func(all *row) {
			if i := slices.IndexFunc(all.Keeps, func(k keep) bool { return r.of(k, b) }); i >= 0 {
				all.Keeps[i].shutDown(time.Now().UTC())
			}
		})
	}
	if err != nil {
		r.host.Logf("cloud: keep online: %v", err)
	}
}

// Run looks every minute until ctx ends, from the moment ready closes.
func (r *Keeper) Run(ctx context.Context, store Store, ready <-chan struct{}) {
	select {
	case <-ctx.Done():
		return
	case <-ready:
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.Round(ctx, store, time.Now().UTC())
		}
	}
}

// due is something to do for a computer once the records are written.
type due struct {
	k    keep
	b    wire.CloudBinding
	step step
}

// Round looks at every kept computer once. A computer that is online asks its provider nothing, and a provider hears
// of at most one start or restart a round.
func (r *Keeper) Round(ctx context.Context, store Store, now time.Time) {
	if r.host.Idle() {
		return
	}
	bindings, err := r.host.Bindings(ctx)
	if err != nil || len(bindings) == 0 {
		return
	}
	var all row
	if _, err := store.Setting(ctx, Key, &all); err != nil {
		r.host.Logf("cloud: keep online: %v", err)
		return
	}
	seen := r.look(ctx, all.Keeps, bindings)
	if len(seen) == 0 {
		return
	}
	var acts []due
	var notes []assistantwire.Notification
	err = r.edit(ctx, store, bindings, func(all *row) {
		acts, notes = r.decide(all, bindings, seen, now)
	})
	if err != nil { // not written down, so not done
		r.host.Logf("cloud: keep online: %v", err)
		return
	}
	for _, n := range notes {
		r.host.Tell(ctx, n)
	}
	for _, d := range acts {
		r.act(ctx, store, bindings, d, now)
	}
}

// look reads every computer that is switched on, the offline ones' providers side by side.
func (r *Keeper) look(ctx context.Context, keeps []keep, bindings []wire.CloudBinding) map[wire.CloudMachineID]Seen {
	var mu sync.Mutex
	var wg sync.WaitGroup
	seen := map[wire.CloudMachineID]Seen{}
	for _, k := range keeps {
		b, ok := r.bindingOf(k, bindings)
		if !ok || !k.On {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := Seen{online: r.host.Online(k.Machine)}
			if !s.online {
				s = r.host.Look(ctx, r.host.Lang(), b)
				s.following = going(r.recoveries.Of(k.Machine))
			}
			mu.Lock()
			defer mu.Unlock()
			seen[k.Machine] = s
		}()
	}
	wg.Wait()
	return seen
}

// decide asks the rules about every computer seen, and says what to do and whom to tell.
func (r *Keeper) decide(all *row, bindings []wire.CloudBinding, seen map[wire.CloudMachineID]Seen, now time.Time) (acts []due, notes []assistantwire.Notification) {
	kept, down, wrote := map[string]int{}, map[string]int{}, map[string]bool{}
	for i := range all.Keeps {
		k := &all.Keeps[i]
		if s, ok := seen[k.Machine]; ok && k.On {
			ext := r.host.Canonical(k.Extension)
			kept[ext]++
			if k.trouble(s) {
				down[ext]++
			}
		}
	}
	for i := range all.Keeps {
		k := &all.Keeps[i]
		s, ok := seen[k.Machine]
		if !ok || !k.On {
			continue
		}
		ext := r.host.Canonical(k.Extension)
		s.outage = outage(kept[ext], down[ext])
		before := *k
		do := k.next(now, s)
		if do.action != "" {
			if wrote[ext] {
				*k = before // its turn comes next round
				continue
			}
			wrote[ext] = true
		}
		b, _ := r.bindingOf(*k, bindings)
		if do != (step{}) {
			acts = append(acts, due{*k, b, do})
		}
		if k.tell(now) {
			lang, about := r.host.Lang(), "cloud_keep:"+string(k.Machine)
			notes = append(notes, assistantwire.Notification{Kind: assistantwire.NotifyPush, Level: assistantwire.LevelP1, Link: Page,
				ID: about + ":" + strconv.FormatInt(k.Since.Unix(), 10), RelatedKey: about, Subtitle: providerName(b),
				Title: i18n.T(lang, Words+"keep_push_title", i18n.Args{"machine": r.host.Name(k.Machine)}), Body: r.text(*k, b, lang)})
		}
	}
	return acts, notes
}

// act does one step, and notes a start or restart that did not go through unless the record changed meanwhile.
func (r *Keeper) act(ctx context.Context, store Store, bindings []wire.CloudBinding, d due, now time.Time) {
	if d.step.reconnect {
		r.host.Reconnect(d.b.MachineID)
		return
	}
	failure := r.host.Act(ctx, d.b, d.step.action)
	if failure == nil {
		return
	}
	err := r.edit(ctx, store, bindings, func(all *row) {
		i := slices.IndexFunc(all.Keeps, func(k keep) bool { return r.of(k, d.b) && k.On && k.LastAt.Equal(d.k.LastAt) })
		switch {
		case i < 0:
		case errors.Is(failure, ErrRefused):
			all.Keeps[i].refused(now)
		default:
			all.Keeps[i].failed(now, errors.Is(failure, ErrLost))
		}
	})
	if err != nil {
		r.host.Logf("cloud: keep online: %v", err)
	}
}

func (r *Keeper) show(k keep, b wire.CloudBinding, lang i18n.Lang) wire.CloudKeep {
	out := k.view(time.Now().UTC())
	out.Text = wire.CloudMessage(r.text(k, b, lang))
	return out
}

// text is k's phase as one line.
func (r *Keeper) text(k keep, b wire.CloudBinding, lang i18n.Lang) string {
	key := "keep_" + string(k.Phase)
	switch {
	case !k.On:
		key = "keep_off"
	case k.Reason != "":
		key = "keep_stopped_" + string(k.Reason)
	case k.Phase == wire.CloudKeepPhaseActing && k.LastAction != "" && k.LastAt.After(k.DownSince):
		key = "keep_acting_" + string(k.LastAction)
	}
	return i18n.T(lang, Words+key, i18n.Args{"machine": r.host.Name(k.Machine), "name": providerName(b)})
}

// providerName is what b's provider was called when it was last read.
func providerName(b wire.CloudBinding) string { return cmp.Or(b.ProviderName, string(b.Provider)) }
