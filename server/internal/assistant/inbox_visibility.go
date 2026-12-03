package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/identity"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/proto"
)

func inboxVisibilitySource(cfg *assistantwire.InboxVisibilityConfig, source string) bool {
	return cfg.AppliesTo(source)
}

// inboxVisibilityMatch evaluates only stored metadata. Explicit ids match groups and direct chats; the direct-chat
// switch fails closed when a Lark item has no verifiable type. Non-Lark sources are untouched unless named explicitly.
func inboxVisibilityMatch(it *InboxItem, cfg *assistantwire.InboxVisibilityConfig) bool {
	if it == nil || !inboxVisibilitySource(cfg, it.Source) {
		return false
	}
	chatID, direct, known := "", false, false
	ambiguous := false
	if it.Lark != nil {
		chatID, direct, known = strings.TrimSpace(it.Lark.FeedID), !it.Lark.IsGroup, true
	} else if it.Connector != nil {
		for _, tag := range it.Connector.Tags {
			if tag.Key != connector.TagChat {
				continue
			}
			id := strings.TrimSpace(tag.Value)
			if chatID == "" {
				chatID = id
			} else if id != chatID {
				ambiguous = true
			}
			ambiguous = ambiguous || id == ""
		}
		switch it.Kind {
		case "dm", "bot":
			direct, known = true, true
		case "group", "mention", connectorwire.OwnerPromiseKind:
			known = true
		}
	}
	if (chatID == "" || ambiguous) && (cfg.DirectChats || len(cfg.Chats) > 0) {
		// Empty, whitespace-only or conflicting chat tags cannot prove that the row is outside either boundary.
		return true
	}
	for _, excluded := range cfg.Chats {
		if chatID != "" && strings.TrimSpace(excluded) == strings.TrimSpace(chatID) {
			return true
		}
	}
	return cfg.DirectChats && (!known || direct)
}

func inboxVisibilityExcluded(it *InboxItem, cfg *assistantwire.InboxVisibilityConfig) bool {
	return it != nil && (it.VisibilityExcluded || inboxVisibilityMatch(it, cfg))
}

// inboxVisibilityThingItem gives pre-admission batches the same metadata-only decision as stored items. No body or
// connector call is needed: migrated Lark blocks, generic chat tags/kind and the legacy chat:<feed> thread are enough.
func inboxVisibilityThingItem(source string, t connector.InboxThing) *InboxItem {
	it := &InboxItem{Source: source}
	fillConnectorItem(it, t)
	if t.Extra != nil && t.Extra.HasBlock() {
		setBlocks(it, t.Extra)
	}
	if it.Lark == nil && source == migratedConnectorID {
		if feed, ok := larkChatFeed(t.Thread); ok {
			it.Lark = &InboxLark{FeedID: feed, IsGroup: t.Kind == KindGroup || t.Kind == KindMention}
		}
	}
	return it
}

// inboxVisibilityBatchAllowed runs before pre-admission grouping can call its model, group tool, fallback or append.
// The fresh configuration is returned so candidate events from the same batch can be filtered with the same snapshot.
func (s *Service) inboxVisibilityBatchAllowed(ctx context.Context, source string, t connector.InboxThing) (assistantwire.InboxConfig, bool) {
	cfg, err := s.inboxConfigFresh(ctx)
	if err != nil {
		return assistantwire.InboxConfig{}, false
	}
	if inboxVisibilityExcluded(inboxVisibilityThingItem(source, t), cfg.Visibility) {
		s.quarantineInboxVisibility(ctx, cfg.Visibility)
		return cfg, false
	}
	return cfg, true
}

