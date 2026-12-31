package cloudkeep

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

// fleet is a made-up manager, its computers and their provider, and the store: rows pass through JSON.
type fleet struct {
	t        *testing.T
	bindings []wire.CloudBinding
	power    map[wire.CloudMachineID]wire.CloudInstanceState
	online   map[wire.CloudMachineID]bool
	fails    error
	idle     bool
	rows     map[string][]byte
	writes   int
	acts     []string
	asked    []wire.CloudMachineID
	told     []assistantwire.Notification
}

func newFleet(t *testing.T, ids ...wire.CloudMachineID) (*fleet, *Keeper) {
	f := &fleet{t: t, power: map[wire.CloudMachineID]wire.CloudInstanceState{}, online: map[wire.CloudMachineID]bool{}, rows: map[string][]byte{}}
	k := NewKeeper(f, NewRecoveries(f))
	for _, id := range ids {
		b := wire.CloudBinding{MachineID: id, Extension: "hosts", Provider: "main", Account: "a", Instance: wire.CloudInstanceID("i-" + id), ProviderName: "Example Hosts"}
		f.bindings = append(f.bindings, b)
		f.power[id], f.online[id] = powerOn, true
	}
	for _, b := range f.bindings {
		if _, err := k.Set(t.Context(), f, f.bindings, b, wire.CloudKeepRequest{On: true}, i18n.En); err != nil {
			t.Fatal(err)
		}
	}
	return f, k
}

func (f *fleet) Setting(_ context.Context, key string, out any) (bool, error) {
	raw, ok := f.rows[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, out)
}

func (f *fleet) PutSetting(_ context.Context, key string, v any) (err error) {
	f.writes++
	f.rows[key], err = json.Marshal(v)
	return err
}

func (f *fleet) Bindings(context.Context) ([]wire.CloudBinding, error) { return f.bindings, nil }
func (f *fleet) Canonical(extension string) string                     { return strings.TrimPrefix(extension, "old-") }
func (f *fleet) Online(mid wire.CloudMachineID) bool                   { return f.online[mid] }
func (f *fleet) Name(mid wire.CloudMachineID) string                   { return "Computer " + string(mid) }
func (f *fleet) Lang() i18n.Lang                                       { return i18n.En }
func (f *fleet) Idle() bool                                            { return f.idle }
func (f *fleet) Logf(string, ...any)                                   {}

func (f *fleet) Tell(_ context.Context, n assistantwire.Notification) { f.told = append(f.told, n) }

func (f *fleet) Reconnect(mid wire.CloudMachineID) bool {
	f.asked = append(f.asked, mid)
	return true
}

func (f *fleet) Look(_ context.Context, _ i18n.Lang, b wire.CloudBinding) Seen {
	return Answered(wire.CloudInstance{Account: b.Account, ID: b.Instance, State: f.power[b.MachineID],
		Actions: []wire.CloudActionKind{wire.CloudActionKindStart, wire.CloudActionKindReboot}})
}

func (f *fleet) Act(_ context.Context, b wire.CloudBinding, action wire.CloudActionKind) error {
	// The try is written down before it is made.
	if !strings.Contains(string(f.rows[Key]), `"last_action":"`+string(action)+`"`) {
		f.t.Errorf("%s of %s before its record", action, b.MachineID)
	}
	f.acts = append(f.acts, string(action)+" "+string(b.MachineID))
	if f.fails == nil {
		f.power[b.MachineID], f.online[b.MachineID] = powerOn, true
	}
	return f.fails
}

// rounds runs n rounds a minute apart from at, each by a keeper that knows only the store.
func (f *fleet) rounds(at time.Time, n int) time.Time {
	for range n {
		at = at.Add(time.Minute)
		NewKeeper(f, NewRecoveries(f)).Round(f.t.Context(), f, at)
	}
	return at
}

func (f *fleet) keeps(k *Keeper) map[wire.CloudMachineID]wire.CloudKeep {
	list, err := k.List(f.t.Context(), f, f.bindings, i18n.En)
	if err != nil {
		f.t.Fatal(err)
	}
	out := map[wire.CloudMachineID]wire.CloudKeep{}
	for _, it := range list {
		out[it.MachineID] = it
	}
	return out
}

func TestKeeperBringsBackAcrossRestarts(t *testing.T) {
	f, k := newFleet(t, "a", "b")
	at := f.rounds(time.Now().UTC(), 3)
	quiet := f.writes
	at = f.rounds(at, 10)
	if f.writes != quiet || len(f.acts) != 0 {
		t.Fatalf("%d writes and %v while all is well", f.writes-quiet, f.acts)
	}
	f.power["a"], f.online["a"] = powerTaken, false
	at = f.rounds(at, 2)
	if got := fmt.Sprint(f.acts); got != "[start a]" || !f.online["a"] {
		t.Fatalf("acts %s", got)
	}
	if it := f.keeps(k)["a"]; it.Phase != keepWatching || it.TriesDay != 1 || it.LastAction != wire.CloudActionKindStart || it.PerHour != PerHour || it.PerDay != PerDay ||
		it.Text != "Persona is keeping Computer a online." {
		t.Fatalf("a is %+v", it)
	}
	f.idle, f.online["b"], f.power["b"] = true, false, powerTaken
	f.rounds(at, 60)
	if len(f.acts) != 1 {
		t.Fatalf("acted while idle: %v", f.acts)
	}
}

