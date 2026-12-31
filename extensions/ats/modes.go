package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

// How many agents an urgent task gets.
//
//	solo       one agent; the default, and what the others have to beat for the same quota
//	race       two to four agents do the whole task separately; the acceptance command picks the first that passes
//	workflow   one Claude Code session with dynamic workflows on: it splits the work and checks it with its own agents
//
// Several agents do better than the best one only where a correct answer can be shown to be correct, where they start
// without seeing each other, and where a result is picked rather than merged. So race needs an acceptance command, its
// agents each start from another angle and never see the others, and nothing is averaged.
const (
	ModeSolo     = "solo"
	ModeRace     = "race"
	ModeWorkflow = "workflow"

	defaultRacers = 3
	mostRacers    = 4
)

// raceAngles is what each racer is told to lead with. Without it agents of one model write nearly the same thing.
var raceAngles = [mostRacers]string{
	"make the smallest change that removes the cause; prefer deleting to adding.",
	"first find a way to show the problem (a failing test or command), and only then change anything.",
	"distrust the explanation in the task: look for a different cause or design, and take it if the evidence is better.",
	"start from the history and the callers: how it came to be this way, and what else depends on it.",
}

var (
	errModeUnknown    = errors.New("mode must be solo, race or workflow")
	errModeUrgent     = errors.New("race and workflow are for urgent work: they need priority p0 or p1")
	errModeAcceptance = errors.New("race needs a writable task with an acceptance command: it is what picks the winner")
	errModeEngine     = errors.New("workflow needs agent_type claude")
	errModeRacers     = fmt.Errorf("racers must be 2 to %d", mostRacers)
)

// normalizeMode checks a mode against the task it is for and returns it with the number of agents that race.
func normalizeMode(raw string, racers int, priority, permission, acceptance, agentType string) (mode string, n int, err error) {
	mode = cmpOr(strings.ToLower(strings.TrimSpace(raw)), ModeSolo)
	urgent := priority == PriorityP0 || priority == PriorityP1
	switch mode {
	case ModeSolo:
		return mode, 1, nil
	case ModeRace:
		if racers == 0 {
			racers = defaultRacers
		}
		switch {
		case !urgent:
			return "", 0, errModeUrgent
		case permission != PermissionDefault || strings.TrimSpace(acceptance) == "":
			return "", 0, errModeAcceptance
		case racers < 2 || racers > mostRacers:
			return "", 0, errModeRacers
		}
		return mode, racers, nil
	case ModeWorkflow:
		switch {
		case !urgent:
			return "", 0, errModeUrgent
		case effectiveAgentType(agentType) != AgentClaude:
			return "", 0, errModeEngine
		}
		return mode, 1, nil
	}
	return "", 0, errModeUnknown
}

// needsHeadroom: the agents beyond the first run only while quota is plentiful. When it is low a race goes on with its
// first agent alone, and a workflow waits.
func (t *Task) needsHeadroom() bool {
	return t.Mode == ModeWorkflow || (t.Mode == ModeRace && t.RaceNo > 1)
}

// EnqueueRace queues n tasks of one race. The first that cannot be queued ends the list; one task alone is a race of
// one, which runs like any other.
func (q *Queue) EnqueueRace(in EnqueueInput, n int) (EnqueueResult, []*Task, error) {
	key := strings.TrimSpace(in.IdempotencyKey)
	first, err := q.enqueueRacer(in, "", 1, n)
	if err != nil || !first.Created {
		return first, nil, err
	}
	racers := []*Task{first.Task}
	for no := 2; no <= n; no++ {
		next := in
		if key != "" {
			next.IdempotencyKey = fmt.Sprintf("%s#%d", key, no)
		}
		res, err := q.enqueueRacer(next, first.Task.ID, no, n)
		if err != nil {
			break
		}
		racers = append(racers, res.Task)
	}
	return first, racers, nil
}

func (q *Queue) enqueueRacer(in EnqueueInput, raceID string, no, size int) (EnqueueResult, error) {
	in.Mode, in.RaceID, in.RaceNo, in.RaceSize = ModeRace, raceID, no, size
	return q.Enqueue(in)
}

// RaceMembers lists the tasks of a race by number.
func (q *Queue) RaceMembers(raceID string) []*Task {
	q.mu.RLock()
	defer q.mu.RUnlock()
	return q.raceMembersLocked(raceID)
}

func (q *Queue) raceMembersLocked(raceID string) []*Task {
	if raceID == "" {
		return nil
	}
	var out []*Task
	for _, t := range q.tasks {
		if t.RaceID == raceID {
			out = append(out, cloneTask(t))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RaceNo < out[j].RaceNo })
	return out
}