// inboxVisibilityWithMembersExcludedLocked also treats a survivor as excluded when any hidden merged member is
// excluded. Otherwise an old mixed merge could keep feeding private member text to triage, drafting and title models.
// The caller holds inbox.mu; the visited set also makes malformed historical merge cycles fail without recursing forever.
func inboxVisibilityWithMembersExcludedLocked(b *inboxBook, it *InboxItem, cfg *assistantwire.InboxVisibilityConfig) bool {
	if it == nil {
		return false
	}
	if stored := b.items[it.ID]; stored != nil {
		it = stored
	}
	visiting := map[*InboxItem]bool{}
	var excluded func(*InboxItem) bool
	excluded = func(current *InboxItem) bool {
		if current == nil || visiting[current] {
			return false
		}
		if inboxVisibilityExcluded(current, cfg) {
			return true
		}
		visiting[current] = true
		defer delete(visiting, current)
		for _, ref := range current.MergedFrom {
			member := b.items[ref.ID]
			if member != nil && member.MergedInto == current.ID && excluded(member) {
				return true
			}
		}
		for _, ref := range current.VisibilityContentRefs {
			member := b.items[ref.ID]
			if member == nil {
				// The survivor still holds the contributor's text. A selected source whose metadata row was purged cannot
				// prove that retained text is outside the active boundary.
				if cfg != nil && (cfg.DirectChats || len(cfg.Chats) > 0) && cfg.AppliesTo(ref.Source) {
					return true
				}
				continue
			}
			if excluded(member) {
				return true
			}
		}
		return false
	}
	return excluded(it)
}

// inboxVisibilityProviderAllowed requires positive provider support before any selected source's content reaches a
// model. The two Lark providers implement the boundary; every other source must declare it through the extension
// manager. This also protects transient dry-run items, which have no stored quarantine marker.
func (s *Service) inboxVisibilityProviderAllowed(cfg *assistantwire.InboxVisibilityConfig, source string) bool {
	if cfg == nil || !cfg.DirectChats && len(cfg.Chats) == 0 || !cfg.AppliesTo(source) {
		return true
	}
	if source == "lark" || source == "larkcli" {
		return true
	}
	provider, ok := s.ext.(interface{ InboxVisibilityProvider(string) bool })
	return ok && provider.InboxVisibilityProvider(source)
}

// inboxVisibilityModelAllowed authorizes one item immediately before any model prompt is built from its content.
// The display cache is not an authorization input. Existing items are quarantined in the same pass; callers handling
// a not-yet-admitted item persist the excluded verdict themselves. A configuration error never permits a model read.
func (s *Service) inboxVisibilityModelAllowed(ctx context.Context, it *InboxItem) (bool, error) {
	cfg, err := s.inboxConfigFresh(ctx)
	if err != nil {
		return false, err
	}
	b := &s.inbox
	b.mu.Lock()
	source := ""
	if it != nil {
		if stored := b.items[it.ID]; stored != nil {
			source = stored.Source
		} else {
			source = it.Source
		}
	}
	excluded := inboxVisibilityWithMembersExcludedLocked(b, it, cfg.Visibility)
	b.mu.Unlock()
	if !s.inboxVisibilityProviderAllowed(cfg.Visibility, source) || excluded {
		s.quarantineInboxVisibility(ctx, cfg.Visibility)
		return false, nil
	}
	return true, nil
}

