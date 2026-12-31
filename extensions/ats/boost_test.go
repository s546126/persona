package main

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// boostRig is a rig with Boost on, quota to spare and one direction that may write.
type boostRig struct {
	*rig
	book *BoostBook
	dir  *Direction
	src  *fakeSource
}

func newBoostRig(t *testing.T, change ...func(d *Direction)) *boostRig {
	t.Helper()
	r := &boostRig{rig: newRig(t)}
	r.cfg.BoostWindowCostPct = 10
	book, err := NewBoostBook(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r.book, r.d.book = book, book
	if err := book.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	r.quota(0.2, 0.3)
	d := Direction{Title: "Cover the parser", Goal: "Raise the coverage of the parser", TodoID: "todo_1", Repo: r.repo, Ref: "HEAD", Acceptance: "test -f done.txt",
		Permission: PermissionDefault, AgentType: AgentClaude, Difficulty: DifficultyMedium, FollowUp: FollowStandard, MaxRounds: 10,
		Binding: &Binding{Source: "fake", Node: "p1"}}
	r.src = deepTree()
	r.d.sources = []WorkSource{r.src}
	for _, f := range change {
		f(&d)
	}
	if r.dir, err = book.Add(d); err != nil {
		t.Fatal(err)
	}
	return r
}

// quota makes the hub read these shares now, with 20 hours to the weekly reset.
func (r *boostRig) quota(short, week float64) {
	r.t.Helper()
	since := r.now.Sub(testStart)
	snap := ReadQuota(GenericGatewayAccounts{Sources: []GenericGatewaySource{{ID: "relay"}},
		Accounts: []GenericGatewayAccount{weekAccount("a", short, week, since+2*time.Hour, since+20*time.Hour, since)}}, r.now)
	if err := r.book.Observe(snap); err != nil {
		r.t.Fatal(err)
	}
}

func (r *boostRig) direction() *Direction {
	r.t.Helper()
	d, err := r.book.Direction(r.dir.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	return d
}

// round waits for the round that is running to be worked on, and returns its task.
func (r *boostRig) round() *Task {
	r.t.Helper()
	cur := r.direction().current()
	if cur == nil {
		r.t.Fatalf("no round is running: %+v", r.direction())
	}
	return r.task(cur.TaskID)
}

// finishRound ends the running round's turn with reply, after a commit when commit is set.
func (r *boostRig) finishRound(commit bool, reply string) {
	r.t.Helper()
	task := r.round()
	if commit {
		if err := os.WriteFile(filepath.Join(task.Exec.Worktree, "done.txt"), []byte(task.ID+"\n"), 0o644); err != nil {
			r.t.Fatal(err)
		}
		runGit(r.t, task.Exec.Worktree, "add", ".")
		runGit(r.t, task.Exec.Worktree, "commit", "-q", "-m", "round")
	}
	r.hub.turnEnds(task.Exec.SessionID, "end-"+task.ID, reply)
	r.tick()
	r.tick()
	if got := r.task(task.ID); got.Exec != nil && got.Exec.Phase == PhaseAccepting {
		r.waitAccepted(task.ID, got.AttemptNo)
		r.tick()
	}
}

func TestBoostRunsADirectionRoundByRound(t *testing.T) {
	r := newBoostRig(t)
	r.tick()
	first := r.round()
	if first.State != StateRunning || first.Priority != PriorityP3 || first.DirectionID != r.dir.ID || first.TodoID() != "todo_1" {
		t.Fatalf("first round: %+v", first)
	}
	if p := r.hub.created[0].Prompt; !strings.Contains(p, "Raise the coverage") || !strings.Contains(p, "round 1") || !strings.Contains(p, nextMarker) {
		t.Fatalf("prompt:\n%s", p)
	}
	r.finishRound(true, "Added a test.\nSummary:\nOne more case.\nATS_NEXT: cover the error path")
	d := r.direction()
	if len(d.Rounds) != 1 || d.Rounds[0].Result != RoundProgress || d.Head == "" || d.HeadMachine != testMachine || d.RoundsUsed != 1 || d.Note != "cover the error path" {
		t.Fatalf("after a good round: %+v", d)
	}

	// Its strength lets the next one start six hours later, from the commit that passed.
	r.tick()
	if r.direction().current() != nil {
		t.Fatal("the next round started at once")
	}
	r.now = r.now.Add(6 * time.Hour)
	r.quota(0.1, 0.3)
	r.tick()
	second := r.round()
	if second.Workspace.BaseSHA != d.Head || second.State != StateRunning {
		t.Fatalf("second round starts from %q (%s), want %q", second.Workspace.BaseSHA, second.State, d.Head)
	}
	if p := r.hub.created[1].Prompt; !strings.Contains(p, "cover the error path") || !strings.Contains(p, "round 2") {
		t.Fatalf("the second round does not know what the first suggested:\n%s", p)
	}

	// A round that fails never becomes the start of the next, and the next one repairs.
	runGit(t, second.Exec.Worktree, "rm", "-q", "done.txt")
	runGit(t, second.Exec.Worktree, "commit", "-q", "-m", "worse")
	r.finishRound(false, "Summary:\nBroke it.")
	after := r.direction()
	if after.Head != d.Head || after.Failures != 1 || after.Rounds[1].Result != RoundFailed || after.nextKind() != RoundRepair || after.State != DirectionActive {
		t.Fatalf("after a bad round: %+v", after)
	}
}

func TestBoostKeepsItsHandsOff(t *testing.T) {
	cases := map[string]func(r *boostRig){
		"switched off":            func(r *boostRig) { _ = r.book.SetEnabled(false) },
		"nothing to spare":        func(r *boostRig) { r.quota(0.2, 0.6) },
		"quota never read":        func(r *boostRig) { r.book.st.Snapshot = QuotaSnapshot{} },
		"direction paused":        func(r *boostRig) { _, _ = r.book.Update(r.dir.ID, func(d *Direction) { d.State = DirectionPaused }) },
		"the owner's work waits":  func(r *boostRig) { r.enqueue(EnqueueInput{}); r.enqueue(EnqueueInput{}) },
		"the computer is offline": func(r *boostRig) { r.hub.machines[0].Online = false },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r := newBoostRig(t)
			change(r)
			for range 3 {
				r.tick()
			}
			if d := r.direction(); len(d.Rounds) != 0 {
				t.Fatalf("a round started: %+v", d.Rounds)
			}
		})
	}
}

