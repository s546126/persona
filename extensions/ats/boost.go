package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// Boost advances directions. Every dispatcher round it settles the round that ended, makes a running one give way when
// the owner needs the quota or the computer, and starts the next one when the rule of boost_quota.go lets it.
//
// One round runs at a time, on a computer nothing else waits for, and at most BoostRoundsPerDay start in 24 hours
// over all directions. Turning Boost off ends the running round at once; what it wrote is committed to its branch.

const (
	yieldedClass   = "yielded"         // stopped for the owner's own work, or Boost was turned off
	blockedClass   = "blocked"         // waited for the user too long
	withdrawnClass = "boost_withdrawn" // canceled before it started
	boostWaitMost  = 30 * time.Minute
	boostSource    = "boost"
)

// boostPolicy is the owner's settings for the rule.
func (c ExtConfig) boostPolicy() BoostPolicy {
	pct := func(v, def, low, high int) float64 {
		if v <= 0 {
			v = def
		}
		return float64(min(max(v, low), high)) / 100
	}
	p := BoostPolicy{Line: pct(c.BoostLinePct, 90, 30, 100), Margin: pct(c.BoostMarginPct, 10, 5, 50)}
	if c.BoostWindowCostPct > 0 {
		p.Cost = pct(c.BoostWindowCostPct, 0, 1, 100)
	}
	return p
}

func (c ExtConfig) boostRoundsPerDay() int {
	if c.BoostRoundsPerDay <= 0 {
		return 4
	}
	return min(c.BoostRoundsPerDay, 24)
}

// directionModel is the model a direction's rounds run with, as the rule needs to know it.
func directionModel(cfg ExtConfig, dir *Direction) string {
	_, tier, _, err := NormalizeDifficulty(dir.Difficulty, "")
	if err != nil {
		tier = TierStandard
	}
	return effectiveTaskModel(cfg, &Task{Model: dir.Model, ModelTier: tier}, tier, effectiveAgentType(dir.AgentType))
}

// boostTick is Boost's part of a dispatcher round; it reports whether anything changed.
func (d *dispatcher) boostTick(ctx context.Context) bool {
	if d.book == nil {
		return false
	}
	now, cfg, on := d.now(), d.cfg(), d.book.Enabled()
	moved, running := false, false
	waiting, urgent := d.q.ordinaryWaiting(now)
	for _, dir := range d.book.Directions() {
		r := dir.current()
		if r == nil {
			if _, code := d.book.stepOf(dir, now); code == stepGone && dir.State == DirectionActive {
				_, err := d.book.Update(dir.ID, func(dir *Direction) { dir.State, dir.StopReason = DirectionPaused, StopSource })
				moved = moved || err == nil
			}
			continue
		}
		t, err := d.q.GetTask(r.TaskID)
		if err != nil {
			t = &Task{ID: r.TaskID, State: StateFailed, FailureReason: "lost"}
		}
		if !t.IsTerminal() {
			verdict := d.book.Verdict(cfg.boostPolicy(), dir.AgentType, directionModel(cfg, dir), now)
			why := ""
			switch {
			case !on:
				why = "Boost 关了"
			case dir.State != DirectionActive:
				why = "这个方向暂停了"
			case verdict.Yield:
				why = "当前的短窗口快用满了，把额度让给你"
			case urgent:
				why = "有急事要用这台电脑"
			}
			switch {
			case t.State == StateQueued && len(t.Attempts) == 0 && (why != "" || !verdict.Open || waiting):
				t = d.q.withdraw(t.ID, now)
			case why != "":
				t = d.endRound(ctx, t, yieldedClass, "这一轮先停下："+why)
			case t.State == StateNeedsInput && (waiting || t.Exec.waitedFor(now) >= boostWaitMost):
				t = d.endRound(ctx, t, blockedClass, "没人在，这一轮停下："+t.Exec.Waiting)
			}
		}
		if t == nil || !t.IsTerminal() {
			running = true
			continue
		}
		if _, err := d.book.Update(dir.ID, func(dir *Direction) { dir.settle(t, now) }); err != nil {
			slog.Warn("ATS could not settle a direction's round", "direction", dir.ID, "task_id", t.ID, "error", err)
			running = true
			continue
		}
		moved = true
	}
	if !on || running || waiting {
		return moved
	}
	return d.startRound(cfg, now) || moved
}

// endRound stops a round that is being worked on; a round in another phase is over in a moment and is left alone.
// It returns the task as it is then.
func (d *dispatcher) endRound(ctx context.Context, t *Task, class, message string) *Task {
	if t.Exec == nil || t.Exec.Phase != PhaseWorking || len(t.Attempts) == 0 {
		return t
	}
	d.interruptSession(ctx, t.Exec)
	d.finish(ctx, t, t.Attempts[len(t.Attempts)-1], outcome{state: StateFailed, errClass: class, message: message})
	after, err := d.q.GetTask(t.ID)
	if err != nil {
		return nil
	}
	return after
}

// boostPick is the direction whose round may start now, or why none may.
type boostPick struct {
	dir     *Direction
	step    *SourceNode
	verdict BoostVerdict
	code    string // open, or why not: a code of the rule, or one of the three below
}

const (
	pickNoDirection = "no_direction" // no active direction
	pickResting     = "resting"      // every active direction ran lately
	pickDayFull     = "day_full"     // the day's rounds are used
)

