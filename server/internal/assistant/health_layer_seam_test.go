package assistant

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/healthhost"
)

// fakeHealthLayer is a deterministic healthhost.Layer double: it records the core's calls and returns canned results
// or failures, so the core's seams can be tested without a database or the compiled-in module. It runs in every build,
// persona_core_only included, where the real module is absent.
type fakeHealthLayer struct {
	items      []string
	itemsErr   error
	itemsCalls int
	recvErr    error
	received   []assistantwire.StrengthWorkout
	report     assistantwire.StrengthReportPrompt
	reportOK   bool
	reportErr  error
	reportIDs  []string
}

func (f *fakeHealthLayer) Items(context.Context) ([]string, error) {
	f.itemsCalls++
	return f.items, f.itemsErr
}

func (f *fakeHealthLayer) CardAction(context.Context, healthhost.CardAction) (healthhost.CardResult, error) {
	return healthhost.CardResult{}, nil
}

func (f *fakeHealthLayer) WorkoutReceived(_ context.Context, w assistantwire.StrengthWorkout) error {
	f.received = append(f.received, w)
	return f.recvErr
}

func (f *fakeHealthLayer) WorkoutReport(_ context.Context, id, _ string) (assistantwire.StrengthReportPrompt, bool, error) {
	f.reportIDs = append(f.reportIDs, id)
	return f.report, f.reportOK, f.reportErr
}

func (f *fakeHealthLayer) Routes(func(string, http.HandlerFunc)) {}

func (f *fakeHealthLayer) Tool(context.Context, healthhost.ToolCall) (string, error) { return "", nil }

func (f *fakeHealthLayer) ReminderLoop(context.Context) {}

var _ healthhost.Layer = (*fakeHealthLayer)(nil)

// Without a layer (the module built out or switched off) every core seam is a stable no-op: nothing dangles into the
// module, and the core's own health space, workout upload and stored report are unaffected.
func TestHealthLayerSeamAbsentNoops(t *testing.T) {
	s := newServiceOn(t, newFakeHub(), &memStore{})
	s.healthMod = nil
	ctx := context.Background()

	items, present, err := s.healthItems(ctx)
	if present || err != nil || items != nil {
		t.Fatalf("absent healthItems: items=%v present=%v err=%v", items, present, err)
	}
	if err := s.healthWorkoutReceived(ctx, assistantwire.StrengthWorkout{ID: "w"}); err != nil {
		t.Fatalf("absent healthWorkoutReceived rejected an upload: %v", err)
	}
	if _, ok, err := s.healthWorkoutReport(ctx, "w", "en"); ok || err != nil {
		t.Fatalf("absent healthWorkoutReport: ok=%v err=%v", ok, err)
	}
}

// With a layer the seams hand each call through, returning its items, recording its workout and its report prompt.
func TestHealthLayerSeamDelegates(t *testing.T) {
	s := newServiceOn(t, newFakeHub(), &memStore{})
	layer := &fakeHealthLayer{
		items:    []string{"water", "strength"},
		report:   assistantwire.StrengthReportPrompt{Prompt: "assembled", Start: time.Now()},
		reportOK: true,
	}
	s.healthMod = layer
	ctx := context.Background()

	items, present, err := s.healthItems(ctx)
	if !present || err != nil || !slices.Equal(items, layer.items) || layer.itemsCalls != 1 {
		t.Fatalf("present healthItems: items=%v present=%v err=%v calls=%d", items, present, err, layer.itemsCalls)
	}
	w := assistantwire.StrengthWorkout{ID: "w1"}
	if err := s.healthWorkoutReceived(ctx, w); err != nil || len(layer.received) != 1 || layer.received[0].ID != "w1" {
		t.Fatalf("healthWorkoutReceived delegation: err=%v received=%v", err, layer.received)
	}
	p, ok, err := s.healthWorkoutReport(ctx, "w1", "en")
	if !ok || err != nil || p.Prompt != "assembled" || len(layer.reportIDs) != 1 || layer.reportIDs[0] != "w1" {
		t.Fatalf("healthWorkoutReport delegation: p=%+v ok=%v err=%v ids=%v", p, ok, err, layer.reportIDs)
	}
}

// The module's failures are surfaced, never hidden as success: an Items error keeps every item flag off, and a report
// error leaves the workout task's stored report in place.
func TestHealthLayerSeamSurfacesErrors(t *testing.T) {
	s := newServiceOn(t, newFakeHub(), &memStore{})
	boom := errors.New("synthetic layer failure")
	s.healthMod = &fakeHealthLayer{itemsErr: boom, recvErr: boom, reportErr: boom}
	ctx := context.Background()

	if _, _, err := s.healthItems(ctx); !errors.Is(err, boom) {
		t.Fatalf("healthItems error = %v", err)
	}
	if err := s.healthWorkoutReceived(ctx, assistantwire.StrengthWorkout{}); !errors.Is(err, boom) {
		t.Fatalf("healthWorkoutReceived error = %v", err)
	}
	if _, ok, err := s.healthWorkoutReport(ctx, "w", "en"); ok || !errors.Is(err, boom) {
		t.Fatalf("healthWorkoutReport error = %v ok=%v", err, ok)
	}
}

// The health space's prompt advertises the module's tools only while a layer supplies items: without one it mentions
// neither health_intake nor health_strength, deterministically in every build.
func TestHealthClaudeMDItemFlagsFollowSeam(t *testing.T) {
	s := newServiceOn(t, healthHub(), &memStore{})
	ctx := context.Background()

	s.healthMod = nil
	if got := s.healthClaudeMD(ctx, "server"); strings.Contains(got, "`health_intake`") || strings.Contains(got, "`health_strength`") {
		t.Fatal("absent layer advertised a Health module tool in the health space prompt")
	}

	s.healthMod = &fakeHealthLayer{items: []string{"water", "strength"}}
	got := s.healthClaudeMD(ctx, "server")
	if !strings.Contains(got, "`health_intake`") || !strings.Contains(got, "`health_strength`") {
		t.Fatalf("present layer's tools missing from the health space prompt: %s", got)
	}

	s.healthMod = &fakeHealthLayer{itemsErr: errors.New("read failed")}
	if got := s.healthClaudeMD(ctx, "server"); strings.Contains(got, "`health_intake`") || strings.Contains(got, "`health_strength`") {
		t.Fatal("an Items read failure left the module's tools in the health space prompt")
	}
}