func TestBoostGivesWay(t *testing.T) {
	cases := map[string]func(r *boostRig){
		"switched off":             func(r *boostRig) { _ = r.book.SetEnabled(false) },
		"short window nearly full": func(r *boostRig) { r.quota(0.95, 0.3) },
		"urgent work":              func(r *boostRig) { r.enqueue(EnqueueInput{Priority: PriorityP0}) },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			r := newBoostRig(t)
			r.tick()
			task := r.round()
			change(r)
			r.tick()
			d := r.direction()
			if len(d.Rounds) != 1 || d.Rounds[0].Result != RoundYielded || d.State != DirectionActive || d.Failures != 0 {
				t.Fatalf("the round did not give way: %+v", d)
			}
			if !slices.Contains(r.hub.interrupts, "session-1") {
				t.Fatal("the session still runs")
			}
			for range 2 {
				r.tick()
			}
			if w := r.todos.written(); len(w) != 0 {
				t.Fatalf("giving way was written to the to-do: %+v", w)
			}
			if n := r.q.PlanSchedule(r.now).CountsByState[StateFailed]; n != 0 || !r.task(task.ID).IsTerminal() {
				t.Fatalf("it counts as %d failures", n)
			}
		})
	}
}

func TestOrdinaryWorkOnlyWaitsForARoundThatRuns(t *testing.T) {
	r := newBoostRig(t)
	r.tick()
	r.enqueue(EnqueueInput{}) // p2: it may wait for the round to end
	r.tick()
	if r.round().State != StateRunning {
		t.Fatal("an ordinary task threw the round out")
	}
}

func TestARoundThatNeverStartedIsNoRound(t *testing.T) {
	r := newBoostRig(t)
	// Under the reserve the scheduler holds p3 work back, so the round stays queued.
	st := DefaultQuotaStatus()
	st.RemainingPct, st.CheckedAt = 20, r.now
	for tier := range st.TierRemainingPct {
		st.TierRemainingPct[tier] = 20
	}
	if err := r.q.SetQuotaStatus(st); err != nil {
		t.Fatal(err)
	}
	r.tick()
	task := r.round()
	if task.State != StateQueued {
		t.Skipf("the scheduler took it at once: %s", task.State)
	}
	r.quota(0.2, 0.7)
	r.tick()
	if d := r.direction(); len(d.Rounds) != 0 || d.RoundsUsed != 0 || d.Seq != 1 || r.task(task.ID).State != StateCanceled {
		t.Fatalf("withdrawn: %+v", d)
	}
}

