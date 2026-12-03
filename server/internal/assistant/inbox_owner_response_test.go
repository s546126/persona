package assistant

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/ai"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/prompts"
)

// ownerModel triages every item as Needs you and answers the settle prompt with its current answer, keeping what that
// prompt was given.
type ownerModel struct {
	mu     sync.Mutex
	answer string
	inputs []string
	during func() // runs once while the settle prompt is being answered
}

func (m *ownerModel) set(answer string) {
	m.mu.Lock()
	m.answer = answer
	m.mu.Unlock()
}

func (m *ownerModel) asked() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.inputs...)
}

func newOwnerModel(t *testing.T, answer string) (*ownerModel, *ai.Client) {
	t.Helper()
	m := &ownerModel{answer: answer}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			System   string `json:"system"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		text := `{"handle":false,"reason":"示例"}`
		switch {
		case strings.Contains(in.System, "还要不要用户管"):
			m.mu.Lock()
			text = m.answer
			if len(in.Messages) > 0 {
				m.inputs = append(m.inputs, in.Messages[len(in.Messages)-1].Content)
			}
			during := m.during
			m.during = nil
			m.mu.Unlock()
			if during != nil {
				during()
			}
		case strings.Contains(in.System, "替用户分拣"):
			text = `{"tier":"action","summary":"Alice 问初稿","reason":"私聊"}`
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}})
	}))
	t.Cleanup(srv.Close)
	return m, modelAt(t, srv.URL)
}

// ownerThread is the conversation the tests' connector (source "example") reports, as larkx reports a direct chat.
const ownerThread = "chat:f1"

// evidenceAsk is the connector's thing for an incoming message at position last.
func evidenceAsk(at time.Time, last, text string) connector.InboxThing {
	t := genericThing(ownerThread, last, text)
	t.Kind, t.At = "dm", at
	return t
}

// openOwnerItem is the open item of ownerThread, nil when there is none.
func openOwnerItem(h *inboxHub) *InboxItem {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	for _, it := range h.inbox.items {
		if it.Source == "example" && it.Connector != nil && it.Connector.Thread == ownerThread && it.open() {
			return it
		}
	}
	return nil
}

// ownerHub has one open Needs you direct chat from a connector that reports owner evidence, at position 1.
func ownerHub(t *testing.T, answer string) (*inboxHub, *inboxConnector, *ownerModel, *InboxItem, time.Time) {
	t.Helper()
	m, model := newOwnerModel(t, answer)
	lark := &inboxConnector{}
	h, _ := admitHub(t, model, lark)
	at := time.Now().Add(-time.Minute)
	lark.things = []connector.InboxThing{evidenceAsk(at, "1", "初稿什么时候好？")}
	collectAndAdmit(h)
	waitTriage(h)
	it := openOwnerItem(h)
	if it == nil {
		t.Fatal("no item")
	}
	h.inbox.mu.Lock()
	tier := it.Tier
	h.inbox.mu.Unlock()
	if tier != TierAction {
		t.Fatalf("tier %q", tier)
	}
	return h, lark, m, it, at
}

// replied is the connector's report that the owner wrote the newest message: like larkx, with no last.
func replied(at time.Time, text, position string) connector.InboxThing {
	t := connector.InboxThing{Thread: ownerThread, Kind: "dm", Done: connector.DoneReplied, Why: "示例：你后来回复了"}
	t.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReply, Text: text, Position: position}
	return t
}

func reacted(at time.Time, reaction string) connector.InboxThing {
	t := evidenceAsk(at, "1", "初稿什么时候好？")
	t.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReaction, Reaction: reaction, On: "m1",
		Position: "reaction:m1:" + reaction}
	return t
}

func lastEntry(h *inboxHub, it *InboxItem) InboxChainEntry {
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	return it.Chain[len(it.Chain)-1]
}

// A reply that takes on more work keeps the item open and offers a to-do; nothing is created by itself.
func TestOwnerReplyPromisingWorkKeepsTheItemOpen(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"committed","reason":"答应明天","todo":"明天把初稿发给 Alice"}`)
	lark.things = []connector.InboxThing{replied(at, "明天发你", "2")}
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	open, kept := it.open(), it.OwnerResponse != nil
	h.inbox.mu.Unlock()
	if !open || !kept {
		t.Fatalf("a reported reply filed the item before it was judged: open %v, evidence %v", open, kept)
	}
	h.settleAndWait()
	h.inbox.mu.Lock()
	g, open := currentSuggestion(it), it.open()
	h.inbox.mu.Unlock()
	if !open || g == nil || g.Kind != SuggestTodo || g.Text != "明天把初稿发给 Alice" {
		t.Fatalf("open %v, suggestion %+v", open, g)
	}
	if e := lastEntry(h, it); e.Kind != ChainHandling || e.Text != "助手建议加一个待办" {
		t.Fatalf("chain %+v", e)
	}
	if in := m.asked(); len(in) != 1 || !strings.Contains(in[0], "我：明天发你") {
		t.Fatalf("settle input %q", in)
	}
	h.inbox.mu.Lock()
	agent := it.Agent
	h.inbox.mu.Unlock()
	if agent != nil && agent.TodoID != "" {
		t.Fatalf("a to-do was created without the owner: %+v", agent)
	}

	// The connector reports the same reply on every collect: the offered to-do keeps the item open.
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	h.inbox.settleAsked = map[string]time.Time{}
	h.inbox.mu.Unlock()
	h.settleAndWait()
	h.inbox.mu.Lock()
	g, open = currentSuggestion(it), it.open()
	h.inbox.mu.Unlock()
	if !open || g == nil || g.Kind != SuggestTodo || len(m.asked()) != 1 {
		t.Fatalf("the same reply again filed or re-asked a committed item: open %v, suggestion %+v, asks %d", open, g,
			len(m.asked()))
	}
}