// supersede marks tasks as replaced by another: they write nothing to the to-do and are never scheduled again.
func (q *Queue) supersede(ids []string, by string) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	var changed []*Task
	for _, id := range ids {
		if t := q.tasks[id]; t != nil && t.SupersededBy == "" && t.ID != by {
			t.SupersededBy = by
			changed = append(changed, t)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	if err := q.saveLocked(); err != nil {
		for _, t := range changed {
			t.SupersededBy = ""
		}
		return err
	}
	return nil
}

// raceLeader is the task whose outcome stands for the race: the first that passed, or, when none can pass any more,
// the first agent's. nil: the race is still open.
func raceLeader(members []*Task) *Task {
	var win *Task
	for _, t := range members {
		if t.State == StateSucceeded && t.Verdict == VerdictPass && t.FinishedAt != nil && (win == nil || t.FinishedAt.Before(*win.FinishedAt)) {
			win = t
		}
	}
	if win != nil || len(members) == 0 {
		return win
	}
	if slices.ContainsFunc(members, func(t *Task) bool { return !t.IsTerminal() }) {
		return nil
	}
	return members[0]
}

// outcomeHeld: a racer that failed says nothing to the to-do while another may still pass.
func (q *Queue) outcomeHeld(t *Task) bool {
	if t.Mode != ModeRace {
		return false
	}
	lead := raceLeader(q.RaceMembers(t.RaceID))
	return lead == nil || lead.ID != t.ID
}

// settleRaces ends every race that is decided: the others are canceled and replaced by the leader.
func (d *dispatcher) settleRaces(ctx context.Context) bool {
	moved := false
	for _, id := range d.q.openRaces() {
		members := d.q.RaceMembers(id)
		lead := raceLeader(members)
		if lead == nil {
			continue
		}
		var rest []string
		for _, t := range members {
			if t.ID != lead.ID {
				rest = append(rest, t.ID)
			}
		}
		// Replaced first: a cancel writes a task's outcome to the to-do, and a loser's is not one.
		if err := d.q.supersede(rest, lead.ID); err != nil {
			continue
		}
		moved = true
		for _, t := range members {
			if t.ID != lead.ID && !t.IsTerminal() {
				_, _ = d.cancel(ctx, t.ID)
			}
		}
	}
	return moved
}

// openRaces lists the races with a member that has not been replaced besides the leader.
func (q *Queue) openRaces() []string {
	q.mu.RLock()
	defer q.mu.RUnlock()
	live := map[string]int{}
	for _, t := range q.tasks {
		if t.RaceID != "" && t.SupersededBy == "" {
			live[t.RaceID]++
		}
	}
	var out []string
	for id, n := range live {
		if n > 1 {
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// modePrompt is what a mode adds to the agent's prompt.
func modePrompt(t *Task) string {
	switch t.Mode {
	case ModeRace:
		return fmt.Sprintf("- %d agents work on this task separately. You cannot see the others, and nothing will be merged: one whole result is taken, by the acceptance command. So do not hedge or look for a middle way. Your angle: %s\n",
			t.RaceSize, raceAngles[(max(t.RaceNo, 1)-1)%mostRacers])
	case ModeWorkflow:
		return "- Use a dynamic workflow where the work splits into parts that do not depend on each other; do the rest yourself.\n" +
			"  - Let agents explore, plan and review in parallel. When they write in parallel, give each its own files.\n" +
			"  - Let them answer before they see each other's answers. Pick by a test or other evidence; never average or vote on the most common answer, and report a disagreement you could not settle.\n" +
			"  - Have each finding checked by an agent that did not make it. At most 8 agents at once; stop after two rounds that bring nothing new.\n"
	}
	return ""
}

// createSession starts the attempt's session. A computer that cannot run dynamic workflows gets the task as an
// ordinary session, and note says so.
func (d *dispatcher) createSession(ctx context.Context, t *Task, req sessionRequest) (sid, note string, err error) {
	req.Ultracode = t.Mode == ModeWorkflow
	start := func() (string, error) {
		cctx, cancel := context.WithTimeout(ctx, sessionStartTimeout(req.AgentType))
		defer cancel()
		return d.api.CreateSession(cctx, req)
	}
	sid, err = start()
	if err != nil && req.Ultracode && strings.Contains(err.Error(), "ultracode_unsupported") {
		req.Ultracode = false
		sid, err = start()
		note = "这台电脑上的 Claude Code 不支持动态工作流，改成一个 Agent 做"
	}
	return sid, note, err
}

// waitedFor is how long the attempt has been waiting for the user.
func (e *Execution) waitedFor(now time.Time) time.Duration {
	if e == nil || e.Waiting == "" || e.WaitingSince == nil {
		return 0
	}
	return now.Sub(*e.WaitingSince)
}
