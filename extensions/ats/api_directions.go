package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// The part of the HTTP API about long-term directions:
//
//	GET  /sources           what may be followed, from where the owner keeps their work
//	GET  /directions        the directions, and whether Boost may start a round now and why
//	GET  /directions/{id}   one direction with its goal and rounds
//	POST /directions        set one; the assistant's gate asks the user first
//
// Turning Boost on or off, pausing, going on and removing are buttons on the page only: the assistant cannot.

type directionRequest struct {
	TodoID            string `json:"todo_id"`
	Title             string `json:"title"`
	Goal              string `json:"goal"`
	Repo              string `json:"repo"`
	Ref               string `json:"ref"`
	Acceptance        string `json:"acceptance"`
	PermissionProfile string `json:"permission_profile"`
	AgentType         string `json:"agent_type"`
	Model             string `json:"model"`
	Difficulty        string `json:"difficulty"`
	Machine           string `json:"machine"`
	FollowUp          string `json:"follow_up"`
	MaxRounds         int    `json:"max_rounds"`
	// Follow names what to follow, from GET /sources. ATS keeps no directions of its own.
	Follow *Binding `json:"follow"`
}

type directionView struct {
	ID         string     `json:"id"`
	Title      string     `json:"title"`
	State      string     `json:"state"`
	StopReason string     `json:"stop_reason,omitempty"`
	TodoID     string     `json:"todo_id"`
	Repo       string     `json:"repo"`
	Permission string     `json:"permission_profile"`
	FollowUp   string     `json:"follow_up"`
	RoundsUsed int        `json:"rounds_used"`
	MaxRounds  int        `json:"max_rounds"`
	NextAt     *time.Time `json:"next_at,omitempty"`
	Follow     *Binding   `json:"follow,omitempty"`
	Inherit    bool       `json:"inherits_strength,omitempty"`
	Head       string     `json:"head,omitempty"`
	Running    string     `json:"running,omitempty"` // the task of the round that is running
	Goal       string     `json:"goal,omitempty"`
	Acceptance string     `json:"acceptance,omitempty"`
	Note       string     `json:"note,omitempty"`
	Rounds     []Round    `json:"rounds,omitempty"`
}

func viewDirection(d *Direction, full bool) directionView {
	v := directionView{ID: d.ID, Title: d.Title, State: d.State, StopReason: d.StopReason, TodoID: d.TodoID, Repo: d.Repo,
		Permission: d.Permission, FollowUp: d.FollowUp, RoundsUsed: d.RoundsUsed, MaxRounds: d.MaxRounds, Head: d.Head, Follow: d.Binding, Inherit: d.Inherit}
	if r := d.current(); r != nil {
		v.Running = r.TaskID
	} else if at := d.nextAt(); d.State == DirectionActive && !at.IsZero() {
		v.NextAt = &at
	}
	if full {
		v.Goal, v.Acceptance, v.Note, v.Rounds = d.Goal, d.Acceptance, d.Note, d.Rounds
	}
	return v
}

func (a *atsApp) boostBook() *BoostBook {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.book
}

func (a *atsApp) listDirections(w http.ResponseWriter, r *http.Request) {
	book, cfg := a.boostBook(), a.config()
	if book == nil {
		writeJSON(w, http.StatusServiceUnavailable, &apiError{Code: "not_ready", Msg: "Boost is not ready"})
		return
	}
	views := []directionView{}
	for _, d := range book.Directions() {
		views = append(views, viewDirection(d, false))
	}
	pick := book.pickRound(cfg, a.now())
	boost := map[string]any{"enabled": book.Enabled(), "may_start": book.Enabled() && pick.code == BoostOpen, "why": pick.code, "rounds_per_day": cfg.boostRoundsPerDay()}
	if len(pick.verdict.Windows) > 0 {
		boost["windows"], boost["checked_at"] = pick.verdict.Windows, pick.verdict.CheckedAt
	}
	writeJSON(w, http.StatusOK, map[string]any{"directions": views, "boost": boost})
}

func writeDirectionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrDirectionNotFound):
		writeJSON(w, http.StatusNotFound, &apiError{Code: "not_found", Msg: "no such direction"})
	case errors.Is(err, errAlreadyFollowed):
		writeJSON(w, http.StatusConflict, &apiError{Code: "already_followed", Msg: "a direction already follows that node"})
	case errors.Is(err, errTooManyDirections):
		writeJSON(w, http.StatusTooManyRequests, &apiError{Code: "too_many_directions", Msg: "there are already as many directions as there may be: remove one on the page first"})
	default:
		writeError(w, err)
	}
}