// inboxVisibilityToolRefusal is the manager-side veto for an explicitly listed target or a read an older provider
// cannot authorize. A provider declaring CapInboxVisibility performs the positive group-type preflight itself; without
// that declaration the all-direct-chats switch fails closed instead of guessing from an unverifiable chat id.
func (s *Service) inboxVisibilityToolRefusal(ctx context.Context, machine, session, origin, name string, args json.RawMessage) (proto.ToolResult, bool) {
	if !s.isInboxModelCall(ctx, machine, session, origin) {
		return proto.ToolResult{}, false
	}
	source, kind := "", ""
	generic := false
	switch name {
	case "lark_messages":
		source, kind = "lark", "messages"
	case "lark_search":
		source, kind = "lark", "search"
	case "lark_chats":
		source, kind = "lark", "chats"
	case "larkcli_messages":
		source, kind = "larkcli", "messages"
	case "larkcli_search":
		source, kind = "larkcli", "search"
	case "larkcli_chats":
		source, kind = "larkcli", "chats"
	default:
		resolve, ok := s.ext.(interface{ InboxVisibilitySource(string) (string, bool) })
		if !ok {
			return proto.ToolResult{}, false
		}
		source, ok = resolve.InboxVisibilitySource(name)
		if !ok || source == "" {
			return proto.ToolResult{}, false
		}
		generic = true
	}
	denied := func() (proto.ToolResult, bool) {
		return proto.TextResult("This chat is excluded from AI and knowledge-base reads.", true), true
	}
	// This is an authorization read, not a display read: a newly enabled boundary cannot wait for the cache to expire.
	fullCfg, err := s.inboxConfigFresh(ctx)
	if err != nil {
		return denied()
	}
	cfg := fullCfg.Visibility
	if cfg == nil || !cfg.DirectChats && len(cfg.Chats) == 0 {
		return proto.ToolResult{}, false
	}
	if !inboxVisibilitySource(cfg, source) {
		return proto.ToolResult{}, false
	}
	preflight, ok := s.ext.(interface{ InboxVisibilityPreflight(string) bool })
	providerChecks := ok && preflight.InboxVisibilityPreflight(name)
	if generic {
		// Arbitrary connector ids are supported by visibility.sources. A provider without the positive preflight
		// capability cannot prove that its response omitted an excluded body, whatever its tool is named. A capable
		// provider owns its source-specific argument schema; global search remains unavailable in either case.
		if strings.HasSuffix(name, "_search") || !providerChecks {
			return denied()
		}
		return proto.ToolResult{}, false
	}
	if kind == "search" {
		// Result-level filtering cannot prove that a global search omitted an excluded body.
		return denied()
	}
	var target struct {
		ChatID string `json:"chat_id"`
		Chat   string `json:"chat"`
		FeedID string `json:"feed_id"`
		Thread string `json:"thread"`
		Filter string `json:"filter"`
	}
	if len(args) == 0 || json.Unmarshal(args, &target) != nil {
		return denied()
	}
	if kind == "chats" {
		switch strings.TrimSpace(target.Filter) {
		case "", "recent", "unread":
			// An older provider's list can include an explicitly excluded preview, and cannot establish that every row
			// is a group. Without a provider-side preflight, no chat-list response is authorized under either control.
			if !providerChecks {
				return denied()
			}
			return proto.ToolResult{}, false
		case "at_me":
			// This mode is implemented by a body-returning message search on older providers. The current provider
			// contract disables it whenever either visibility control is on.
			return denied()
		default:
			if !providerChecks {
				return denied()
			}
			return proto.ToolResult{}, false
		}
	}
	if strings.TrimSpace(target.Thread) != "" {
		// Lark runners prefer thread over chat_id when both are supplied. The allowed chat_id is not evidence about
		// the thread, whose own chat cannot be verified before its bodies are returned.
		return denied()
	}
	chatID := strings.TrimSpace(target.ChatID)
	if chatID == "" {
		chatID = strings.TrimSpace(target.Chat)
	}
	if chatID == "" {
		chatID = strings.TrimSpace(target.FeedID)
	}
	if chatID == "" {
		return denied()
	}
	for _, excluded := range cfg.Chats {
		if chatID == strings.TrimSpace(excluded) {
			return denied()
		}
	}
	if cfg.DirectChats && !providerChecks {
		return denied()
	}
	return proto.ToolResult{}, false
}