// pickRound chooses, of the directions that may run now, the one that waited longest.
func (b *BoostBook) pickRound(cfg ExtConfig, now time.Time) boostPick {
	dirs := b.Directions()
	started, active := 0, false
	for _, dir := range dirs {
		started += dir.startedSince(now.Add(-24 * time.Hour))
		active = active || dir.State == DirectionActive
	}
	out := boostPick{code: pickNoDirection}
	if !active {
		return out
	}
	last := func(dir *Direction) time.Time {
		if n := len(dir.Rounds); n > 0 {
			return dir.Rounds[n-1].Started
		}
		return time.Time{}
	}
	out.code = pickResting
	closed := boostPick{}
	for _, dir := range dirs {
		if dir.State != DirectionActive || dir.nextAt().After(now) {
			continue
		}
		step, why := b.stepOf(dir, now)
		if why != stepOK {
			if closed.code == "" {
				closed.code = why
			}
			continue
		}
		v := b.Verdict(cfg.boostPolicy(), dir.AgentType, directionModel(cfg, dir), now)
		if !v.Open {
			if closed.code == "" {
				closed = boostPick{verdict: v, code: v.Code}
			}
			continue
		}
		if out.dir == nil || last(dir).Before(last(out.dir)) {
			out = boostPick{dir: dir, step: step, verdict: v, code: BoostOpen}
		}
	}
	switch {
	case out.dir == nil && closed.code != "":
		return closed
	case out.dir != nil && started >= cfg.boostRoundsPerDay():
		return boostPick{verdict: out.verdict, code: pickDayFull}
	}
	return out
}

// startRound queues the next round. The scheduler hands it to a computer in the same dispatcher round; while it holds
// it back, boostTick withdraws it as soon as the rule no longer holds.
func (d *dispatcher) startRound(cfg ExtConfig, now time.Time) bool {
	pick := d.book.pickRound(cfg, now)
	if pick.dir == nil || !d.q.freeSlotFor(cmpOr(pick.dir.HeadMachine, pick.dir.Machine)) {
		return false
	}
	dir := pick.dir
	kind, no, seq, none := dir.nextKind(), dir.RoundsUsed+1, dir.Seq+1, 0
	title := fmt.Sprintf("%s · 第 %d 轮", dir.Title, no)
	if kind == RoundRepair {
		title += "（修整）"
	}
	todo, step := dir.TodoID, pick.step
	if kind == RoundRepair || !dir.byStep() {
		step = nil
	}
	var node, nodeTitle string
	if step != nil {
		node, nodeTitle = step.ID, truncateRunes(step.Title, 200)
		title, todo = fmt.Sprintf("%s · %s", dir.Title, nodeTitle), cmpOr(step.TodoID, todo)
	}
	res, err := d.q.Enqueue(EnqueueInput{
		IdempotencyKey: fmt.Sprintf("%s#%d", dir.ID, seq), Title: title, Prompt: dir.roundPrompt(kind, step),
		Repo: dir.Repo, BaseSHA: cmpOr(dir.Head, dir.Ref), Machine: cmpOr(dir.HeadMachine, dir.Machine),
		Priority: PriorityP3, Difficulty: dir.Difficulty, AgentType: dir.AgentType, Model: dir.Model,
		AcceptanceCommand: dir.Acceptance, PermissionProfile: dir.Permission, FollowUp: dir.FollowUp, DirectionID: dir.ID,
		Source: boostSource, ExternalRef: &ExternalRef{System: boostSource, ID: dir.ID, Conversation: todo},
		MaxRetries: &none, Now: now,
	})
	if err != nil {
		slog.Warn("ATS could not queue a direction's round", "direction", dir.ID, "error", err)
		return false
	}
	_, err = d.book.Update(dir.ID, func(dir *Direction) {
		dir.Seq = seq
		dir.Rounds = append(dir.Rounds, Round{No: no, Kind: kind, TaskID: res.Task.ID, Started: now.UTC(), Result: RoundRunning, Step: node, StepTitle: nodeTitle})
	})
	if err != nil { // not recorded: the same round is found again by its key
		_ = d.q.withdraw(res.Task.ID, now)
		return false
	}
	return true
}

// ordinaryWaiting says whether a task that is not Boost's is ready to run, and whether an urgent one has no computer.
func (q *Queue) ordinaryWaiting(now time.Time) (waiting, urgent bool) {
	q.mu.RLock()
	defer q.mu.RUnlock()
	machines := q.machinesLocked()
	for _, t := range q.tasks {
		if t.State != StateQueued || t.SupersededBy != "" || t.DirectionID != "" || (t.NotBefore != nil && now.Before(*t.NotBefore)) {
			continue
		}
		waiting = true
		if (t.Priority == PriorityP0 || t.Priority == PriorityP1) && !freeSlot(machines, t.Machine) {
			urgent = true
		}
	}
	return waiting, urgent
}

func freeSlot(machines []MachineSlot, name string) bool {
	for _, m := range machines {
		if m.matches(name) && m.FreeSlots() > 0 {
			return true
		}
	}
	return false
}

func (q *Queue) freeSlotFor(machine string) bool { return freeSlot(q.Machines(), machine) }

// withdraw cancels a round that no computer took yet. It returns the task, or nil when a computer took it meanwhile.
func (q *Queue) withdraw(taskID string, now time.Time) *Task {
	q.mu.Lock()
	defer q.mu.Unlock()
	t := q.tasks[taskID]
	if t == nil || t.State != StateQueued || len(t.Attempts) > 0 {
		return nil
	}
	before, at := cloneTask(t), now.UTC()
	t.State, t.FailureReason, t.NotBefore, t.FinishedAt = StateCanceled, withdrawnClass, nil, &at
	if err := q.saveLocked(); err != nil {
		q.tasks[taskID] = before
		return nil
	}
	return cloneTask(t)
}
