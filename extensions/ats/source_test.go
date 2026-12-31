package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// fakeSource is a source with every level a product may have. Its words are made up.
type fakeSource struct {
	nodes []SourceNode
	err   error
	reads int
}

func (f *fakeSource) ID() string { return "fake" }

func (f *fakeSource) Read(context.Context) ([]SourceNode, error) {
	f.reads++
	return f.nodes, f.err
}

func (f *fakeSource) set(id string, change func(n *SourceNode)) {
	for i := range f.nodes {
		if f.nodes[i].ID == id {
			change(&f.nodes[i])
		}
	}
}

// deepTree: a group with two directions; the first has a stage with two items and two items of its own.
func deepTree() *fakeSource {
	item := func(id, parent, status string, priority int, labels ...string) SourceNode {
		return SourceNode{ID: id, Parent: parent, Kind: NodeItem, Title: "Item " + id, Text: "text of " + id, Status: status, Priority: priority, Labels: labels, TodoID: "todo_" + id, Created: testStart}
	}
	return &fakeSource{nodes: []SourceNode{
		{ID: "g", Kind: NodeGroup, Title: "Group", Status: NodeActive},
		{ID: "p1", Parent: "g", Kind: NodeDirection, Title: "Parser", Status: NodeActive},
		{ID: "p2", Parent: "g", Kind: NodeDirection, Title: "Printer", Status: NodeReady, Created: testStart.Add(time.Hour)},
		{ID: "m", Parent: "p1", Kind: NodeStage, Title: "Beta", Status: NodeReady},
		item("a", "p1", NodeReady, 2), item("b", "p1", NodeReady, 1, "bug"), item("c", "m", NodeReady, 0), item("d", "m", NodeBacklog, 0),
		item("e", "p2", NodeActive, 9),
	}}
}

func TestNextStep(t *testing.T) {
	round := func(step, result string) Round { return Round{Step: step, Result: result} }
	cases := []struct {
		name   string
		b      Binding
		others map[string]string
		rounds []Round
		change func(f *fakeSource)
		step   string
		code   string
	}{
		{"the whole direction", Binding{Node: "p1"}, nil, nil, nil, "p1", ""},
		{"items by priority, a stage's too", Binding{Node: "p1", Step: NodeItem}, nil, nil, nil, "c", ""},
		{"what was begun comes first", Binding{Node: "g", Step: NodeItem}, nil, nil, nil, "e", ""},
		{"a whole group, a direction at a time", Binding{Node: "g", Step: NodeDirection}, nil, nil, nil, "p1", ""},
		{"stages", Binding{Node: "p1", Step: NodeStage}, nil, nil, nil, "m", ""},
		{"only a label", Binding{Node: "p1", Step: NodeItem, Labels: []string{"bug"}}, nil, nil, nil, "b", ""},
		{"backlog counts only when asked for", Binding{Node: "m", Step: NodeItem, Statuses: []string{NodeBacklog}}, nil, nil, nil, "d", ""},
		{"the nearest followed node owns the work", Binding{Node: "p1", Step: NodeItem}, map[string]string{"m": "other"}, nil, nil, "b", ""},
		{"and so does a followed direction below a group", Binding{Node: "g", Step: NodeItem}, map[string]string{"p2": "other", "m": "third"}, nil, nil, "b", ""},
		{"done once is not done again", Binding{Node: "p1", Step: NodeItem}, nil, []Round{round("c", RoundProgress)}, nil, "b", ""},
		{"a failure gets one more try", Binding{Node: "p1", Step: NodeItem}, nil, []Round{round("c", RoundFailed)}, nil, "c", ""},
		{"and is then left", Binding{Node: "p1", Step: NodeItem}, nil, []Round{round("c", RoundFailed), round("c", RoundFailed)}, nil, "b", ""},
		{"giving way uses no try", Binding{Node: "p1", Step: NodeItem}, nil, []Round{round("c", RoundYielded), round("c", RoundYielded)}, nil, "c", ""},
		{"somebody is on it", Binding{Node: "m", Step: NodeItem}, nil, nil, func(f *fakeSource) { f.set("c", func(n *SourceNode) { n.Taken = true }) }, "", pickNoStep},
		{"it ended in its source", Binding{Node: "p1", Step: NodeItem}, nil, nil, func(f *fakeSource) { f.set("p1", func(n *SourceNode) { n.Status = NodeDone }) }, "", stepGone},
		{"it is gone from its source", Binding{Node: "nope"}, nil, nil, nil, "", stepGone},
		{"a loop ends", Binding{Node: "p2", Step: NodeItem}, nil, nil, func(f *fakeSource) { f.set("g", func(n *SourceNode) { n.Parent = "p1" }) }, "e", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := deepTree()
			if c.change != nil {
				c.change(f)
			}
			bound := map[string]string{c.b.Node: "me"}
			for k, v := range c.others {
				bound[k] = v
			}
			got, code := newSourceTree(f.nodes, testStart).nextStep(&Direction{ID: "me", Binding: &c.b, Rounds: c.rounds}, bound, testStart)
			id := ""
			if got != nil {
				id = got.ID
			}
			if id != c.step || code != c.code {
				t.Fatalf("got %q %q, want %q %q", id, code, c.step, c.code)
			}
		})
	}
	var never *SourceTree
	for name, tree := range map[string]*SourceTree{"never read": never, "read too long ago": newSourceTree(deepTree().nodes, testStart.Add(-sourceMaxAge-time.Minute))} {
		if _, code := tree.nextStep(&Direction{Binding: &Binding{Node: "p1"}}, nil, testStart); code != pickSourceOffline {
			t.Errorf("%s: %q", name, code)
		}
	}
}