// quarantineInboxVisibility makes the source boundary retroactive without deleting content or sent-attempt audit.
// The persistent marker also closes old suggestions and direct confirmation calls, including if a source later
// redelivers the same stored item. A matched item's unfinished handling returns to the owner in the same pass.
func (s *Service) quarantineInboxVisibility(ctx context.Context, cfg *assistantwire.InboxVisibilityConfig) {
	b := &s.inbox
	b.mu.Lock()
	var writes []*inboxWrite
	now := time.Now()
	for _, it := range b.items {
		if !inboxVisibilityWithMembersExcludedLocked(b, it, cfg) {
			continue
		}
		active, pending := inboxAgentReleaseState(it)
		if it.VisibilityExcluded && !active && !pending {
			continue
		}
		w := beginWrite(it)
		it.VisibilityExcluded = true
		if active {
			b.setHandling(it, HandlingDone, "", now)
			b.chainAdd(it, InboxChainEntry{Kind: ChainConcluded, At: now.UTC(), Text: i18n.T(b.userLang(), "assistant-inbox_agent.never")})
		}
		if a := it.Agent; a != nil {
			a.Pending, a.Wake, a.Back, a.RetryAfter = nil, false, "", nil
			a.DeferredAt, a.WakeSlot = nil, false
			// Detach a live handling session as well as releasing its queue state. Its later tool calls can no longer
			// find this item, while the origin-based outbound policy remains fail closed.
			a.MachineID, a.SessionID = "", ""
			if it.Handling != nil {
				it.Handling.MachineID, it.Handling.SessionID = "", ""
			}
		}
		b.settle(w)
		writes = append(writes, w)
	}
	b.mu.Unlock()
	s.saveWrites(ctx, writes, "the chat visibility quarantine")
}

func outboundChannelFamily(channel string) string {
	switch strings.TrimSpace(channel) {
	case "larkcli", "lark":
		return "lark"
	default:
		return strings.TrimSpace(channel)
	}
}

// lookupInboxReplyPreview returns a bounded single-line preview for replyTo in
// target from open, non-excluded inbox items matching channel's family,
// enforcing visCfg fail-closed and breaking ties deterministically by
// UpdatedAt descending, then ID ascending.
func (s *Service) lookupInboxReplyPreview(channel, target, replyTo string, visCfg *assistantwire.InboxVisibilityConfig) string {
	if target == "" || replyTo == "" {
		return ""
	}
	wantFamily := outboundChannelFamily(channel)
	b := &s.inbox
	b.mu.Lock()
	defer b.mu.Unlock()
	var (
		bestPreview string
		bestAt      time.Time
		bestID      string
		found       bool
	)
	for _, it := range b.items {
		if it == nil || !it.open() {
			continue
		}
		if outboundChannelFamily(it.Source) != wantFamily {
			continue
		}
		if inboxVisibilityWithMembersExcludedLocked(b, it, visCfg) {
			continue
		}
		sameTarget := false
		if it.Lark != nil && strings.TrimSpace(it.Lark.FeedID) == target {
			sameTarget = true
		} else if it.Connector != nil && messageTarget(it.Connector.Thread) == target {
			sameTarget = true
		}
		if !sameTarget {
			continue
		}
		sameMsg := strings.TrimSpace(it.Last) == replyTo || (it.Lark != nil && strings.TrimSpace(it.Lark.ReplyTo) == replyTo)
		if !sameMsg {
			continue
		}
		preview := sanitizeOutboundDisplay(it.Summary, maxOutboundReplyPreviewRunes)
		if preview == "" {
			if ctxLines := strings.Split(strings.TrimSpace(it.Context), "\n"); len(ctxLines) > 0 {
				preview = sanitizeOutboundDisplay(ctxLines[len(ctxLines)-1], maxOutboundReplyPreviewRunes)
			}
		}
		if preview == "" {
			continue
		}
		if !found || it.UpdatedAt.After(bestAt) || (it.UpdatedAt.Equal(bestAt) && it.ID < bestID) {
			bestPreview, bestAt, bestID, found = preview, it.UpdatedAt, it.ID, true
		}
	}
	return bestPreview
}