// Two of one provider's computers down at once: one start a round. Three of three: a hold first.
func TestKeeperOneStartAProviderAndRound(t *testing.T) {
	f, _ := newFleet(t, "a", "b")
	f.power["a"], f.online["a"], f.power["b"], f.online["b"] = powerTaken, false, powerTaken, false
	at := f.rounds(time.Now().UTC(), 1)
	if len(f.acts) != 1 {
		t.Fatalf("first round %v", f.acts)
	}
	f.rounds(at, 1)
	if fmt.Sprint(f.acts) != "[start a start b]" {
		t.Fatalf("second round %v", f.acts)
	}

	f, k := newFleet(t, "a", "b", "c")
	for id := range f.power {
		f.power[id], f.online[id] = powerOff, false
	}
	at = f.rounds(time.Now().UTC(), 20)
	if it := f.keeps(k)["b"]; len(f.acts) != 0 || it.Phase != wire.CloudKeepPhasePaused || it.Text == "" {
		t.Fatalf("during an outage: %v, %+v", f.acts, it)
	}
	f.rounds(at, 20)
	if len(f.acts) != 3 {
		t.Fatalf("after the hold %v", f.acts)
	}
}

func TestKeeperFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		acts   int // in the first ten minutes
		phase  wire.CloudKeepPhase
		reason wire.CloudKeepReason
		told   int
	}{
		"refused":  {ErrRefused, 1, keepStopped, wire.CloudKeepReasonRefused, 1},
		"lost":     {ErrLost, 2, keepWaiting, "", 0},
		"no room":  {errors.New("no capacity"), 3, keepWaiting, "", 0},
		"answered": {nil, 1, keepWatching, "", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, k := newFleet(t, "a")
			f.power["a"], f.online["a"], f.fails = powerOff, false, tc.err
			f.rounds(time.Now().UTC(), 10)
			if it := f.keeps(k)["a"]; len(f.acts) != tc.acts || it.Phase != tc.phase || it.Reason != tc.reason || len(f.told) != tc.told {
				t.Fatalf("%v, %+v, told %+v", f.acts, it, f.told)
			}
			for _, n := range f.told {
				if n.Title != "Computer a needs you" || n.Body != "Example Hosts refused to start or restart the server." || n.Subtitle != "Example Hosts" ||
					!assistantwire.PushLinkOK(n.Link) || n.ID == "" || n.RelatedKey == "" {
					t.Errorf("notification %+v", n)
				}
			}
		})
	}
}

func TestKeeperFollowsTheLink(t *testing.T) {
	f, k := newFleet(t, "a", "b")
	f.bindings[0].Extension = "old-hosts" // renamed since: still the same server
	if len(f.keeps(k)) != 2 {
		t.Fatalf("keeps %v", f.keeps(k))
	}
	k.ShutDown(t.Context(), f, f.bindings[1])
	if it := f.keeps(k)["b"]; it.Phase != keepStopped || it.Reason != wire.CloudKeepReasonShutDown {
		t.Fatalf("after a shutdown %+v", it)
	}
	f.bindings[0].Instance = "i-other" // linked to another server: not what the owner agreed to
	f.power["a"], f.online["a"] = powerOff, false
	f.rounds(time.Now().UTC(), 5)
	if len(f.acts) != 0 || len(f.keeps(k)) != 1 || strings.Contains(string(f.rows[Key]), `"i-a"`) {
		t.Fatalf("acts %v, keeps %v, row %s", f.acts, f.keeps(k), f.rows[Key])
	}
	// Limits stay through off and on; a day's is never under an hour's.
	b := f.bindings[1]
	for _, in := range []wire.CloudKeepRequest{{On: true, PerHour: 5, PerDay: 2}, {On: false}, {On: true}} {
		it, err := k.Set(t.Context(), f, f.bindings, b, in, i18n.En)
		if err != nil || it.On != in.On || it.PerHour != 5 || it.PerDay != 5 || it.Phase != keepWatching {
			t.Fatalf("%+v: %+v %v", in, it, err)
		}
	}
}

// Every phase and reason has its words in every language.
func TestKeeperWords(t *testing.T) {
	_, k := newFleet(t)
	b := wire.CloudBinding{Provider: "main", ProviderName: "Example Hosts"}
	for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans, i18n.Ja} {
		for _, p := range wire.CloudKeepPhases {
			for _, r := range append([]wire.CloudKeepReason{""}, wire.CloudKeepReasons...) {
				if (p == keepStopped) != (r != "") {
					continue
				}
				if text := k.text(keep{On: true, Phase: p, Reason: r}, b, lang); text == "" || strings.Contains(text, "keep_") || strings.Contains(text, "{") {
					t.Errorf("%s %s %s: %q", lang, p, r, text)
				}
			}
		}
	}
}