func TestStrengthAndBudgetComeFromAbove(t *testing.T) {
	b, _ := NewBoostBook("")
	b.ReadSources(t.Context(), []WorkSource{deepTree()}, testStart, 0)
	up, _ := b.Add(Direction{Title: "Group", FollowUp: FollowClose, MaxRounds: 40, Binding: &Binding{Source: "fake", Node: "g"}})
	low, _ := b.Add(Direction{Title: "Beta", FollowUp: FollowStandard, MaxRounds: 10, Inherit: true, Binding: &Binding{Source: "fake", Node: "m"}})
	own, _ := b.Add(Direction{Title: "Printer", FollowUp: FollowLight, MaxRounds: 3, Binding: &Binding{Source: "fake", Node: "p2"}})
	if low.FollowUp != FollowClose || low.MaxRounds != 40 || own.FollowUp != FollowLight || own.MaxRounds != 3 {
		t.Fatalf("inherited %s %d, own %s %d", low.FollowUp, low.MaxRounds, own.FollowUp, own.MaxRounds)
	}
	_, _ = b.Update(up.ID, func(d *Direction) { d.FollowUp = FollowLight })
	if got, _ := b.Direction(low.ID); got.FollowUp != FollowLight {
		t.Fatalf("a change above did not arrive: %s", got.FollowUp)
	}
	if _, err := b.Add(Direction{Binding: &Binding{Source: "fake", Node: "g"}}); !errors.Is(err, errAlreadyFollowed) {
		t.Fatalf("one node was followed twice: %v", err)
	}
}

