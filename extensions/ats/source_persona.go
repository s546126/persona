package main

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/nwverse/persona/sdk/go/ext"
)

// personaWork is what the built-in source needs of the hub (todos.read, leaders.read).
type personaWork interface {
	ListLeaders(ctx context.Context) ([]ext.Leader, error)
	ListTodos(ctx context.Context, opts ext.ListTodosOptions) (ext.TodoListResult, error)
}

// personaSource is Persona's own directions and to-dos. Another product's projects and issues are here too when its
// extension keeps them in step with Persona's (the Linear extension binds a project to a direction and an issue to a
// to-do), so ATS follows those without knowing that product.
type personaSource struct{ hub personaWork }

func (personaSource) ID() string { return SourcePersona }

func (s personaSource) Read(ctx context.Context) ([]SourceNode, error) {
	leaders, err := s.hub.ListLeaders(ctx)
	if err != nil {
		return nil, sourceError(err)
	}
	var out []SourceNode
	for _, l := range leaders {
		status := NodeActive
		if l.Ended {
			status = NodeDone
		}
		out = append(out, SourceNode{ID: l.ID, Kind: NodeDirection, Title: cmpOr(strings.TrimSpace(l.Name), strings.TrimSpace(l.Title)), Text: l.Notes, Status: status, Created: l.At})
	}
	// Every open to-do. One the hub may not show an extension yet is left out: it is only not picked this time.
	res, err := s.hub.ListTodos(ctx, ext.ListTodosOptions{ClosedLimit: 1})
	if err != nil {
		return nil, sourceError(err)
	}
	for _, t := range res.Todos {
		if n, ok := todoNode(t); ok {
			out = append(out, n)
		}
	}
	return out, nil
}

// todoNode is a to-do of a direction as a step. A concern is no work, and one that somebody is on, that waits for another
// or that asks the owner something is taken.
func todoNode(t ext.Todo) (SourceNode, bool) {
	direction := cmpOr(t.EffectiveDirectionID, t.DirectionID)
	if t.Kind != "" || direction == "" {
		return SourceNode{}, false
	}
	n := SourceNode{ID: t.ID, Parent: direction, Kind: NodeItem, Title: t.Title, Text: t.Notes, Status: NodeReady, TodoID: t.ID,
		URL: "persona://task/" + t.ID, Created: t.CreatedAt, Priority: map[string]int{"high": 0, "": 1, "normal": 1, "low": 2}[t.Priority]}
	switch {
	case t.CancelledAt != nil:
		n.Status = NodeCanceled
	case t.DoneAt != nil:
		n.Status = NodeDone
	case t.SomedayUntil != nil:
		n.Status = NodeBacklog
	}
	worked := slices.ContainsFunc(t.Agents, func(a ext.TodoAgent) bool { return a.ReleasedAt == nil && a.DismissedAt == nil })
	n.Taken = worked || t.ExternalRun != nil && (t.ExternalRun.Status == "running" || t.ExternalRun.Status == "waiting") || t.Responsible != nil || len(t.PrerequisiteBlockers) > 0 || len(t.Ask) > 0 && string(t.Ask) != "null"
	return n, true
}

func sourceError(err error) error {
	var he *ext.HubHTTPError
	if errors.As(err, &he) && (he.StatusCode == http.StatusForbidden || he.StatusCode == http.StatusUnauthorized) {
		return errSourceDenied
	}
	return err
}
