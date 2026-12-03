package assistant

import (
	"context"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/prompts"
)

// The user's own reply or reaction in the source, reported by a connector as evidence (InboxThing.OwnerResponse,
// #21483). A connector used to say only "replied", and the item was filed whatever the reply said: "I'll send the
// draft tomorrow" left nothing open to remind the user. A reaction it did not report at all.
//
// Now, for an open "Needs you" item that no conversation handles and no suggestion waits on, the evidence is kept on
// the item (OwnerResponse) instead of filing it, and the settle pass (settleInbox) asks the triage model what it means
// (prompts/inbox/settled.md):
//
//   - replied: the response settles the request (an answer, the result, or for a reaction, an acknowledgment of a
//     request that asks for nothing more): filed done_by replied with a self_replied entry ("you replied" or "you
//     reacted");
//   - over: the matter is over for another reason: filed done_by manager;
//   - committed: the user took on more work: the item stays open and gets a to-do suggestion (SuggestTodo), which
//     the user confirms or dismisses as usual;
//   - open, or unclear: left alone.
//
// SettledOf keeps the evidence's Position once filed, so a hand reopen never files it again on the same response; a
// verdict that left it open is not asked again for the same Position (settleSeen). A connector that reports no
// evidence, and items in other tiers, keep the old behavior.

// deferOwnerReply says whether a "replied" thing for open should wait for the settle pass instead of filing open now
// (deferred), and keeps its evidence on the item when so; changed is true only when that evidence is new, since the
// connector reports the same reply on every collect. Under b.mu.
func (b *inboxBook) deferOwnerReply(open *InboxItem, t connector.InboxThing) (deferred, changed bool) {
	r := t.OwnerResponse
	if t.Done != connector.DoneReplied || r == nil || r.Kind != connectorwire.OwnerResponseReply || r.Position == "" ||
		!open.open() {
		return false, false
	}
	if held := open.OwnerResponse; held != nil && held.Position == r.Position && open.Tier == TierAction &&
		!conversationHandles(open) {
		// Once it is held, the settle pass owns it: a committed verdict leaves a to-do suggestion on the item, and
		// the repeat must not file it past that.
		return true, false
	}
	if !ownerResponseJudged(open) {
		return false, false
	}
	if r.Position == open.SettledOf {
		return true, false // filed on this reply once and reopened by hand: the same reply never files it again
	}
	return true, b.keepOwnerResponse(open, r)
}

// takeOwnerResponse records the evidence an ordinary (not done) move of open carries: a reaction is kept for the
// settle pass, and a move without one clears what the item held (the reaction was taken off, or new messages came
// after the user's reply). Under b.mu. true when the item changed.
func (b *inboxBook) takeOwnerResponse(open *InboxItem, t connector.InboxThing) bool {
	r := t.OwnerResponse
	if r == nil || r.Kind != connectorwire.OwnerResponseReaction || r.Position == "" {
		if open.OwnerResponse == nil {
			return false
		}
		b.roundWrite(open)
		open.OwnerResponse = nil
		return true
	}
	return b.keepOwnerResponse(open, r)
}

// keepOwnerResponse puts r on it when it is new. Under b.mu.
func (b *inboxBook) keepOwnerResponse(it *InboxItem, r *connectorwire.OwnerResponse) bool {
	if it.OwnerResponse != nil && *it.OwnerResponse == *r {
		return false
	}
	b.roundWrite(it)
	keep := *r
	keep.Text = clip(strings.TrimSpace(keep.Text), 1000)
	it.OwnerResponse = &keep
	return true
}

// ownerResponseJudged: an item whose evidence the settle pass judges rather than filing it on the report: open, "Needs
// you", not handled by a conversation, no suggestion waiting. Under b.mu.
func ownerResponseJudged(it *InboxItem) bool {
	return it.open() && it.Tier == TierAction && !it.handled() && currentSuggestion(it) == nil
}

// conversationHandles: a processing conversation (the AI twin) works on it; a suggestion alone does not count.
func conversationHandles(it *InboxItem) bool {
	if h := it.Handling; h != nil {
		switch h.State {
		case HandlingLooking, HandlingAgent, HandlingWaiting:
			return true
		}
	}
	return false
}

// ownerResponseCandidate: an item the settle pass should judge now. Under b.mu.
func ownerResponseCandidate(it *InboxItem) bool {
	r := it.OwnerResponse
	return r != nil && r.Position != "" && r.Position != it.SettledOf && !it.VisibilityExcluded && !it.externallyRouted() &&
		ownerResponseJudged(it)
}