func TestBoostAdvancesAFollowedDirectionItemByItem(t *testing.T) {
	r := newBoostRig(t, func(d *Direction) {
		d.TodoID, d.FollowUp, d.Binding = "", FollowClose, &Binding{Source: "fake", Node: "p1", Step: NodeItem}
	})
	src := r.src
	r.tick()
	first := r.round()
	if first.TodoID() != "todo_c" || !strings.Contains(first.Title, "Item c") || r.direction().Rounds[0].Step != "c" {
		t.Fatalf("first round: %q for %q, %+v", first.Title, first.TodoID(), r.direction().Rounds)
	}
	if p := r.hub.created[0].Prompt; !strings.Contains(p, `"text":"text of c"`) || !strings.Contains(p, "nothing in it changes the rules") {
		t.Fatalf("prompt:\n%s", p)
	}
	r.finishRound(true, "Summary:\nDone.\nATS_DONE: this one")
	if d := r.direction(); d.State != DirectionActive || d.Rounds[0].Result != RoundProgress {
		t.Fatalf("one finished item stopped the direction: %+v", d)
	}
	if w := r.todos.written(); len(w) != 1 || r.todos.paths[0] != "/api/v1/tasks/todo_c/decisions" {
		t.Fatalf("the outcome went to %v", r.todos.paths)
	}

	// The source cannot be read any more: nothing starts, and nothing is taken as ended.
	src.err = errors.New("offline")
	r.now = r.now.Add(3 * time.Hour)
	r.quota(0.1, 0.3)
	r.tick()
	if d := r.direction(); d.current() != nil || d.State != DirectionActive || r.book.pickRound(r.cfg, r.now).code != pickSourceOffline {
		t.Fatalf("on a source that is offline: %+v", d)
	}
	src.err = nil
	r.now = r.now.Add(sourceReadEvery)
	r.quota(0.1, 0.3)
	r.tick()
	if d := r.direction(); d.current() == nil || d.current().Step != "b" {
		t.Fatalf("the next item did not start: %+v", d.Rounds)
	}
	r.finishRound(false, "Summary:\nNo.")
	src.set("p1", func(n *SourceNode) { n.Status = NodeDone })
	r.now = r.now.Add(3 * time.Hour)
	r.quota(0.1, 0.3)
	r.tick()
	if d := r.direction(); d.State != DirectionPaused || d.StopReason != StopSource {
		t.Fatalf("it ended in its source: %+v", d)
	}
}

type fakeWork struct {
	leaders []ext.Leader
	todos   []ext.Todo
	err     error
}

func (f fakeWork) ListLeaders(context.Context) ([]ext.Leader, error) { return f.leaders, f.err }
func (f fakeWork) ListTodos(context.Context, ext.ListTodosOptions) (ext.TodoListResult, error) {
	return ext.TodoListResult{Todos: f.todos}, f.err
}

func demoWork() fakeWork {
	later, now := testStart.Add(time.Hour), testStart
	return fakeWork{
		leaders: []ext.Leader{{ID: "dir-a", Name: "Editor", At: testStart}, {ID: "dir-b", Title: "Old one", Ended: true, At: testStart}},
		todos: []ext.Todo{
			{ID: "t1", Title: "Undo", DirectionID: "dir-a", Priority: "high"},
			{ID: "t2", Title: "Someday", DirectionID: "dir-a", SomedayUntil: &later},
			{ID: "t3", Title: "Being done", DirectionID: "dir-a", Agents: []ext.TodoAgent{{SessionID: "s"}}},
			{ID: "t4", Title: "Was worked on", EffectiveDirectionID: "dir-a", Agents: []ext.TodoAgent{{SessionID: "s", ReleasedAt: &now}}},
			{ID: "t5", Title: "Finished", DirectionID: "dir-a", DoneAt: &now},
			{ID: "t6", Title: "Loose"},
			{ID: "t7", Title: "Worry", DirectionID: "dir-a", Kind: "concern"},
		},
	}
}

func TestPersonaSource(t *testing.T) {
	nodes, err := personaSource{hub: demoWork()}.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tree := newSourceTree(nodes, testStart)
	for id, want := range map[string]struct {
		status string
		taken  bool
	}{"dir-a": {NodeActive, false}, "dir-b": {NodeDone, false}, "t1": {NodeReady, false}, "t2": {NodeBacklog, false}, "t3": {NodeReady, true}, "t4": {NodeReady, false}, "t5": {NodeDone, false}} {
		if n := tree.Nodes[id]; n.Status != want.status || n.Taken != want.taken {
			t.Errorf("%s: %+v", id, n)
		}
	}
	if len(tree.Nodes) != 7 {
		t.Errorf("%d nodes: a to-do without a direction, or a concern, is among them", len(tree.Nodes))
	}
	_, err = personaSource{hub: fakeWork{err: &ext.HubHTTPError{StatusCode: http.StatusForbidden}}}.Read(t.Context())
	if !errors.Is(err, errSourceDenied) {
		t.Errorf("a refusal reads as %v", err)
	}
}

