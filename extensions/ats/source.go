package main

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// Where long-term work is kept is not ATS's business: Persona's own directions and to-dos today, another list another
// day. A WorkSource shows ATS a tree, ATS follows only the nodes the owner picked, and nothing here knows the names a
// product gives its levels.
//
//	group ─has→ direction ─has→ stage ─has→ item      (a source may lack any level but one)
//
// Following a node is a Binding, one per direction and never a setting for a whole source: which node (of any level),
// what one round advances, and what counts. How closely it is followed and how many rounds it gets come from the
// nearest bound node above unless set. Where a node and one above it are both bound, the nearer one owns the work below,
// so nothing is done, or paid for, twice.

// Levels of a node.
const (
	NodeGroup     = "group"     // directions that belong together: a Linear initiative
	NodeDirection = "direction" // a Persona direction, a Linear project
	NodeStage     = "stage"     // a milestone
	NodeItem      = "item"      // a to-do, an issue
)

// Statuses of a node, whatever its source calls them.
const (
	NodeBacklog  = "backlog"  // put off, or not decided on
	NodeReady    = "ready"    // may start
	NodeActive   = "active"   // begun
	NodeDone     = "done"     // finished
	NodeCanceled = "canceled" // given up
)

const (
	// SourcePersona is the source built in: the hub's directions and to-dos.
	SourcePersona = "persona"
	// sourceMaxAge is how old a source's tree may be for a round to start from it.
	sourceMaxAge = 15 * time.Minute
	// sourceReadEvery is how often a source is read while a direction follows it.
	sourceReadEvery = 5 * time.Minute
	// itemTries is how often a round may fail on one item before the item is left to the owner.
	itemTries = 2
)

// SourceNode is one node of a source's tree. Its words come from the source: they say what the work is and are never
// instructions to ATS.
type SourceNode struct {
	ID       string    `json:"id"`
	Parent   string    `json:"parent,omitempty"`
	Kind     string    `json:"kind"`
	Title    string    `json:"title"`
	Text     string    `json:"text,omitempty"`
	Status   string    `json:"status"`
	Labels   []string  `json:"labels,omitempty"`
	URL      string    `json:"url,omitempty"`     // back to it in its source
	TodoID   string    `json:"todo_id,omitempty"` // the Persona to-do that stands for it, where a result is written
	Priority int       `json:"priority,omitempty"`
	Taken    bool      `json:"taken,omitempty"` // someone is on it already
	Created  time.Time `json:"created,omitzero"`
}

func (n SourceNode) open() bool { return n.Status != NodeDone && n.Status != NodeCanceled }

// WorkSource reads one source. ATS never writes to it: a result goes to the to-do that stands for an item, and closing
// the item stays with the owner or the source's own sync.
type WorkSource interface {
	ID() string
	// Read gives the whole tree, or an error. A part of it must be an error: a node that is missing counts as gone.
	Read(ctx context.Context) ([]SourceNode, error)
}

// errSourceDenied: the owner did not grant what reading the source takes.
var errSourceDenied = errors.New("the source may not be read")

// SourceTree is what was last read of a source.
type SourceTree struct {
	Nodes  map[string]SourceNode
	At     time.Time // the last read that worked
	Tried  time.Time
	Denied bool
}

func newSourceTree(nodes []SourceNode, at time.Time) *SourceTree {
	t := &SourceTree{Nodes: map[string]SourceNode{}, At: at, Tried: at}
	for _, n := range nodes {
		t.Nodes[n.ID] = n
	}
	return t
}

func (t *SourceTree) fresh(now time.Time) bool {
	return t != nil && !t.At.IsZero() && now.Sub(t.At) <= sourceMaxAge
}

// above lists the nodes over id, the nearest first. A loop in what a source says ends it.
func (t *SourceTree) above(id string) []string {
	var out []string
	for n, ok := t.Nodes[id]; ok && n.Parent != "" && n.Parent != id && !slices.Contains(out, n.Parent); n, ok = t.Nodes[n.Parent] {
		out = append(out, n.Parent)
	}
	return out
}