// judgeOwnerResponse asks the triage model what the user's response means for one item: the write when it moved
// the item (filed, or a to-do offered), else nil.
func (s *Service) judgeOwnerResponse(ctx context.Context, it *InboxItem) *inboxWrite {
	ctx, cancel := context.WithTimeout(ctx, settleTimeout)
	defer cancel()
	b := &s.inbox
	allowed, visibilityErr := s.inboxVisibilityModelAllowed(ctx, it)
	if visibilityErr != nil {
		s.logf("inbox: judging the owner's response on %s: %v; again on the next pass", it.ID, visibilityErr)
		b.mu.Lock()
		b.settleAgain(it)
		b.mu.Unlock()
		return nil
	}
	if !allowed {
		return nil
	}
	b.mu.Lock()
	if !ownerResponseCandidate(it) || b.settleSeen[it.ID] == it.OwnerResponse.Position {
		b.mu.Unlock()
		return nil
	}
	r := *it.OwnerResponse
	title, summary, context := it.Title, it.Summary, it.Context
	b.mu.Unlock()

	line := prompts.InboxSettledLine{Mine: true, Text: r.Text, Reaction: r.Reaction, ReplyTo: r.On}
	if r.Kind == connectorwire.OwnerResponseReaction {
		line.Text = ""
	}
	if !r.At.IsZero() {
		line.At = r.At.In(s.location(ctx)).Format("01-02 15:04")
	}
	verdict, ok := s.askSettledVerdict(ctx, title, summary, context, []prompts.InboxSettledLine{line})
	if !ok {
		return nil // a failed call is asked again once settleEvery has passed
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if !ownerResponseCandidate(it) || *it.OwnerResponse != r {
		// Moved while the model was asked: the answer is for what it held then. The next pass looks again rather
		// than settleEvery later, which would leave a new reply unjudged for that long.
		s.logf("inbox: %s moved while its owner's response was judged; again on the next pass", it.ID)
		b.settleAgain(it)
		return nil
	}
	now := time.Now()
	w := beginWrite(it)
	switch verdict.state {
	case SettledReplied:
		b.settleOwnerResponse(it, r, verdict.why, now)
	case SettledOver:
		b.settleItem(it, SettledOver, verdict.why, "", r.Position, now)
		it.OwnerResponse = nil
	case settledCommitted:
		b.settleSeen[it.ID] = r.Position
		b.offerFollowUpTodo(it, cmpText(verdict.todo, r.Text, it.Summary), now)
	default:
		b.settleSeen[it.ID] = r.Position
		b.settle(w)
		return nil
	}
	b.settle(w)
	return w
}

// settleAgain lets the next settle pass take it again instead of after settleEvery. Under b.mu.
func (b *inboxBook) settleAgain(it *InboxItem) {
	delete(b.settleAsked, it.ID)
}

// settleOwnerResponse files it on the user's own reply or reaction. Under b.mu.
func (b *inboxBook) settleOwnerResponse(it *InboxItem, r connectorwire.OwnerResponse, why string, now time.Time) {
	if r.Kind != connectorwire.OwnerResponseReaction {
		b.settleItem(it, SettledReplied, why, r.Position, r.Position, now)
		it.OwnerResponse = nil
		return
	}
	l := b.userLang()
	b.chainAdd(it, InboxChainEntry{Kind: ChainSelfReplied, At: now.UTC(), Via: it.Source, Detail: why,
		Text: i18n.T(l, "assistant-inbox_chain.self_reacted", i18n.Args{"source": b.sourceName(it.Source)})})
	it.done(now, "replied")
	it.SettledOf = r.Position
	it.OwnerResponse = nil
}

// offerFollowUpTodo puts a to-do suggestion on it for the follow-up the user took on; nothing is created until they
// confirm it. Under b.mu.
func (b *inboxBook) offerFollowUpTodo(it *InboxItem, text string, now time.Time) {
	text = clip(oneLine(text), 200)
	if text == "" || currentSuggestion(it) != nil {
		return
	}
	it.SuggestSeq++
	it.Suggestion = &InboxSuggestion{Version: it.SuggestSeq, Kind: SuggestTodo, Text: text, At: now.UTC()}
	b.chainAdd(it, InboxChainEntry{Kind: ChainHandling, At: now.UTC(), Detail: text,
		Text: i18n.T(b.userLang(), "assistant-inbox_chain.suggested_todo")})
}

// cmpText is the first non-blank of texts.
func cmpText(texts ...string) string {
	for _, t := range texts {
		if t = strings.TrimSpace(t); t != "" {
			return t
		}
	}
	return ""
}