// ownerStyleTargetLocked captures the conversation coordinates for an inbox item
// while the caller holds b.mu (takes b.srcMu inside kbChatOf, never disk or DB).
func (b *inboxBook) ownerStyleTargetLocked(it *InboxItem) ownerStyleTarget {
	if it == nil {
		return ownerStyleTarget{}
	}
	kbChat := b.kbChatOf(it)
	itemID := strings.TrimSpace(it.ID)
	todoID := ""
	if it.Agent != nil {
		todoID = strings.TrimSpace(it.Agent.TodoID)
	}
	switch {
	case it.Lark != nil && strings.TrimSpace(it.Lark.FeedID) != "":
		src := strings.TrimSpace(it.Source)
		if src == "" {
			src = "lark"
		}
		return ownerStyleTarget{source: src, conversation: strings.TrimSpace(it.Lark.FeedID), kbChat: kbChat, itemID: itemID, todoID: todoID}
	case it.Mail != nil && strings.TrimSpace(it.Mail.AccountID) != "" && strings.TrimSpace(it.Mail.From.Email) != "":
		conv := strings.TrimSpace(it.Mail.AccountID) + "-" + strings.ToLower(strings.TrimSpace(it.Mail.From.Email))
		return ownerStyleTarget{source: "mail", conversation: conv, kbChat: kbChat, itemID: itemID, todoID: todoID}
	case it.Connector != nil:
		src := strings.TrimSpace(it.Source)
		conv := ""
		if src == "larkcli" {
			conv = messageTarget(it.Connector.Thread)
		} else if src == migratedConnectorID {
			if feed, ok := larkChatFeed(it.Connector.Thread); ok {
				conv = feed
			}
		}
		if conv == "" {
			for _, tag := range it.Connector.Tags {
				if tag.Key == connector.TagChat && strings.TrimSpace(tag.Value) != "" {
					conv = strings.TrimSpace(tag.Value)
					break
				}
			}
		}
		if conv == "" {
			conv = strings.TrimSpace(it.Connector.Thread)
		}
		return ownerStyleTarget{source: src, conversation: conv, kbChat: kbChat, itemID: itemID, todoID: todoID}
	default:
		return ownerStyleTarget{kbChat: kbChat, itemID: itemID, todoID: todoID}
	}
}

type ownerStyleSessionRef struct {
	machine string
	session string
}

// inboxConversationVisibilityExcluded reports whether any stored inbox item for
// the conversation (or any item in its bidirectional MergedInto/MergedFrom/
// VisibilityContentRefs connected component) is quarantined by VisibilityExcluded,
// excluded by visCfg, active in a "Just me" private turn, or linked to a session/Todo/
// agent in an isolated/redacting space. Fails closed if inbox, noted-space, or todo
// state cannot be read.
func (s *Service) inboxConversationVisibilityExcluded(ctx context.Context, target ownerStyleTarget, chats []*kb.Chat, targetIDs map[string]bool, visCfg *assistantwire.InboxVisibilityConfig) bool {
	if err := s.inboxReady(ctx); err != nil {
		// Fail closed on cold-start or DB read error so persisted quarantine markers are never bypassed.
		return true
	}
	todoIDs := map[string]bool{}
	if tid := strings.TrimSpace(target.todoID); tid != "" {
		todoIDs[tid] = true
	}
	sessions := map[ownerStyleSessionRef]bool{}

	b := &s.inbox
	b.mu.Lock()
	wantFamily := outboundChannelFamily(target.source)
	if isLarkFamilySource(target.source) {
		wantFamily = "lark"
	}
	var seeds []*InboxItem
	if target.itemID != "" {
		if it := b.items[target.itemID]; it != nil {
			seeds = append(seeds, it)
		}
	}
	for _, it := range b.items {
		if it == nil {
			continue
		}
		if !ownerStyleItemMatchesConversation(it, wantFamily, chats, targetIDs) {
			continue
		}
		seeds = append(seeds, it)
	}

	// Traverse the entire bidirectional merge connected component (MergedInto, MergedFrom,
	// VisibilityContentRefs) so hidden members/survivors cannot mask quarantine, "Just me"
	// sessions, or isolated-space Todos.
	visited := map[string]bool{}
	excluded := false
	for _, seed := range seeds {
		if collectOwnerStyleComponentLocked(b, seed, chats, visCfg, visited, todoIDs, sessions) {
			excluded = true
			break
		}
	}
	b.mu.Unlock()
	if excluded {
		return true
	}

	for ref := range sessions {
		if s.ownerStyleSessionBlocked(ctx, ref.machine, ref.session) {
			return true
		}
	}
	for todoID := range todoIDs {
		t, ok, err := s.todo(ctx, todoID)
		if err != nil {
			// Unknown todo space policy fails closed.
			return true
		}
		if ok && s.ownerStyleTodoBlocked(ctx, t) {
			return true
		}
	}
	return false
}