// The connector reports a held reply again on every collect: only new evidence changes the item, so an unchanged one
// is not written or announced again.
func TestOwnerReplyReportedAgainChangesNothing(t *testing.T) {
	h, lark, _, it, at := ownerHub(t, `{"state":"open","reason":"示例"}`)
	again := replied(at, "明天发你", "2")
	lark.things = []connector.InboxThing{again}
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	defer h.inbox.mu.Unlock()
	if it.OwnerResponse == nil {
		t.Fatal("the reply was not held")
	}
	if changed := h.inbox.applyConnector("example", "", []connector.InboxThing{again}, time.Now()); len(changed) != 0 {
		t.Fatalf("the same reply changed %d items", len(changed))
	}
	if !it.open() {
		t.Fatal("the same reply filed the item")
	}
}

// An item that moved while the model judged its owner's response is judged again on the next pass, not settleEvery
// later.
func TestOwnerResponseMovedWhileJudgedIsAskedAgainNextPass(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"committed","reason":"答应明天","todo":"明天把初稿发给 Alice"}`)
	lark.things = []connector.InboxThing{replied(at, "明天发你", "2")}
	collectAndAdmit(h)
	m.mu.Lock()
	m.during = func() {
		h.inbox.mu.Lock()
		it.OwnerResponse = &connectorwire.OwnerResponse{Kind: connectorwire.OwnerResponseReply, Text: "明天发你，最晚后天",
			Position: "3"}
		h.inbox.mu.Unlock()
	}
	m.mu.Unlock()
	h.settleAndWait()
	h.inbox.mu.Lock()
	g := currentSuggestion(it)
	h.inbox.mu.Unlock()
	if g != nil || len(m.asked()) != 1 {
		t.Fatalf("an answer for evidence that moved was used: suggestion %+v, asks %d", g, len(m.asked()))
	}
	h.settleAndWait()
	h.inbox.mu.Lock()
	g, open := currentSuggestion(it), it.open()
	h.inbox.mu.Unlock()
	if in := m.asked(); len(in) != 2 || !strings.Contains(in[1], "最晚后天") || !open || g == nil || g.Kind != SuggestTodo {
		t.Fatalf("not judged again on the next pass: asks %q, open %v, suggestion %+v", in, open, g)
	}
}

// A reply that resolves the request files it as replied; reopened by hand, the same reply never files it again or
// asks again, and a newer reply is judged.
func TestOwnerReplyThatResolvesFilesAndStaysReopened(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"replied","reason":"已答复"}`)
	lark.things = []connector.InboxThing{replied(at, "下午三点给你", "2")}
	collectAndAdmit(h)
	h.settleAndWait()
	h.inbox.mu.Lock()
	open, by, of := it.open(), it.DoneBy, it.SettledOf
	h.inbox.mu.Unlock()
	if open || by != "replied" || of != "2" {
		t.Fatalf("open %v, by %q, settled_of %q", open, by, of)
	}
	if e := lastEntry(h, it); e.Kind != ChainSelfReplied || e.Detail != "已答复" {
		t.Fatalf("chain %+v", e)
	}

	if code, _ := inboxCall(t, h.routes(), "POST", "/api/v1/inbox/"+it.ID+"/done", `{"done":false}`); code != 200 {
		t.Fatal(code)
	}
	collectAndAdmit(h) // the connector reports the same reply again
	h.inbox.mu.Lock()
	h.inbox.settleAsked = map[string]time.Time{}
	h.inbox.mu.Unlock()
	h.settleAndWait()
	h.inbox.mu.Lock()
	open = it.open()
	h.inbox.mu.Unlock()
	if !open || len(m.asked()) != 1 {
		t.Fatalf("moved back, then filed or asked again on the same reply: open %v, asks %d", open, len(m.asked()))
	}

	lark.things = []connector.InboxThing{replied(at, "已经发你了", "3")}
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	h.inbox.settleAsked = map[string]time.Time{}
	h.inbox.mu.Unlock()
	h.settleAndWait()
	h.inbox.mu.Lock()
	open, of = it.open(), it.SettledOf
	h.inbox.mu.Unlock()
	if open || of != "3" {
		t.Fatalf("a newer reply: open %v, settled_of %q", open, of)
	}
}

