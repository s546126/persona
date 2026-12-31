package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// How closely ATS follows a piece of work up. The same three strengths hold for a task of a to-do and for a direction.
const (
	FollowLight    = "light"
	FollowStandard = "standard"
	FollowClose    = "close"
)

// FollowUpPlan is what a strength means.
type FollowUpPlan struct {
	// Retries is how many fresh attempts a failed task gets, added to the setting; NoRetry gives none.
	NoRetry      bool
	ExtraRetries int
	// InSession is how many times a turn that did not finish the work, or whose result failed the check, is sent back
	// to the same session before the attempt counts as failed. The agent still has everything in its context.
	InSession int
	// RoundGap and RoundsPerDay pace a direction.
	RoundGap     time.Duration
	RoundsPerDay int
}

func followUpPlan(strength string) FollowUpPlan {
	switch strength {
	case FollowLight:
		return FollowUpPlan{NoRetry: true, RoundGap: 20 * time.Hour, RoundsPerDay: 1}
	case FollowClose:
		return FollowUpPlan{ExtraRetries: 1, InSession: 2, RoundGap: 2 * time.Hour, RoundsPerDay: 4}
	}
	return FollowUpPlan{RoundGap: 6 * time.Hour, RoundsPerDay: 2}
}

// NormalizeFollowUp defaults to standard.
func NormalizeFollowUp(raw string) (string, error) {
	switch s := strings.ToLower(strings.TrimSpace(raw)); s {
	case "":
		return FollowStandard, nil
	case FollowLight, FollowStandard, FollowClose:
		return s, nil
	}
	return "", errors.New("follow_up must be light, standard or close")
}

// retries is the retry count of a new task of this strength.
func (p FollowUpPlan) retries(setting int) int {
	if p.NoRetry {
		return 0
	}
	return setting + p.ExtraRetries
}

// followUpInSession sends unfinished work back to the session that did it; it reports whether it did. The attempt then
// goes on as if the agent had not ended its turn: the turn that was judged is not judged again.
func (d *dispatcher) followUpInSession(ctx context.Context, t *Task, updatedAt, problem string) bool {
	e := t.Exec
	if e == nil || e.SessionID == "" || e.FollowUps >= followUpPlan(t.FollowUp).InSession {
		return false
	}
	text := fmt.Sprintf("The work is not finished yet (follow-up %d).\n%s\n\nStay in this session and worktree, keep what already works, fix the cause, and end with the \"%s\" part again. Do not change, weaken or skip the check itself.",
		e.FollowUps+1, strings.TrimSpace(problem), summaryMarker)
	mctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	err := d.api.SendMessage(mctx, e.MachineID, e.SessionID, text)
	cancel()
	if err != nil {
		return false
	}
	_, err = d.q.UpdateExec(t.ID, t.FenceToken, d.now(), func(e *Execution) {
		e.Phase, e.Waiting, e.Stable, e.SeenUpdate = PhaseWorking, "", 0, ""
		e.JudgedUpdate = updatedAt
		e.FollowUps++
	})
	if err != nil {
		// The message is out but the queue does not know: end the turn rather than send it twice.
		d.interruptSession(context.WithoutCancel(ctx), e)
		return false
	}
	return true
}