func TestARoundThatWaitsForTheUserStopsItsDirection(t *testing.T) {
	r := newBoostRig(t)
	r.tick()
	task := r.round()
	r.hub.set("session-1", func(s *hubSession) { s.State, s.PendingInteractions, s.UpdatedAt = "waiting", 1, "u1" })
	r.tick()
	if got := r.task(task.ID); got.State != StateNeedsInput {
		t.Fatalf("state %s", got.State)
	}
	r.now = r.now.Add(boostWaitMost)
	r.quota(0.2, 0.3)
	r.tick()
	if d := r.direction(); d.State != DirectionPaused || d.StopReason != StopNeedsYou || !r.task(task.ID).IsTerminal() {
		t.Fatalf("direction: %+v", d)
	}
}

func TestTheDaysRoundsAreCapped(t *testing.T) {
	r := newBoostRig(t, func(d *Direction) { d.FollowUp = FollowClose })
	r.cfg.BoostRoundsPerDay = 1
	r.tick()
	r.finishRound(true, "Summary:\nok")
	r.now = r.now.Add(3 * time.Hour)
	r.quota(0.1, 0.3)
	r.tick()
	if pick := r.book.pickRound(r.cfg, r.now); r.direction().current() != nil || pick.code != pickDayFull {
		t.Fatalf("pick %+v", pick)
	}
	r.now = r.now.Add(22 * time.Hour)
	r.quota(0.1, 0.3)
	r.tick()
	if r.direction().current() == nil {
		t.Fatal("the next day no round started")
	}
}

// ended is a finished task as settle reads it.
func ended(state, verdict, class, head, reply string) *Task {
	return &Task{State: state, Verdict: verdict, FailureReason: class, Attempts: []Attempt{{Machine: testMachine}},
		Reports: []EvidenceReport{{ErrorClass: class, BaseSHA: "base", HeadSHA: head, Summary: reply, Verdict: verdict}}}
}

func TestWhatStopsADirection(t *testing.T) {
	pass := func(head string) *Task { return ended(StateSucceeded, VerdictPass, "", head, "ok") }
	fail := func(class string) *Task { return ended(StateFailed, VerdictFail, class, "x", "no") }
	cases := []struct {
		name  string
		tasks []*Task
		most  int
		stop  string
	}{
		{"progress goes on", []*Task{pass("a"), pass("b"), pass("c")}, 10, ""},
		{"two rounds with nothing new", []*Task{pass("a"), pass("base"), pass("base")}, 10, StopDry},
		{"progress in between starts the count again", []*Task{pass("base"), pass("a"), pass("base")}, 10, ""},
		{"three failures", []*Task{fail("task_failed"), fail("timeout"), fail("task_failed")}, 10, StopFailures},
		{"the agreed rounds are used", []*Task{pass("a"), pass("b")}, 2, StopRounds},
		{"the agent sees nothing left", []*Task{ended(StateSucceeded, VerdictPass, "", "a", "Fine.\nATS_DONE: all covered")}, 10, StopDone},
		{"it cannot run at all", []*Task{fail("auth_expired")}, 10, StopPermanent},
		{"the user canceled it", []*Task{ended(StateCanceled, "", "", "", "")}, 10, StopByOwner},
		{"giving way is no failure", []*Task{fail(yieldedClass), fail(yieldedClass), fail(yieldedClass), fail(yieldedClass)}, 10, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := &Direction{State: DirectionActive, Permission: PermissionDefault, MaxRounds: c.most}
			for i, task := range c.tasks {
				d.Rounds = append(d.Rounds, Round{No: i + 1, Result: RoundRunning, Started: testStart})
				d.settle(task, testStart)
			}
			if d.StopReason != c.stop || (d.State == DirectionPaused) != (c.stop != "") {
				t.Fatalf("state %s, reason %q, want %q", d.State, d.StopReason, c.stop)
			}
		})
	}
}

func TestReadonlyDirectionMovesByItsNextStep(t *testing.T) {
	d := &Direction{State: DirectionActive, Permission: PermissionReadonly, MaxRounds: 10, Rounds: []Round{{No: 1, Result: RoundRunning}}}
	d.settle(ended(StateSucceeded, "", "", "", "Found two.\nATS_NEXT: look at the cache"), testStart)
	if d.Rounds[0].Result != RoundProgress || d.Note != "look at the cache" || d.nextKind() != RoundIterate {
		t.Fatalf("%+v", d)
	}
	d.Rounds = append(d.Rounds, Round{No: 2, Result: RoundRunning})
	d.settle(ended(StateSucceeded, "", "", "", "Nothing."), testStart)
	if d.Rounds[1].Result != RoundDry {
		t.Fatalf("%+v", d.Rounds)
	}
}