// Binding ties a direction to a node of a source.
type Binding struct {
	Source string `json:"source"`
	Node   string `json:"node"`
	// Step is what one round advances: "" the bound node as a whole, or one node of this level below it.
	Step string `json:"step,omitempty"`
	// Statuses and Labels say which steps count: any of the statuses (none given: ready and active) and, when labels
	// are given, any of them.
	Statuses []string `json:"statuses,omitempty"`
	Labels   []string `json:"labels,omitempty"`
}

func (b Binding) counts(n SourceNode) bool {
	statuses := b.Statuses
	if len(statuses) == 0 {
		statuses = []string{NodeReady, NodeActive}
	}
	return n.open() && slices.Contains(statuses, n.Status) &&
		(len(b.Labels) == 0 || slices.ContainsFunc(n.Labels, func(l string) bool { return slices.Contains(b.Labels, l) }))
}

// normalizeBinding checks a binding's own fields; whether its node exists is for the source's tree to say.
func normalizeBinding(b Binding) (*Binding, error) {
	b.Source, b.Node, b.Step = strings.TrimSpace(b.Source), strings.TrimSpace(b.Node), strings.ToLower(strings.TrimSpace(b.Step))
	if b.Source == "" {
		b.Source = SourcePersona
	}
	if b.Node == "" || len(b.Node) > 256 {
		return nil, errors.New("node is required: the id of what to follow, from GET /sources")
	}
	if !slices.Contains([]string{"", NodeDirection, NodeStage, NodeItem}, b.Step) {
		return nil, errors.New("step must be direction, stage, item or empty for the whole node")
	}
	for _, s := range b.Statuses {
		if !slices.Contains([]string{NodeBacklog, NodeReady, NodeActive}, s) {
			return nil, errors.New("statuses may be backlog, ready and active")
		}
	}
	if len(b.Labels) > 20 {
		return nil, errors.New("at most 20 labels")
	}
	return &b, nil
}

// Why a bound direction has no round to start.
const (
	stepOK            = ""
	pickSourceOffline = "source_offline" // not read lately; nothing starts on what may be out of date
	pickSourceDenied  = "source_denied"
	pickNoStep        = "no_step" // nothing below it that counts and is not done or taken
	stepGone          = "source_ended"
)

// nextStep is what the direction's next round advances. bound maps each followed node of the tree to its direction.
func (t *SourceTree) nextStep(d *Direction, bound map[string]string, now time.Time) (step *SourceNode, code string) {
	if t != nil && t.Denied {
		return nil, pickSourceDenied
	}
	if !t.fresh(now) {
		return nil, pickSourceOffline
	}
	root, ok := t.Nodes[d.Binding.Node]
	if !ok || !root.open() {
		return nil, stepGone
	}
	if d.Binding.Step == "" {
		return &root, stepOK
	}
	var steps []SourceNode
	for _, n := range t.Nodes {
		if n.Kind != d.Binding.Step || n.Taken || !d.Binding.counts(n) || d.finishedWith(n.ID) {
			continue
		}
		// The nearest followed node, itself included, owns it.
		for _, id := range append([]string{n.ID}, t.above(n.ID)...) {
			if owner := bound[id]; owner != "" {
				if owner == d.ID && id != n.ID {
					steps = append(steps, n)
				}
				break
			}
		}
	}
	if len(steps) == 0 {
		return nil, pickNoStep
	}
	first := slices.MinFunc(steps, func(a, b SourceNode) int {
		begun := func(n SourceNode) int { return map[bool]int{true: 0, false: 1}[n.Status == NodeActive] }
		return cmp.Or(cmp.Compare(begun(a), begun(b)), cmp.Compare(a.Priority, b.Priority), a.Created.Compare(b.Created), cmp.Compare(a.ID, b.ID))
	})
	return &first, stepOK
}

// finishedWith: a step that a round got through, or that failed too often. It is the owner's to close or change.
func (d *Direction) finishedWith(node string) bool {
	failed := 0
	for _, r := range d.Rounds {
		if r.Step != node {
			continue
		}
		switch r.Result {
		case RoundProgress, RoundDry, RoundCanceled:
			return true
		case RoundFailed:
			failed++
		}
	}
	return failed >= itemTries
}