func (a *atsApp) getDirection(w http.ResponseWriter, r *http.Request) {
	book := a.boostBook()
	if book == nil {
		writeDirectionError(w, ErrDirectionNotFound)
		return
	}
	d, err := book.Direction(r.PathValue("id"))
	if err != nil {
		writeDirectionError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"direction": viewDirection(d, true)})
}

func (a *atsApp) postDirection(w http.ResponseWriter, r *http.Request) {
	switch r.Header.Get("X-Persona-Role") {
	case "", "full", "extension":
	default:
		writeJSON(w, http.StatusForbidden, &apiError{Code: "forbidden", Msg: "this caller may not set directions"})
		return
	}
	book := a.boostBook()
	if book == nil {
		writeJSON(w, http.StatusServiceUnavailable, &apiError{Code: "not_ready", Msg: "Boost is not ready"})
		return
	}
	req := directionRequest{Ref: "HEAD"}
	dec := json.NewDecoder(io.LimitReader(r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeError(w, badRequest("invalid_body", "the body must be a JSON object of the direction's fields: %v", err))
		return
	}
	a.readSources(r.Context(), book, a.now())
	d, err := a.newDirection(req)
	if err != nil {
		writeError(w, err)
		return
	}
	added, err := book.Add(d)
	if err != nil {
		writeDirectionError(w, err)
		return
	}
	resp := map[string]any{"direction": viewDirection(added, false)}
	if !book.Enabled() {
		resp["warning"] = "boost_off: no round starts until the user turns Boost on, on the page"
	}
	a.poke()
	writeJSON(w, http.StatusCreated, resp)
}

func (a *atsApp) poke() {
	a.mu.Lock()
	d := a.disp
	a.mu.Unlock()
	if d != nil {
		d.poke()
	}
}

// newDirection checks a direction with the very rules of a task, since each of its rounds is one, and asks more of it:
// one that may write needs an acceptance command. Nobody looks between rounds, so that command is all that keeps a bad
// round from becoming the start of the next.
func (a *atsApp) newDirection(req directionRequest) (Direction, error) {
	if req.Follow == nil {
		return Direction{}, badRequest("invalid_follow", "follow is required: the node to follow, from GET /sources")
	}
	binding, node, err := a.followed(*req.Follow)
	if err != nil {
		return Direction{}, err
	}
	// The outcome goes to each step's own to-do, or to todo_id where a round is about no single one.
	todo := cmpOr(cmpOr(strings.TrimSpace(req.TodoID), node.TodoID), "none")
	req.Title = cmpOr(strings.TrimSpace(req.Title), firstLinePreview(node.Title, 100))
	req.Goal = cmpOr(strings.TrimSpace(req.Goal), node.Title)
	in, err := a.enqueueInput(enqueueRequest{TodoID: todo, Title: req.Title, Prompt: req.Goal, Repo: req.Repo, Ref: req.Ref,
		Acceptance: req.Acceptance, PermissionProfile: req.PermissionProfile, AgentType: req.AgentType, Model: req.Model, Machine: req.Machine})
	if err != nil {
		return Direction{}, err
	}
	permission, err := NormalizePermissionProfile(req.PermissionProfile)
	if err != nil {
		return Direction{}, err
	}
	acceptance := strings.TrimSpace(req.Acceptance)
	switch {
	case permission == PermissionDefault && acceptance == "":
		return Direction{}, badRequest("acceptance_required", "a direction that may write needs an acceptance command: it decides which round's work the next one builds on")
	case permission != PermissionDefault && acceptance != "":
		return Direction{}, errReadonlyAcceptance
	}
	agentType, err := NormalizeAgentType(req.AgentType)
	if err != nil {
		return Direction{}, err
	}
	model, err := normalizeModel(req.Model)
	if err != nil {
		return Direction{}, err
	}
	difficulty, _, _, err := NormalizeDifficulty(req.Difficulty, "")
	if err != nil {
		return Direction{}, err
	}
	followUp, err := NormalizeFollowUp(req.FollowUp)
	if err != nil {
		return Direction{}, badRequest("invalid_follow_up", "%v", err)
	}
	inherit := req.FollowUp == "" && req.MaxRounds == 0
	rounds := req.MaxRounds
	if rounds == 0 {
		rounds = defaultMaxRounds
	}
	if rounds < 1 || rounds > mostMaxRounds {
		return Direction{}, badRequest("invalid_max_rounds", "max_rounds must be 1 to %d", mostMaxRounds)
	}
	return Direction{
		Title: cmpOr(in.Title, firstLinePreview(req.Goal, 60)), Goal: strings.TrimSpace(req.Goal), TodoID: strings.TrimSpace(req.TodoID),
		Repo: in.Repo, Ref: in.BaseSHA, Acceptance: acceptance, Permission: permission, AgentType: agentType, Model: model,
		Difficulty: difficulty, Machine: strings.TrimSpace(req.Machine), FollowUp: followUp, MaxRounds: rounds, CreatedAt: a.now(),
		Binding: binding, Inherit: inherit,
	}, nil
}

// readSources brings the sources up to date for a page or an answer somebody waits for.
func (a *atsApp) readSources(ctx context.Context, book *BoostBook, now time.Time) {
	a.mu.Lock()
	sources := a.sources
	a.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	book.ReadSources(cctx, sources, now, time.Minute)
}

// followed checks that a binding names a node that is there and open.
func (a *atsApp) followed(b Binding) (*Binding, SourceNode, error) {
	out, err := normalizeBinding(b)
	if err != nil {
		return nil, SourceNode{}, badRequest("invalid_follow", "%v", err)
	}
	tree := a.boostBook().Tree(out.Source)
	switch {
	case tree == nil:
		return nil, SourceNode{}, badRequest("unknown_source", "no such source: GET /sources lists them")
	case tree.Denied:
		return nil, SourceNode{}, badRequest("source_denied", "the user has not granted ATS reading their to-dos and directions")
	case !tree.fresh(a.now()):
		return nil, SourceNode{}, &apiError{Status: http.StatusServiceUnavailable, Code: "source_offline", Msg: "the source cannot be read now"}
	}
	node, ok := tree.Nodes[out.Node]
	if !ok || !node.open() {
		return nil, SourceNode{}, badRequest("unknown_node", "the source has no such open node")
	}
	return out, node, nil
}

type sourceNodeView struct {
	ID         string `json:"id"`
	Parent     string `json:"parent,omitempty"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Status     string `json:"status"`
	Steps      int    `json:"open_items"` // open items somewhere below it
	FollowedBy string `json:"followed_by,omitempty"`
}

// followable lists the open nodes above the items, by title: an item is one task and not a direction.
func followable(tree *SourceTree, bound map[string]string) []sourceNodeView {
	below := map[string]int{}
	for id, n := range tree.Nodes {
		if n.Kind == NodeItem && n.open() {
			for _, up := range tree.above(id) {
				below[up]++
			}
		}
	}
	out := []sourceNodeView{}
	for id, n := range tree.Nodes {
		if n.Kind != NodeItem && n.open() {
			out = append(out, sourceNodeView{ID: id, Parent: n.Parent, Kind: n.Kind, Title: truncateRunes(n.Title, 200), Status: n.Status, Steps: below[id], FollowedBy: bound[id]})
		}
	}
	slices.SortFunc(out, func(a, b sourceNodeView) int {
		return cmp.Or(strings.Compare(a.Title, b.Title), strings.Compare(a.ID, b.ID))
	})
	return out
}

func (a *atsApp) listSources(w http.ResponseWriter, r *http.Request) {
	book := a.boostBook()
	if book == nil {
		writeJSON(w, http.StatusServiceUnavailable, &apiError{Code: "not_ready", Msg: "Boost is not ready"})
		return
	}
	a.readSources(r.Context(), book, a.now())
	a.mu.Lock()
	sources := a.sources
	a.mu.Unlock()
	out := []map[string]any{}
	for _, src := range sources {
		tree, state := book.Tree(src.ID()), "ok"
		switch {
		case tree != nil && tree.Denied:
			state = "denied"
		case !tree.fresh(a.now()):
			state = "offline"
		}
		row := map[string]any{"id": src.ID(), "state": state}
		if tree != nil && !tree.Denied {
			row["nodes"] = followable(tree, book.Bound(src.ID()))
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sources": out})
}