// The owner's reaction to a request that only asks for acknowledgment files it and says so.
func TestOwnerReactionAcknowledgesTheRequest(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"replied","reason":"已确认"}`)
	lark.things = []connector.InboxThing{reacted(at, "OK")}
	collectAndAdmit(h)
	h.settleAndWait()
	h.inbox.mu.Lock()
	open, by, of := it.open(), it.DoneBy, it.SettledOf
	h.inbox.mu.Unlock()
	if open || by != "replied" || of != "reaction:m1:OK" {
		t.Fatalf("open %v, by %q, settled_of %q", open, by, of)
	}
	if e := lastEntry(h, it); e.Kind != ChainSelfReplied || e.Text != "你在Example里点了表情确认" || e.Detail != "已确认" {
		t.Fatalf("chain %+v", e)
	}
	if in := m.asked(); len(in) != 1 || !strings.Contains(in[0], "我：（给 m1 点了表情「OK」）") {
		t.Fatalf("settle input %q", in)
	}

	// A newer request after the acknowledged one surfaces as its own item.
	lark.things = []connector.InboxThing{evidenceAsk(time.Now(), "2", "还有一件事")}
	collectAndAdmit(h)
	if next := openOwnerItem(h); next == nil || next == it {
		t.Fatalf("a newer request did not surface: %+v", next)
	}
}

// A reaction to a request that needs more than an acknowledgment leaves it open and is not asked about again; a
// reaction taken off clears the evidence.
func TestOwnerReactionToARealRequestStaysOpen(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"open","reason":"还要初稿"}`)
	lark.things = []connector.InboxThing{reacted(at, "THUMBSUP")}
	collectAndAdmit(h)
	h.settleAndWait()
	h.inbox.mu.Lock()
	h.inbox.settleAsked = map[string]time.Time{}
	h.inbox.mu.Unlock()
	h.settleAndWait()
	h.inbox.mu.Lock()
	open, g := it.open(), currentSuggestion(it)
	h.inbox.mu.Unlock()
	if !open || g != nil || len(m.asked()) != 1 {
		t.Fatalf("open %v, suggestion %+v, asks %d", open, g, len(m.asked()))
	}
	lark.things = []connector.InboxThing{evidenceAsk(at, "1", "初稿什么时候好？")}
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	kept := it.OwnerResponse
	h.inbox.mu.Unlock()
	if kept != nil {
		t.Fatalf("a reaction taken off is still evidence: %+v", kept)
	}
}

// A connector that reports no evidence, and an item that is not Needs you, keep the old filing on "replied".
func TestOwnerReplyWithoutEvidenceFilesAsBefore(t *testing.T) {
	h, lark, m, it, at := ownerHub(t, `{"state":"open"}`)
	done := replied(at, "", "")
	done.OwnerResponse = nil
	lark.things = []connector.InboxThing{done}
	collectAndAdmit(h)
	h.inbox.mu.Lock()
	open, by := it.open(), it.DoneBy
	h.inbox.mu.Unlock()
	if open || by != "replied" || len(m.asked()) != 0 {
		t.Fatalf("open %v, by %q, asks %d", open, by, len(m.asked()))
	}

	h2, lark2, m2, it2, at2 := ownerHub(t, `{"state":"open"}`)
	h2.inbox.mu.Lock()
	it2.Tier = TierFYI
	h2.inbox.mu.Unlock()
	lark2.things = []connector.InboxThing{replied(at2, "好的", "2")}
	collectAndAdmit(h2)
	h2.inbox.mu.Lock()
	open = it2.open()
	h2.inbox.mu.Unlock()
	if open || len(m2.asked()) != 0 {
		t.Fatalf("an FYI item waited for judgment: open %v, asks %d", open, len(m2.asked()))
	}
}

// What the settle model reads of a reaction, in each language (testdata/prompts/inbox_settled.reaction.*.golden).
func TestGoldenInboxSettledReaction(t *testing.T) {
	for _, lang := range []string{"", "English", "日本語"} {
		name := "inbox_settled.reaction.user"
		switch lang {
		case "English":
			name += ".en"
		case "日本語":
			name += ".ja"
		}
		golden(t, name, prompts.RenderInboxSettledInput(prompts.InboxSettledInput{Language: lang, Title: "示例：请确认", Summary: "丙请你确认收到",
			Context: "[11-10 09:05] 丙：收到请回复 (id=m1051)",
			Later: []prompts.InboxSettledLine{{At: "11-10 09:20", Mine: true, Reaction: "OK", ReplyTo: "m1051"},
				{Mine: true, Text: "明天发你"}}}))
	}
}