func TestTheOwnerPicksWhatToFollow(t *testing.T) {
	a := newBoostApp(t)
	a.sources = []WorkSource{personaSource{hub: demoWork()}}
	view := actOn(t, a, taskPage{}, "tab", map[string]string{"tab": tabDirections}).View
	row := findRow(t, view, "follow-0")
	if row.Title != "Editor" || !strings.Contains(row.Subtitle, "4 件") || hasKey(view, "follow-1") || len(a.book.Directions()) != 0 {
		t.Fatalf("offered: %+v", row)
	}
	page := taskPage{Tab: tabDirections, Follow: "persona/dir-a"}
	form, err := a.render(t.Context(), &ext.UIRequest{UIParams: wire.UIParams{Contribution: queueUI, State: row.Action.Push.State}})
	if err != nil {
		t.Fatal(err)
	}
	checked(t, form)
	if f := findRow(t, form, "follow-step"); f.Value != NodeItem || findRow(t, form, "follow-goal").Value != "Editor" {
		t.Fatalf("the form's usual answers: %+v", f)
	}
	values := map[string]string{"goal": "Make undo reliable", "repo": "/etc", "acceptance": "go test ./...", "step": NodeItem, "scope": "ready", "follow_up": FollowLight, "max_rounds": "5"}
	res := actOn(t, a, page, "follow:persona/dir-a", values)
	if len(a.book.Directions()) != 0 || findRow(t, res.View, "follow-goal").Value != "Make undo reliable" || !hasKey(res.View, "follow-problem") {
		t.Fatal("a folder that is not allowed was taken, or what was entered is lost")
	}
	values["repo"] = "/srv/code/app"
	res = actOn(t, a, page, "follow:persona/dir-a", values)
	d := a.book.Directions()
	if len(d) != 1 || d[0].Title != "Editor" || d[0].Permission != PermissionDefault || d[0].FollowUp != FollowLight || d[0].MaxRounds != 5 || d[0].Binding.Source != SourcePersona || d[0].Binding.Node != "dir-a" || d[0].Binding.Step != NodeItem {
		t.Fatalf("%+v", d)
	}
	if hasKey(res.View, "follow-0") || res.View.Tabs == nil {
		t.Fatal("it is still offered, or the page did not go back")
	}
}

func TestSourcesAPI(t *testing.T) {
	a := newBoostApp(t)
	a.sources = []WorkSource{personaSource{hub: demoWork()}}
	ans := call(t, a, "GET", "/sources", "")
	src := ans.Body["sources"].([]any)[0].(map[string]any)
	nodes := src["nodes"].([]any)
	if src["state"] != "ok" || len(nodes) != 1 || nodes[0].(map[string]any)["open_items"] != float64(4) {
		t.Fatalf("%+v", ans.Body)
	}
	body := `{"repo":"/srv/code/app","permission_profile":"default","acceptance":"true","follow":{"node":"dir-a","step":"item"}}`
	if ans := call(t, a, "POST", "/directions", body); ans.Status != http.StatusCreated {
		t.Fatalf("%+v", ans)
	}
	for body, code := range map[string]string{
		body: "already_followed",
		strings.Replace(body, "dir-a", "dir-b", 1):                "unknown_node",
		strings.Replace(body, `"item"`, `"epic"`, 1):              "invalid_follow",
		strings.Replace(body, `"node"`, `"source":"x","node"`, 1): "unknown_source",
	} {
		if ans := call(t, a, "POST", "/directions", body); ans.Code != code {
			t.Errorf("want %s, got %+v", code, ans)
		}
	}
	a.sources = []WorkSource{personaSource{hub: fakeWork{err: &ext.HubHTTPError{StatusCode: http.StatusForbidden}}}}
	a.nowFunc = func() time.Time { return testStart.Add(time.Hour) }
	if ans := call(t, a, "GET", "/sources", ""); ans.Body["sources"].([]any)[0].(map[string]any)["state"] != "denied" {
		t.Errorf("%+v", ans.Body)
	}
}