// collectOwnerStyleComponentLocked walks the full bidirectional merge component
// starting at seed under b.mu, returning true immediately if any node is excluded.
func collectOwnerStyleComponentLocked(
	b *inboxBook,
	seed *InboxItem,
	chats []*kb.Chat,
	visCfg *assistantwire.InboxVisibilityConfig,
	visited map[string]bool,
	todoIDs map[string]bool,
	sessions map[ownerStyleSessionRef]bool,
) bool {
	if seed == nil {
		return false
	}
	queue := []*InboxItem{seed}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil || visited[cur.ID] {
			continue
		}
		visited[cur.ID] = true
		if inboxVisibilityWithMembersExcludedLocked(b, cur, visCfg) {
			return true
		}
		if ownerStyleVisibilityApplies(visCfg, cur.Source, chats) && visCfg.DirectChats {
			if (cur.Lark != nil && !cur.Lark.IsGroup) || cur.Kind == KindDM || cur.Kind == KindBot {
				return true
			}
		}
		if cur.Agent != nil {
			if tid := strings.TrimSpace(cur.Agent.TodoID); tid != "" {
				todoIDs[tid] = true
			}
			if sid := strings.TrimSpace(cur.Agent.SessionID); sid != "" {
				sessions[ownerStyleSessionRef{machine: strings.TrimSpace(cur.Agent.MachineID), session: sid}] = true
			}
		}
		if cur.Handling != nil {
			if sid := strings.TrimSpace(cur.Handling.SessionID); sid != "" {
				sessions[ownerStyleSessionRef{machine: strings.TrimSpace(cur.Handling.MachineID), session: sid}] = true
			}
		}
		if cur.MergedInto != "" {
			if parent := b.items[cur.MergedInto]; parent != nil && !visited[parent.ID] {
				queue = append(queue, parent)
			}
		}
		for _, ref := range cur.MergedFrom {
			if member := b.items[ref.ID]; member != nil && !visited[member.ID] {
				queue = append(queue, member)
			}
		}
		for _, ref := range cur.VisibilityContentRefs {
			if member := b.items[ref.ID]; member != nil && !visited[member.ID] {
				queue = append(queue, member)
			}
		}
	}
	return false
}