func TestFollowUpPacesADirection(t *testing.T) {
	for strength, want := range map[string]struct{ second, after time.Duration }{
		FollowLight: {20 * time.Hour, 24 * time.Hour}, FollowStandard: {6 * time.Hour, 24 * time.Hour}, FollowClose: {2 * time.Hour, 2*time.Hour + 24*time.Hour},
	} {
		d := &Direction{FollowUp: strength, Rounds: []Round{{Started: testStart}}}
		plan := followUpPlan(strength)
		if got := d.nextAt().Sub(testStart); got != max(want.second, map[bool]time.Duration{true: 24 * time.Hour}[plan.RoundsPerDay == 1]) {
			t.Errorf("%s: the second round after %v", strength, got)
		}
		d.Rounds = nil
		for i := range plan.RoundsPerDay {
			d.Rounds = append(d.Rounds, Round{Started: testStart.Add(time.Duration(i) * plan.RoundGap)})
		}
		if got := d.nextAt().Sub(testStart); got != 24*time.Hour {
			t.Errorf("%s: after a full day's rounds the next one comes after %v", strength, got)
		}
	}
}

func TestBoostBookSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	b, err := NewBoostBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b.Enabled() {
		t.Fatal("Boost is on before anyone turned it on")
	}
	_ = b.SetEnabled(true)
	d, _ := b.Add(Direction{Title: "x", MaxRounds: 3})
	if err := b.Observe(snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0))); err != nil {
		t.Fatal(err)
	}
	again, err := NewBoostBook(dir)
	if err != nil {
		t.Fatal(err)
	}
	p := BoostPolicy{Line: 0.9, Margin: 0.1, Cost: 0.1}
	v := again.Verdict(p, AgentClaude, "", testStart)
	if got, err := again.Direction(d.ID); err != nil || got.Title != "x" || !again.Enabled() || !v.Open || len(again.SamplesOf(v.Windows[0])) != 1 {
		t.Fatalf("after a restart: %+v %v, verdict %+v", got, err, v)
	}
	if err := os.WriteFile(filepath.Join(dir, "boost-state.json"), []byte(`{"version":99}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewBoostBook(dir); err == nil {
		t.Fatal("a newer file was read, and would be overwritten")
	}
}

func TestCloseFollowUpSendsTheWorkBackToItsSession(t *testing.T) {
	r := newRig(t)
	task := r.enqueue(EnqueueInput{PermissionProfile: PermissionDefault, AcceptanceCommand: "test -f done.txt || { echo no done.txt; exit 3; }", FollowUp: FollowClose})
	r.tick()
	wt := r.task(task.ID).Exec.Worktree
	r.hub.turnEnds("session-1", "u1", "Summary:\ndone")
	r.tick()
	r.tick()
	r.waitAccepted(task.ID, 1)
	r.tick()
	got := r.task(task.ID)
	if got.State != StateRunning || got.AttemptNo != 1 || got.Exec.Phase != PhaseWorking || got.Exec.FollowUps != 1 || len(r.hub.messages) != 1 {
		t.Fatalf("no follow-up: %s attempt %d %+v messages %d", got.State, got.AttemptNo, got.Exec, len(r.hub.messages))
	}
	if m := r.hub.messages[0]; m.SessionID != "session-1" || !strings.Contains(m.Text, "no done.txt") {
		t.Fatalf("message: %+v", m)
	}
	if err := os.WriteFile(filepath.Join(wt, "done.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r.hub.turnEnds("session-1", "u2", "Summary:\nnow it is there")
	r.tick()
	r.tick()
	deadline := time.Now().Add(10 * time.Second)
	for !r.task(task.ID).IsTerminal() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		r.tick()
	}
	if got := r.task(task.ID); got.State != StateSucceeded || got.Verdict != VerdictPass || got.AttemptNo != 1 || len(r.hub.created) != 1 {
		t.Fatalf("final: %s %s attempt %d", got.State, got.Verdict, got.AttemptNo)
	}
}

func TestFollowUpDecidesTheRetries(t *testing.T) {
	r := newRig(t)
	for strength, want := range map[string]int{FollowLight: 0, "": 2, FollowStandard: 2, FollowClose: 3} {
		if got := r.enqueue(EnqueueInput{FollowUp: strength}).RetriesLeft; got != want {
			t.Errorf("%q leaves %d retries, want %d", strength, got, want)
		}
	}
	if _, err := r.q.Enqueue(EnqueueInput{Prompt: "x", Repo: r.repo, FollowUp: "harder"}); err == nil {
		t.Error("an unknown strength was taken")
	}
}

func newRaceRig(t *testing.T) (*rig, []*Task) {
	t.Helper()
	r := newRig(t)
	r.cfg.ParallelPerMachine = 3
	r.now = r.now.Add(dispatchInterval)
	_, racers, err := r.q.EnqueueRace(EnqueueInput{Title: "Fix the crash", Prompt: "Fix it", Repo: r.repo, Priority: PriorityP0, PermissionProfile: PermissionDefault,
		AcceptanceCommand: "test -f done.txt", MaxRetries: new(int), Labels: map[string]string{PersonaTodoLabel: "todo_1"}, Now: r.now}, 3)
	if err != nil || len(racers) != 3 {
		t.Fatalf("race: %v %d", err, len(racers))
	}
	for i := 0; i < 4; i++ {
		r.tick()
	}
	return r, racers
}

func TestTheFirstRacerThatPassesWins(t *testing.T) {
	r, racers := newRaceRig(t)
	if len(r.hub.created) != 3 {
		t.Fatalf("%d sessions started", len(r.hub.created))
	}
	angles := map[string]bool{}
	for _, req := range r.hub.created {
		_, angle, _ := strings.Cut(req.Prompt, "Your angle: ")
		angle, _, _ = strings.Cut(angle, "\n")
		angles[angle] = true
	}
	if len(angles) != 3 {
		t.Fatalf("angles: %v", angles)
	}
	// The second one is right, the first is wrong before it.
	lose, win := r.task(racers[0].ID), r.task(racers[1].ID)
	r.hub.turnEnds(lose.Exec.SessionID, "u1", "Summary:\nI think so")
	r.tick()
	r.tick()
	r.waitAccepted(lose.ID, 1)
	r.tick()
	if len(r.todos.written()) != 0 {
		t.Fatal("a loser spoke while others were still running")
	}
	if err := os.WriteFile(filepath.Join(win.Exec.Worktree, "done.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	r.hub.turnEnds(win.Exec.SessionID, "u1", "Summary:\nFixed")
	r.tick()
	r.tick()
	r.waitAccepted(win.ID, 1)
	r.tick()
	r.tick()
	if got := r.task(win.ID); got.State != StateSucceeded || got.SupersededBy != "" {
		t.Fatalf("winner: %s %q", got.State, got.SupersededBy)
	}
	if got := r.task(racers[2].ID); got.State != StateCanceled || got.SupersededBy != win.ID {
		t.Fatalf("the third: %s %q", got.State, got.SupersededBy)
	}
	if w := r.todos.written(); len(w) != 1 || w[0].Ref != "ats:"+win.ID+":succeeded:pass" {
		t.Fatalf("decisions: %+v", w)
	}
	view := buildTaskView(r.q, win.ID, r.now, "")
	checked(t, view)
	if row := findRow(t, view, "racer-2"); row.Badge.Text != "用它的结果" || findRow(t, view, "racer-3").Badge.Text != "别的先做成了" {
		t.Fatalf("race rows: %+v", row)
	}
	home := checked(t, buildQueueView(r.q, r.cfg, r.now, ""))
	if strings.Contains(home, "term-"+racers[2].ID) {
		t.Fatal("a canceled racer is in the list of what was done")
	}
}

func TestARaceNobodyWinsSpeaksOnce(t *testing.T) {
	r, racers := newRaceRig(t)
	for _, m := range racers {
		r.hub.turnEnds(r.task(m.ID).Exec.SessionID, "u1", "Summary:\nno")
	}
	r.tick()
	r.tick()
	for _, m := range racers {
		r.waitAccepted(m.ID, 1)
	}
	r.tick()
	r.tick()
	if w := r.todos.written(); len(w) != 1 || !strings.HasPrefix(w[0].Choice, "失败") {
		t.Fatalf("decisions: %+v", w)
	}
}

func TestExtraAgentsWaitForQuota(t *testing.T) {
	r := newRig(t)
	r.cfg.ParallelPerMachine = 3
	st := DefaultQuotaStatus()
	st.RemainingPct, st.CheckedAt = 20, r.now
	for tier := range st.TierRemainingPct {
		st.TierRemainingPct[tier] = 20
	}
	if err := r.q.SetQuotaStatus(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.q.EnqueueRace(EnqueueInput{Prompt: "Fix it", Repo: r.repo, Priority: PriorityP0, PermissionProfile: PermissionDefault, AcceptanceCommand: "true", Now: r.now}, 3); err != nil {
		t.Fatal(err)
	}
	for range 4 {
		r.tick()
	}
	if len(r.hub.created) != 1 {
		t.Fatalf("%d agents started on little quota", len(r.hub.created))
	}
}

func TestWorkflowModeFallsBackWhereItIsNotSupported(t *testing.T) {
	r := newRig(t)
	task := r.enqueue(EnqueueInput{Priority: PriorityP1, Mode: ModeWorkflow})
	r.hub.createErr = &hubAPIError{Status: http.StatusConflict, Code: "ultracode_unsupported"}
	r.hub.onCreateSession = func(sessionRequest) { // the first request alone is refused
		r.hub.mu.Lock()
		defer r.hub.mu.Unlock()
		r.hub.createErr = nil
	}
	r.tick()
	if len(r.hub.requests) != 2 || !r.hub.requests[0].Ultracode || r.hub.requests[1].Ultracode {
		t.Fatalf("requests: %+v", r.hub.requests)
	}
	if !strings.Contains(r.hub.requests[0].Prompt, "dynamic workflow") {
		t.Fatal("the prompt does not ask for a workflow")
	}
	if got := r.task(task.ID); got.State != StateRunning || got.Exec.ModeNote == "" || !strings.Contains(checked(t, buildTaskView(r.q, task.ID, r.now, "")), got.Exec.ModeNote) {
		t.Fatalf("%s %+v", got.State, got.Exec)
	}
}

func TestModesAreChecked(t *testing.T) {
	for _, c := range []struct {
		mode, priority, permission, acceptance, agent string
		racers                                        int
		err                                           error
	}{
		{"", PriorityP2, PermissionReadonly, "", "", 0, nil},
		{ModeRace, PriorityP2, PermissionDefault, "true", "", 0, errModeUrgent},
		{ModeRace, PriorityP0, PermissionDefault, "", "", 0, errModeAcceptance},
		{ModeRace, PriorityP0, PermissionReadonly, "", "", 0, errModeAcceptance},
		{ModeRace, PriorityP0, PermissionDefault, "true", "", 5, errModeRacers},
		{ModeRace, PriorityP1, PermissionDefault, "true", AgentCodex, 0, nil},
		{ModeWorkflow, PriorityP0, PermissionReadonly, "", AgentCodex, 0, errModeEngine},
		{ModeWorkflow, PriorityP3, PermissionReadonly, "", "", 0, errModeUrgent},
		{ModeWorkflow, PriorityP0, PermissionReadonly, "", "", 0, nil},
		{"swarm", PriorityP0, PermissionReadonly, "", "", 0, errModeUnknown},
	} {
		if _, _, err := normalizeMode(c.mode, c.racers, c.priority, c.permission, c.acceptance, c.agent); err != c.err {
			t.Errorf("%+v: %v", c, err)
		}
	}
}

func newBoostApp(t *testing.T) *atsApp {
	t.Helper()
	a := newTestApp(t)
	a.cfg.BoostWindowCostPct = 10
	a.book, _ = NewBoostBook("")
	return a
}

func TestDirectionsAPI(t *testing.T) {
	a := newBoostApp(t)
	a.sources = []WorkSource{deepTree()}
	good := `{"follow":{"source":"fake","node":"p1"},"todo_id":"todo_1","title":"Cover the parser","goal":"Raise coverage","repo":"/srv/code/app","permission_profile":"default","acceptance":"go test ./...","follow_up":"close","max_rounds":5}`
	ans := call(t, a, "POST", "/directions", good)
	if ans.Status != http.StatusCreated || !strings.Contains(ans.Body["warning"].(string), "boost_off") {
		t.Fatalf("%+v", ans)
	}
	if ans := call(t, a, "GET", "/directions/dir_1", ""); ans.Status != http.StatusOK || ans.Body["direction"].(map[string]any)["goal"] != "Raise coverage" {
		t.Fatalf("%+v", ans)
	}
	ans = call(t, a, "GET", "/directions", "")
	boost := ans.Body["boost"].(map[string]any)
	if ans.Status != http.StatusOK || len(ans.Body["directions"].([]any)) != 1 || boost["enabled"] != false || boost["may_start"] != false || boost["why"] != boostCodeUnread || ans.Body["directions"].([]any)[0].(map[string]any)["follow"] == nil {
		t.Fatalf("%+v", ans)
	}
	for body, code := range map[string]string{
		strings.Replace(good, `"acceptance":"go test ./...",`, "", 1):  "acceptance_required",
		strings.Replace(good, "/srv/code/app", "/etc", 1):              "repo_not_allowed",
		strings.Replace(good, `"max_rounds":5`, `"max_rounds":500`, 1): "invalid_max_rounds",
		strings.Replace(good, `"close"`, `"harder"`, 1):                "invalid_follow_up",
		strings.Replace(good, `"max_rounds":5`, `"enabled":true`, 1):   "invalid_body",
	} {
		if ans := call(t, a, "POST", "/directions", body); ans.Status != http.StatusBadRequest && ans.Status != http.StatusForbidden || ans.Code != code {
			t.Errorf("want %s, got %d %s: %s", code, ans.Status, ans.Code, ans.Error)
		}
	}
	if ans := call(t, a, "GET", "/directions/dir_9", ""); ans.Status != http.StatusNotFound {
		t.Errorf("%+v", ans)
	}
	if ans := call(t, a, "POST", "/directions", good, "X-Persona-Role", "read"); ans.Status != http.StatusForbidden {
		t.Errorf("%+v", ans)
	}
	if ans := call(t, a, "POST", "/directions", strings.Replace(good, `"follow":{"source":"fake","node":"p1"},`, "", 1)); ans.Code != "invalid_follow" {
		t.Errorf("a direction of ATS's own: %+v", ans)
	}
	for i := 1; i < maxDirections; i++ {
		_, _ = a.book.Add(Direction{Binding: &Binding{Source: "fake", Node: fmt.Sprint(i)}})
	}
	if ans := call(t, a, "POST", "/directions", strings.Replace(good, `"p1"`, `"p2"`, 1)); ans.Code != "too_many_directions" {
		t.Errorf("%+v", ans)
	}
}

func TestRaceThroughTheAPI(t *testing.T) {
	a := newBoostApp(t)
	body := `{"todo_id":"todo_1","prompt":"Fix it","repo":"/srv/code/app","permission_profile":"default","acceptance":"true","priority":"p0","mode":"race","racers":2}`
	ans := call(t, a, "POST", "/tasks", body)
	if race, _ := ans.Body["race"].([]any); ans.Status != http.StatusCreated || len(race) != 2 {
		t.Fatalf("%+v", ans)
	}
	if ans := call(t, a, "POST", "/tasks", strings.Replace(body, `"p0"`, `"p2"`, 1)); ans.Status != http.StatusBadRequest {
		t.Fatalf("%+v", ans)
	}
}

func actOn(t *testing.T, a *atsApp, state taskPage, action string, values map[string]string) *wire.ActionResult {
	t.Helper()
	res, err := a.action(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: queueUI, Action: action, State: ext.EncodeState(state), Values: values}})
	if err != nil {
		t.Fatal(err)
	}
	if res.View != nil {
		checked(t, res.View)
	}
	return res
}

func TestBoostPages(t *testing.T) {
	a := newBoostApp(t)
	render := func(st taskPage) *wire.View {
		t.Helper()
		v, err := a.render(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: queueUI, State: ext.EncodeState(st)}})
		if err != nil {
			t.Fatal(err)
		}
		checked(t, v)
		return v
	}
	if v := render(taskPage{}); v.Tabs == nil || v.Tabs.Value != tabQueue || len(v.Tabs.Items) != 3 {
		t.Fatalf("home tabs: %+v", v.Tabs)
	}
	findRow(t, render(taskPage{Tab: tabDirections}), "directions-empty")
	findRow(t, render(taskPage{Tab: tabPace}), "pace-empty")

	_ = a.book.Observe(snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0)))
	a.book.ReadSources(t.Context(), []WorkSource{deepTree()}, testStart, 0)
	d, _ := a.book.Add(Direction{Title: "Cover the parser", Goal: "Raise it", Binding: &Binding{Source: "fake", Node: "p1"}, Repo: "/srv/code/app", Permission: PermissionDefault, Acceptance: "go test ./...",
		AgentType: AgentClaude, Difficulty: DifficultyMedium, FollowUp: FollowLight, MaxRounds: 4})

	res := actOn(t, a, taskPage{}, "tab", map[string]string{"tab": tabDirections})
	if res.View.Tabs.Value != tabDirections || findRow(t, res.View, "boost-switch").Control.On {
		t.Fatal("the tab did not open, or Boost is on by itself")
	}
	res = actOn(t, a, taskPage{Tab: tabDirections}, "boost", map[string]string{"boost": "true"})
	if !a.book.Enabled() || !findRow(t, res.View, "boost-switch").Control.On || !strings.Contains(findRow(t, res.View, "boost-why").Text, "额度有富余") {
		t.Fatalf("Boost did not turn on: %q", findRow(t, res.View, "boost-why").Text)
	}
	res = actOn(t, a, taskPage{Tab: tabDirections}, "open-direction:"+d.ID, nil)
	if res.Push == nil || res.Push.Title != "Cover the parser" {
		t.Fatalf("push: %+v", res.Push)
	}

	_, _ = a.book.Update(d.ID, func(d *Direction) {
		for i, result := range []string{RoundProgress, RoundDry, RoundFailed, RoundYielded, RoundCanceled} {
			end := testStart.Add(-time.Hour)
			d.Rounds = append(d.Rounds, Round{No: i + 1, Kind: RoundIterate, TaskID: "task_x", Started: testStart.Add(-30 * time.Hour), Ended: &end, Result: result, Reason: "timeout", Summary: "did it"})
		}
		d.RoundsUsed, d.State, d.StopReason = 5, DirectionPaused, StopRounds
	})
	page := render(taskPage{Direction: d.ID})
	if len(findRow(t, page, "round-strip").Cells) != 5 || !strings.Contains(findRow(t, page, "standing").Text, "轮数用完") {
		t.Fatal("the direction's page does not say why it stopped")
	}
	actOn(t, a, taskPage{Direction: d.ID}, "direction-resume:"+d.ID, nil)
	if got, _ := a.book.Direction(d.ID); got.State != DirectionActive || got.MaxRounds != 9 {
		t.Fatalf("going on: %+v", got)
	}
	actOn(t, a, taskPage{Direction: d.ID}, "direction-pause:"+d.ID, nil)
	if got, _ := a.book.Direction(d.ID); got.State != DirectionPaused || got.StopReason != StopByOwner {
		t.Fatalf("pausing: %+v", got)
	}

	pace := render(taskPage{Tab: tabPace})
	chart := findRow(t, pace, "pace")
	if len(chart.Series) != 2 || len(chart.Series[0].Points) != 29 {
		t.Fatalf("chart: %+v", chart.Series)
	}
	seen := 0
	for _, p := range chart.Series[0].Points {
		if !p.Missing {
			seen++
		}
	}
	if seen == 0 || !chart.Series[0].Points[28].Missing {
		t.Fatalf("the chart shows %d readings, or the future", seen)
	}
	for _, key := range []string{"rule-surplus", "rule-line", "rule-fresh", "rule-idle", "rule-queue"} {
		if findRow(t, pace, key).Icon != wire.NavIconCheck {
			t.Errorf("%s does not hold", key)
		}
	}
	_ = a.book.Observe(snapshotOf(weekAccount("a", 0.7, 0.88, 2*time.Hour, 20*time.Hour, 0)))
	pace = render(taskPage{Tab: tabPace})
	for key, want := range map[string]string{"rule-surplus": wire.NavIconMinus, "rule-line": wire.NavIconMinus, "rule-fresh": wire.NavIconCheck, "rule-idle": wire.NavIconMinus} {
		if got := findRow(t, pace, key).Icon; got != want {
			t.Errorf("%s: %s, want %s", key, got, want)
		}
	}

	res = actOn(t, a, taskPage{Direction: d.ID}, "direction-remove:"+d.ID, nil)
	if res.View.Tabs == nil || len(a.book.Directions()) != 0 {
		t.Fatal("removing did not go back to the list")
	}
	findRow(t, render(taskPage{Direction: d.ID}), "direction-missing")
}

func TestOverviewCardSpeaksOfBoost(t *testing.T) {
	a := newBoostApp(t)
	card := func() *wire.View {
		v, err := a.render(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: cardUI}})
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if strings.Contains(checkedCard(t, "boost", card()), "Boost") {
		t.Fatal("the card speaks of Boost before there is a direction")
	}
	d, _ := a.book.Add(Direction{Title: "x", MaxRounds: 3, AgentType: AgentClaude, Difficulty: DifficultyMedium})
	if !strings.Contains(findRow(t, card(), "card-boost").Text, "关着") {
		t.Fatal("the card does not say that Boost is off")
	}
	_, _ = a.book.Update(d.ID, func(d *Direction) { d.State, d.StopReason = DirectionPaused, StopDry })
	if !strings.Contains(findRow(t, card(), "card-boost").Text, "等你看看") {
		t.Fatal("the card does not say that a direction stopped")
	}
}