// ownerStyleSessionBlocked reports whether session sid is in an active "Just me"
// private turn or belongs to an isolated/redacting track (failing closed on store errors).
func (s *Service) ownerStyleSessionBlocked(ctx context.Context, hintMachine, sid string) bool {
	sid = strings.TrimSpace(sid)
	if sid == "" {
		return false
	}
	hintMachine = strings.TrimSpace(hintMachine)
	if s.sessionSpacePolicyBlocked(ctx, hintMachine, sid) {
		return true
	}
	cfg := s.settings(ctx)
	seenMachine := map[string]bool{}
	checkJustMe := func(m string) bool {
		m = s.canonical(strings.TrimSpace(m))
		if m == "" || seenMachine[m] {
			return false
		}
		seenMachine[m] = true
		return s.justMeNow(m, sid)
	}
	if checkJustMe(hintMachine) || checkJustMe(cfg.MachineID) || checkJustMe(cfg.mainRouteMachine()) || checkJustMe(s.conversationMachine(ctx, sid, "")) {
		return true
	}
	for _, d := range s.devices(ctx) {
		if checkJustMe(d.ID) {
			return true
		}
	}
	noted, err := s.readNotedSpaces(ctx, []string{sid})
	if err != nil {
		return true
	}
	if sp := noted[sid]; sp != "" {
		if pol := s.trackPolicy(ctx, sp); pol.ConfirmOutbound || pol.Redact {
			return true
		}
	}
	return false
}

// ownerStyleTodoBlocked mirrors visual_evidence.go:askPolicyBlocked across the Todo's
// own spaces, origin, supervisor, and all bound agents (including Cwd-derived spaces,
// "Just me" turns, and noted conversation spaces; store errors fail closed).
func (s *Service) ownerStyleTodoBlocked(ctx context.Context, t Todo) bool {
	hintMachine := lastAgent(t).MachineID
	if s.todoPolicyBlocked(ctx, hintMachine, t) {
		return true
	}
	if t.Origin != "" && s.ownerStyleSessionBlocked(ctx, hintMachine, t.Origin) {
		return true
	}
	if t.Supervision != nil && t.Supervision.Supervisor != "" && s.ownerStyleSessionBlocked(ctx, hintMachine, t.Supervision.Supervisor) {
		return true
	}
	for _, ag := range t.Agents {
		if ag.MachineID != "" && ag.SessionID != "" && s.justMeNow(ag.MachineID, ag.SessionID) {
			return true
		}
		if ag.Cwd != "" {
			if sp := identity.SpaceAt(ag.Cwd); sp != "" {
				if pol := s.trackPolicy(ctx, sp); pol.ConfirmOutbound || pol.Redact {
					return true
				}
			}
		}
		if ag.SessionID != "" && s.ownerStyleSessionBlocked(ctx, ag.MachineID, ag.SessionID) {
			return true
		}
	}
	return false
}

func ownerStyleItemMatchesConversation(it *InboxItem, wantFamily string, chats []*kb.Chat, targetIDs map[string]bool) bool {
	itemFamily := outboundChannelFamily(it.Source)
	if isLarkFamilySource(it.Source) {
		itemFamily = "lark"
	}
	if wantFamily != "" && itemFamily != "" && itemFamily != wantFamily {
		return false
	}
	if it.Lark != nil && targetIDs[strings.TrimSpace(it.Lark.FeedID)] {
		return true
	}
	if it.Mail != nil && it.Mail.AccountID != "" && it.Mail.From.Email != "" {
		mailID := strings.TrimSpace(it.Mail.AccountID) + "-" + strings.ToLower(strings.TrimSpace(it.Mail.From.Email))
		if targetIDs[mailID] {
			return true
		}
	}
	if it.Connector != nil {
		if t := messageTarget(it.Connector.Thread); t != "" && targetIDs[t] {
			return true
		}
		if feed, ok := larkChatFeed(it.Connector.Thread); ok && targetIDs[feed] {
			return true
		}
		if targetIDs[strings.TrimSpace(it.Connector.Thread)] {
			return true
		}
		for _, tag := range it.Connector.Tags {
			if tag.Key == connector.TagChat && targetIDs[strings.TrimSpace(tag.Value)] {
				return true
			}
		}
	}
	for _, c := range chats {
		if it.Connector != nil && it.Connector.Thread != "" && it.Connector.Thread == c.SourceID && it.Source == kbChatConnector(c) {
			return true
		}
	}
	return false
}
