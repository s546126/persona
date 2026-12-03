package assistant

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/kb"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/managerconf"
)

const (
	ownerStyleTargetSamples     = 8
	ownerStyleMinSamples        = 5
	ownerStyleFirstBatchDays    = 7
	ownerStyleMaxDays           = 30
	ownerStyleDefaultLedgerDays = 90
	ownerStyleMaxMessages       = 2000
	ownerStyleMaxScanBytes      = 2 << 20
	ownerStyleMinSampleRunes    = 2
	ownerStyleMaxSampleRunes    = 240
	ownerStyleMaxTotalRunes     = 1600
	ownerStyleMaxTotalBytes     = 4096
	ownerStyleSentSlack         = 2 * time.Minute
	ownerStyleLedgerPad         = 15 * time.Hour
	ownerStyleClippedMinRune    = 500
)

var (
	// ownerStyleLookupTimeout bounds local KB + sent_as_user ledger reads on
	// interactive hot paths (draftReply, inbox.agent, outbound/adapt-tone).
	ownerStyleLookupTimeout = 400 * time.Millisecond

	// Archive attachment links and standalone placeholders written by kb/archive.go
	// (including fullwidth CJK bracket variants).
	ownerStyleAttachmentLinkRe = lazyre.New(`\[附件\]\([^)\n]*\)`)                                                                                                                                                     // i18n-ignore: KB archive attachment marker
	ownerStylePlaceholderRe    = lazyre.New(`(?i)(?:\[(?:附件|图片|视频|文件|语音|表情|合并转发|卡片|系统消息|撤回了一条消息|已撤回|sticker|image|file|audio|video|voice|recalled|card|system)\]|【(?:附件|图片|视频|文件|语音|表情|合并转发|卡片|系统消息|撤回了一条消息|已撤回)】)`) // i18n-ignore: KB archive placeholders
	ownerStyleBareURLRe        = lazyre.New(`(?i)https?://\S+`)
	ownerStyleLogPrefixRe      = lazyre.New(`^(?:\d{4}[-/]\d{2}[-/]\d{2}[T ]\d{2}:\d{2}|\d{2}:\d{2}:\d{2}|(?:INFO|WARN|ERROR|DEBUG|FATAL|TRACE)\b|\s*at\s+\S+|\s*File\s+"|goroutine\s+\d+)`)
)

type ownerStyleSentStore interface {
	SentAsUsersForArchive(ctx context.Context, connector string, since, until time.Time) ([]db.SentAsUser, error)
}

// ownerStyleTarget is a lock-free snapshot of an inbox item's conversation identity.
type ownerStyleTarget struct {
	source       string
	conversation string
	kbChat       string
	itemID       string
	todoID       string
}

func (t ownerStyleTarget) empty() bool {
	return t.kbChat == "" && (t.source == "" || t.conversation == "")
}

type ownerStyleDayRef struct {
	chat *kb.Chat
	day  string
}

type ownerStyleDayGroup struct {
	day  string
	refs []ownerStyleDayRef
}

type ownerStyleCandidate struct {
	text string
	key  string
	chat string
	at   time.Time
	line int
}

// ownerStyleSamples extracts 5-8 recent pure human-typed messages sent by the owner
// in the target conversation, strictly excluding bot messages, other participants,
// and any Agent/Persona-sent messages recorded in sent_as_user.
//
// It fails closed on privacy/visibility boundaries and fails open (returning nil)
// whenever KB history or the sent_as_user ledger is unavailable, errors, or times out.
func (s *Service) ownerStyleSamples(ctx context.Context, source, conversationID string) []string {
	target := normalizeOwnerStyleTarget(source, conversationID)
	if target.empty() {
		return nil
	}
	return s.ownerStyleSamplesForTarget(ctx, target, nil, false)
}

// ownerStyleSamplesWithVisibility uses an already-loaded fresh visibility config
// from the caller (draftReply / startInboxAgents) so no duplicate config RPC is needed.
func (s *Service) ownerStyleSamplesWithVisibility(ctx context.Context, target ownerStyleTarget, visCfg *assistantwire.InboxVisibilityConfig) []string {
	if target.empty() {
		return nil
	}
	return s.ownerStyleSamplesForTarget(ctx, target, visCfg, true)
}

func normalizeOwnerStyleTarget(source, conversationID string) ownerStyleTarget {
	src := strings.TrimSpace(source)
	conv := strings.TrimSpace(conversationID)
	if src == "" || conv == "" {
		return ownerStyleTarget{}
	}
	if src == "larkcli" {
		if t := messageTarget(conv); t != "" {
			conv = t
		}
	}
	if src == "lark" || src == "larkcli" {
		if feed, ok := larkChatFeed(conv); ok {
			conv = feed
		}
	}
	return ownerStyleTarget{source: src, conversation: conv}
}

func (s *Service) ownerStyleSamplesForTarget(ctx context.Context, target ownerStyleTarget, callerVis *assistantwire.InboxVisibilityConfig, hasCallerVis bool) []string {
	if s == nil || target.empty() || ctx.Err() != nil {
		return nil
	}
	// Anti-self-pollution requires provenance verification against sent_as_user.
	// Without a ledger store, fail safe (omit samples) rather than risk unverified injection.
	ledger, ok := s.store().(ownerStyleSentStore)
	if !ok || ledger == nil {
		return nil
	}
	lookupCtx, cancel := context.WithTimeout(ctx, ownerStyleLookupTimeout)
	defer cancel()

	e, err := s.kbGet(lookupCtx)
	if err != nil || e == nil || e.Store == nil {
		return nil
	}

	visCfg := callerVis
	if !hasCallerVis {
		cfg, cfgErr := s.inboxConfigFresh(lookupCtx)
		if cfgErr != nil {
			// Authorization boundary: unknown visibility policy must fail closed.
			return nil
		}
		visCfg = cfg.Visibility
	}

	chats, okChats := resolveOwnerStyleChats(e, target)
	if !okChats || len(chats) == 0 {
		return nil
	}

	chatTargets := collectOwnerStyleTargetIDs(target, chats)
	if s.ownerStyleVisibilityExcluded(lookupCtx, target, chats, chatTargets, visCfg) {
		return nil
	}

	windowDays, ledgerKeepDays, okWindow := s.ownerStyleWindowDays()
	if !okWindow || windowDays <= 0 {
		return nil
	}

	return extractPureOwnerStyleSamples(lookupCtx, e, ledger, chats, chatTargets, windowDays, ledgerKeepDays)
}

// ownerStyleWindowDays bounds style-sample lookback to at most ownerStyleMaxDays (30)
// and strictly inside the configured sent_ledger_days retention window (with a 1-day
// margin so pruned ledger rows can never cause Agent-sent messages to slip through).
// A malformed manager.json fails closed.
func (s *Service) ownerStyleWindowDays() (windowDays, ledgerKeepDays int, ok bool) {
	windowDays = ownerStyleMaxDays
	ledgerKeepDays = ownerStyleDefaultLedgerDays
	if s != nil && s.repositoryConfig != "" {
		raw, err := managerconf.ReadFile(s.repositoryConfig)
		if err != nil {
			return 0, 0, false
		}
		if raw != nil {
			var cfg struct {
				SentLedgerDays int `json:"sent_ledger_days"`
			}
			if json.Unmarshal(raw, &cfg) != nil {
				return 0, 0, false
			}
			switch {
			case cfg.SentLedgerDays < 0:
				// Negative disables pruning; keep only the 30-day lookback cap.
				ledgerKeepDays = 0
			case cfg.SentLedgerDays > 0:
				ledgerKeepDays = cfg.SentLedgerDays
				safe := cfg.SentLedgerDays - 1
				if safe <= 0 {
					return 0, 0, false
				}
				if safe < windowDays {
					windowDays = safe
				}
			}
		}
	}
	if ledgerKeepDays > 0 && ledgerKeepDays-1 < windowDays {
		windowDays = ledgerKeepDays - 1
	}
	if windowDays <= 0 {
		return 0, 0, false
	}
	return windowDays, ledgerKeepDays, true
}

func isLarkFamilySource(s string) bool {
	switch strings.TrimSpace(s) {
	case "lark", "larkcli", "larksync":
		return true
	default:
		return false
	}
}

func ownerStyleLarkConnectors() []string {
	return []string{"lark", "larkcli", "larksync"}
}

func resolveOwnerStyleChats(e *kb.Engine, target ownerStyleTarget) ([]*kb.Chat, bool) {
	seen := map[string]bool{}
	var out []*kb.Chat
	addChat := func(id string) {
		if id == "" || seen[id] {
			return
		}
		c, ok := e.Store.Chat(id)
		if !ok || c == nil {
			return
		}
		seen[id] = true
		out = append(out, c)
	}

	if target.kbChat != "" {
		addChat(target.kbChat)
	}
	if target.source != "" && target.conversation != "" {
		if isLarkFamilySource(target.source) {
			for _, src := range ownerStyleLarkConnectors() {
				if c, ok := e.Store.Chat(kb.ChatID(src, target.conversation)); ok && c != nil && c.SourceID == target.conversation {
					addChat(c.ID)
				}
			}
		} else {
			if c, ok := e.Store.Chat(kb.ChatID(target.source, target.conversation)); ok && c != nil && c.SourceID == target.conversation {
				addChat(c.ID)
			}
			if target.source == "mail" {
				lowerConv := strings.ToLower(target.conversation)
				if lowerConv != target.conversation {
					if c, ok := e.Store.Chat(kb.ChatID("mail", lowerConv)); ok && c != nil && strings.EqualFold(c.SourceID, target.conversation) {
						addChat(c.ID)
					}
				}
			}
		}

		// Generic connector ArchiveSources fallback (matches inbox_kb_chat.go without leaking other chats).
		if len(out) == 0 {
			suffix := kb.SafeID("-" + target.conversation)
			for _, id := range e.Store.IDs(kb.KindChat) {
				if !strings.HasSuffix(id, suffix) || seen[id] {
					continue
				}
				c, ok := e.Store.Chat(id)
				if !ok || c == nil || c.SourceID != target.conversation {
					continue
				}
				if kbChatConnector(c) == target.source || (isLarkFamilySource(target.source) && isLarkFamilySource(kbChatConnector(c))) {
					addChat(c.ID)
				}
			}
		}
	}

	// Follow bidirectional .crosswalk.json links for Lark gateway <-> larksync pairs.
	// Any crosswalk read/parse/symlink error fails closed so hidden alias links cannot be missed.
	for i := 0; i < len(out); i++ {
		c := out[i]
		if !isLarkFamilySource(c.Source) && !isLarkFamilySource(c.Connector) {
			continue
		}
		peers, err := e.Store.CrosswalkPeers(c.ID)
		if err != nil {
			return nil, false
		}
		for _, peerID := range peers {
			if seen[peerID] {
				continue
			}
			peer, ok := e.Store.Chat(peerID)
			if !ok || peer == nil || peer.ID != peerID {
				continue
			}
			if !isLarkFamilySource(peer.Source) && !isLarkFamilySource(peer.Connector) {
				continue
			}
			seen[peerID] = true
			out = append(out, peer)
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, true
}

func collectOwnerStyleTargetIDs(target ownerStyleTarget, chats []*kb.Chat) map[string]bool {
	ids := map[string]bool{}
	if target.conversation != "" {
		ids[target.conversation] = true
		if target.source == "mail" {
			ids[strings.ToLower(target.conversation)] = true
		}
	}
	for _, c := range chats {
		if c.SourceID != "" {
			ids[c.SourceID] = true
			if c.Source == "mail" || kbChatConnector(c) == "mail" {
				ids[strings.ToLower(c.SourceID)] = true
			}
		}
		if c.ID != "" {
			ids[c.ID] = true
		}
	}
	return ids
}

func ownerStyleVisibilityApplies(cfg *assistantwire.InboxVisibilityConfig, source string, chats []*kb.Chat) bool {
	if cfg == nil || (!cfg.DirectChats && len(cfg.Chats) == 0) {
		return false
	}
	checkSource := func(src string) bool {
		if src == "" {
			return false
		}
		if cfg.AppliesTo(src) {
			return true
		}
		if isLarkFamilySource(src) {
			return cfg.AppliesTo("lark") || cfg.AppliesTo("larkcli") || cfg.AppliesTo("larksync")
		}
		return false
	}
	if checkSource(source) {
		return true
	}
	for _, c := range chats {
		if checkSource(c.Source) || checkSource(c.Connector) {
			return true
		}
	}
	return false
}

// ownerStyleVisibilityExcluded fails closed when any alias of the target conversation
// is excluded by visCfg (explicit chat list, direct-chats switch, or missing generic
// provider support), quarantined via persisted InboxItem.VisibilityExcluded (including
// merged survivors/members), active in a "Just me" turn, or linked to a Todo/agent in
// an isolated/redacting space.
func (s *Service) ownerStyleVisibilityExcluded(ctx context.Context, target ownerStyleTarget, chats []*kb.Chat, targetIDs map[string]bool, visCfg *assistantwire.InboxVisibilityConfig) bool {
	if ownerStyleVisibilityApplies(visCfg, target.source, chats) {
		checkProvider := func(src string) bool {
			src = strings.TrimSpace(src)
			if src == "" || isLarkFamilySource(src) || !visCfg.AppliesTo(src) {
				return true
			}
			return s.inboxVisibilityProviderAllowed(visCfg, src)
		}
		if !checkProvider(target.source) {
			return true
		}
		isMail := strings.TrimSpace(target.source) == "mail"
		for _, c := range chats {
			if !checkProvider(c.Source) || !checkProvider(c.Connector) {
				return true
			}
			if c.Source == "mail" || kbChatConnector(c) == "mail" {
				isMail = true
			}
		}
		var lowerTargetIDs map[string]bool
		if isMail {
			lowerTargetIDs = make(map[string]bool, len(targetIDs))
			for id := range targetIDs {
				lowerTargetIDs[strings.ToLower(id)] = true
			}
		}
		for _, excluded := range visCfg.Chats {
			ex := strings.TrimSpace(excluded)
			if ex == "" {
				continue
			}
			if targetIDs[ex] || (isMail && lowerTargetIDs[strings.ToLower(ex)]) {
				return true
			}
			if stripped := messageTarget(ex); stripped != "" && targetIDs[stripped] {
				return true
			}
			if feed, ok := larkChatFeed(ex); ok && targetIDs[feed] {
				return true
			}
		}
		if visCfg.DirectChats {
			// Require every resolved chat to be verifiably a group (fail closed on dm/bot/mail/unknown).
			for _, c := range chats {
				if c.Kind != "group" {
					return true
				}
			}
		}
	}

	// Also honor persisted per-item quarantine markers (VisibilityExcluded / MergedInto /
	// MergedFrom / VisibilityContentRefs), "Just me" sessions, and linked redacted-space
	// Todos/agents even if visCfg is nil or narrowed later.
	return s.inboxConversationVisibilityExcluded(ctx, target, chats, targetIDs, visCfg)
}

func extractPureOwnerStyleSamples(ctx context.Context, e *kb.Engine, ledger ownerStyleSentStore, chats []*kb.Chat, chatTargets map[string]bool, windowDays, ledgerKeepDays int) []string {
	nowUTC := time.Now().UTC()
	minDay := nowUTC.AddDate(0, 0, -windowDays).Format("2006-01-02")
	maxDay := nowUTC.AddDate(0, 0, 2).Format("2006-01-02")
	var pruneCutoff time.Time
	if ledgerKeepDays > 0 {
		pruneCutoff = nowUTC.AddDate(0, 0, -ledgerKeepDays).Add(ownerStyleSentSlack)
	}

	// Group by calendar day BEFORE truncating to windowDays / ownerStyleMaxDays and
	// before batch splitting so crosswalked peers sharing a day are never split across
	// batch boundaries or crowded out by double-counting.
	byDay := map[string][]ownerStyleDayRef{}
	for _, c := range chats {
		days := e.Store.Days(c.ID)
		for _, d := range days {
			if _, err := time.Parse("2006-01-02", d); err != nil {
				continue
			}
			if d < minDay || d > maxDay {
				continue
			}
			byDay[d] = append(byDay[d], ownerStyleDayRef{chat: c, day: d})
		}
	}
	if len(byDay) == 0 {
		return nil
	}
	groups := make([]ownerStyleDayGroup, 0, len(byDay))
	for d, refs := range byDay {
		sort.Slice(refs, func(i, j int) bool { return refs[i].chat.ID < refs[j].chat.ID })
		groups = append(groups, ownerStyleDayGroup{day: d, refs: refs})
	}
	// Newest calendar day first.
	sort.Slice(groups, func(i, j int) bool { return groups[i].day > groups[j].day })
	if len(groups) > ownerStyleMaxDays {
		groups = groups[:ownerStyleMaxDays]
	}

	connectors := ownerStyleLedgerConnectors(chats)
	if len(connectors) == 0 {
		return nil
	}

	var collected []ownerStyleCandidate
	seenKeys := map[string]bool{}
	totalRunes := 0
	totalBytes := 0
	inspected := 0
	scannedBytes := 0
	budgetFull := false

	batches := splitOwnerStyleDayBatches(groups, ownerStyleFirstBatchDays)
	for _, batch := range batches {
		if budgetFull || len(collected) >= ownerStyleTargetSamples || inspected >= ownerStyleMaxMessages || scannedBytes >= ownerStyleMaxScanBytes {
			break
		}
		if ctx.Err() != nil {
			return nil
		}
		rows, ok := fetchOwnerStyleLedgerBatch(ctx, ledger, connectors, batch)
		if !ok {
			// Ledger query failed or timed out: fail open (omit samples) rather than emit unverified text.
			return nil
		}
		for _, dayGroup := range batch {
			if budgetFull || len(collected) >= ownerStyleTargetSamples || inspected >= ownerStyleMaxMessages || scannedBytes >= ownerStyleMaxScanBytes {
				break
			}
			if ctx.Err() != nil {
				return nil
			}

			var dayCandidates []ownerStyleCandidate
			daySeen := map[string]bool{}
			for _, ref := range dayGroup.refs {
				if inspected >= ownerStyleMaxMessages || scannedBytes >= ownerStyleMaxScanBytes {
					break
				}
				if ctx.Err() != nil {
					return nil
				}
				// Pre-check file sizes without reading into memory so oversized day logs or
				// receipts cannot bypass ownerStyleMaxScanBytes or the 400ms hot-path budget.
				dayBytes, receiptsBytes, statErr := e.Store.DayFileSizes(ref.chat.ID, ref.day)
				if statErr != nil {
					return nil
				}
				remScan := int64(ownerStyleMaxScanBytes - scannedBytes)
				if dayBytes > remScan || receiptsBytes > remScan {
					continue
				}

				msgs, _, _, identity, err := e.DayWithIdentity(ref.chat.ID, ref.day)
				if err != nil {
					if errors.Is(err, kb.ErrNotFound) {
						continue
					}
					return nil
				}
				zone := identity.Zone
				if zone == nil {
					zone = time.UTC
				}
				chat := identity.Chat
				if chat == nil {
					chat = ref.chat
				}

				// Scan newest -> oldest within the day file.
				for i := len(msgs) - 1; i >= 0; i-- {
					if inspected >= ownerStyleMaxMessages || scannedBytes >= ownerStyleMaxScanBytes {
						break
					}
					// Fast path when only one chat exists for this day: stop scanning once we have
					// enough unique candidates (daySeen prevents repeated messages from breaking early).
					if len(dayGroup.refs) == 1 && (budgetFull || len(collected)+len(dayCandidates) >= ownerStyleTargetSamples) {
						break
					}
					inspected++
					m := msgs[i]
					scannedBytes += len(m.Text)
					if m.SentBy != "" {
						continue
					}
					at, sender, body, ok := parseOwnerStyleDayMessage(m.Text, ref.day, zone)
					if !ok {
						continue
					}
					id, known := identity.Messages[m.N]
					mine := sender == "我" // i18n-ignore: the archive's canonical owner label
					if known {
						mine = id.Mine && !id.Ambiguous
					}
					if !mine {
						continue
					}
					if id.At.IsZero() && ownerStyleRepeatedMinute(at, zone) {
						continue
					}
					ts := at
					if !id.At.IsZero() {
						ts = id.At
					}
					// Guard against timezone edge cases where a local calendar day still straddles
					// the UTC sent_as_user prune boundary.
					if !pruneCutoff.IsZero() && ts.Before(pruneCutoff) {
						continue
					}
					if ownerStyleMatchedByLedger(chat, chatTargets, id, at, body, rows) {
						continue
					}

					cleaned, ok := cleanOwnerStyleSample(body)
					if !ok {
						continue
					}
					dedupKey := ownerStyleDedupKey(cleaned)
					if dedupKey == "" || seenKeys[dedupKey] || daySeen[dedupKey] {
						continue
					}
					if len(dayGroup.refs) == 1 {
						daySeen[dedupKey] = true
					}
					dayCandidates = append(dayCandidates, ownerStyleCandidate{
						text: cleaned,
						key:  dedupKey,
						chat: chat.ID,
						at:   ts,
						line: m.N,
					})
				}
			}

			if len(dayGroup.refs) > 1 && len(dayCandidates) > 1 {
				// Sort newest -> oldest across crosswalked chats for the same day.
				sort.SliceStable(dayCandidates, func(i, j int) bool {
					if !dayCandidates[i].at.Equal(dayCandidates[j].at) {
						return dayCandidates[i].at.After(dayCandidates[j].at)
					}
					if dayCandidates[i].chat != dayCandidates[j].chat {
						return dayCandidates[i].chat < dayCandidates[j].chat
					}
					return dayCandidates[i].line > dayCandidates[j].line
				})
			}

			for _, cand := range dayCandidates {
				if budgetFull || len(collected) >= ownerStyleTargetSamples {
					break
				}
				if seenKeys[cand.key] {
					continue
				}
				cleaned := cand.text
				dedupKey := cand.key
				sampleRunes := utf8.RuneCountInString(cleaned)
				sampleBytes := len(cleaned)
				if totalRunes+sampleRunes > ownerStyleMaxTotalRunes || totalBytes+sampleBytes > ownerStyleMaxTotalBytes {
					if len(collected) >= ownerStyleMinSamples {
						budgetFull = true
						break
					}
					remRunes := ownerStyleMaxTotalRunes - totalRunes
					remBytes := ownerStyleMaxTotalBytes - totalBytes
					if remRunes < 40 || remBytes < 60 {
						continue
					}
					cleaned = clipOwnerStyleBudget(cleaned, remRunes, remBytes)
					sampleRunes = utf8.RuneCountInString(cleaned)
					sampleBytes = len(cleaned)
					if sampleRunes < ownerStyleMinSampleRunes || !stringContainsLetter(cleaned) {
						continue
					}
					dedupKey = ownerStyleDedupKey(cleaned)
					if dedupKey == "" || seenKeys[dedupKey] {
						continue
					}
				}

				seenKeys[dedupKey] = true
				totalRunes += sampleRunes
				totalBytes += sampleBytes
				cand.text = cleaned
				cand.key = dedupKey
				collected = append(collected, cand)
			}
		}
	}

	if len(collected) == 0 {
		return nil
	}
	// Present samples in chronological order (oldest -> newest).
	sort.SliceStable(collected, func(i, j int) bool {
		if !collected[i].at.Equal(collected[j].at) {
			return collected[i].at.Before(collected[j].at)
		}
		if collected[i].chat != collected[j].chat {
			return collected[i].chat < collected[j].chat
		}
		return collected[i].line < collected[j].line
	})
	out := make([]string, len(collected))
	for i, c := range collected {
		out[i] = c.text
	}
	return out
}

func splitOwnerStyleDayBatches(groups []ownerStyleDayGroup, firstSize int) [][]ownerStyleDayGroup {
	if len(groups) <= firstSize {
		return [][]ownerStyleDayGroup{groups}
	}
	return [][]ownerStyleDayGroup{groups[:firstSize], groups[firstSize:]}
}

func ownerStyleLedgerConnectors(chats []*kb.Chat) []string {
	seen := map[string]bool{}
	var out []string
	add := func(c string) {
		if c != "" && !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, chat := range chats {
		conn := kbChatConnector(chat)
		if isLarkFamilySource(conn) || isLarkFamilySource(chat.Source) {
			for _, lc := range ownerStyleLarkConnectors() {
				add(lc)
			}
			continue
		}
		add(conn)
	}
	sort.Strings(out)
	return out
}

func fetchOwnerStyleLedgerBatch(ctx context.Context, ledger ownerStyleSentStore, connectors []string, batch []ownerStyleDayGroup) ([]db.SentAsUser, bool) {
	if len(batch) == 0 {
		return nil, true
	}
	// batch is sorted newest day first, oldest day last.
	newestDay, err1 := time.Parse("2006-01-02", batch[0].day)
	oldestDay, err2 := time.Parse("2006-01-02", batch[len(batch)-1].day)
	if err1 != nil || err2 != nil {
		return nil, false
	}
	since := oldestDay.UTC().Add(-ownerStyleLedgerPad)
	until := newestDay.UTC().Add(24*time.Hour + ownerStyleLedgerPad)

	var all []db.SentAsUser
	for _, conn := range connectors {
		rows, err := ledger.SentAsUsersForArchive(ctx, conn, since, until)
		if err != nil {
			return nil, false
		}
		all = append(all, rows...)
	}
	return all, true
}

func parseOwnerStyleDayMessage(text, day string, zone *time.Location) (time.Time, string, string, bool) {
	if len(text) < 7 || text[5] != ' ' {
		return time.Time{}, "", "", false
	}
	at, err := time.ParseInLocation("2006-01-02 15:04", day+" "+text[:5], zone)
	if err != nil || at.In(zone).Format("2006-01-02 15:04") != day+" "+text[:5] {
		return time.Time{}, "", "", false
	}
	sender, body, ok := strings.Cut(text[6:], ": ")
	if !ok {
		return time.Time{}, "", "", false
	}
	return at, sender, body, true
}

func ownerStyleSentRef(row db.SentAsUser) string {
	if row.MessageRef == "" {
		return ""
	}
	if row.Connector == "github" {
		switch row.Action {
		case "github_comment":
			return "c" + row.MessageRef
		case "github_review":
			return "r" + row.MessageRef
		default:
			return ""
		}
	}
	return row.MessageRef
}

func ownerStyleRowTargets(row db.SentAsUser) []string {
	if len(row.Target) == 0 {
		return nil
	}
	var target map[string]json.RawMessage
	if json.Unmarshal(row.Target, &target) != nil {
		return nil
	}
	var accountID string
	_ = json.Unmarshal(target["account_id"], &accountID)
	accountID = strings.TrimSpace(accountID)

	var out []string
	addTarget := func(value string, emailField bool) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		out = append(out, value)
		if emailField {
			lower := strings.ToLower(value)
			if lower != value {
				out = append(out, lower)
			}
			if accountID != "" {
				out = append(out, accountID+"-"+lower)
			}
		}
		if stripped := messageTarget(value); stripped != "" {
			out = append(out, stripped)
		}
		if feed, ok := larkChatFeed(value); ok {
			out = append(out, feed)
		}
	}
	for _, key := range []string{"chat", "thread", "channel", "conversation", "recipient", "to", "cc", "bcc", "ref"} {
		raw, ok := target[key]
		if !ok || len(raw) == 0 {
			continue
		}
		emailField := key == "to" || key == "cc" || key == "bcc" || key == "recipient"
		var single string
		if json.Unmarshal(raw, &single) == nil {
			addTarget(single, emailField)
			continue
		}
		if emailField {
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				for _, item := range list {
					addTarget(item, true)
				}
			}
		}
	}
	return out
}

func ownerStyleMailMeta(row db.SentAsUser) (accountID, subject string) {
	if len(row.Target) == 0 {
		return "", ""
	}
	var target struct {
		AccountID string `json:"account_id"`
		Subject   string `json:"subject"`
	}
	if json.Unmarshal(row.Target, &target) != nil {
		return "", ""
	}
	return strings.TrimSpace(target.AccountID), strings.TrimSpace(target.Subject)
}

func ownerStyleStripMailSubjectPrefix(body string) string {
	// mail_connector.go formats archived mail lines as "【<subject>】<body>".
	if !strings.HasPrefix(body, "【") { // i18n-ignore: KB mail archive subject wrapper
		return ""
	}
	_, rest, ok := strings.Cut(body[len("【"):], "】") // i18n-ignore: KB mail archive subject wrapper
	if !ok {
		return ""
	}
	return strings.TrimSpace(rest)
}

func ownerStyleRowMatchesTarget(chat *kb.Chat, row db.SentAsUser, chatTargets map[string]bool) bool {
	targets := ownerStyleRowTargets(row)
	for _, v := range targets {
		if chatTargets[v] {
			return true
		}
	}
	if chat != nil && (chat.Source == "mail" || kbChatConnector(chat) == "mail") && row.Connector == "mail" {
		lowerSourceID := strings.ToLower(chat.SourceID)
		acct, _ := ownerStyleMailMeta(row)
		// Owner-sent mails are archived by mail_connector under "<account_id>-<owner_email>"
		// (Sent/self session), while sent_as_user records target.account_id + recipient emails.
		// Match any row for the same mail account (or legacy row without account_id); Pass 2
		// still requires timestamp proximity and exact/truncated subject+body agreement.
		if acct != "" {
			return strings.HasPrefix(lowerSourceID, strings.ToLower(acct)+"-")
		}
		if len(targets) == 0 {
			return true
		}
		for _, v := range targets {
			if strings.Contains(v, "@") {
				return true
			}
		}
	}
	return false
}

func ownerStyleSameRefNamespace(chatConn, rowConn, archiveRef, rowRef string) bool {
	// Mail KB archives record IMAP UIDs while sent_as_user records RFC 5322 Message-IDs;
	// their ID namespaces are disjoint, so a ref mismatch must never skip Pass 2 text matching.
	if chatConn == "mail" || rowConn == "mail" {
		return false
	}
	if isLarkFamilySource(chatConn) && isLarkFamilySource(rowConn) {
		// Within Lark, only treat two non-empty refs as the same ID namespace when both are
		// open-platform om_* IDs or both are non-om_ gateway IDs.
		return strings.HasPrefix(archiveRef, "om_") == strings.HasPrefix(rowRef, "om_")
	}
	return chatConn == rowConn
}

func isLarkOpenPlatformID(id string) bool {
	return strings.HasPrefix(id, "oc_") || strings.HasPrefix(id, "ou_") || strings.HasPrefix(id, "on_")
}

func ownerStyleCrossLarkFormatMismatch(chat *kb.Chat, row db.SentAsUser) bool {
	chatIsOpen := isLarkOpenPlatformID(chat.SourceID)
	targets := ownerStyleRowTargets(row)
	if len(targets) == 0 {
		return true
	}
	sawAny := false
	for _, t := range targets {
		norm := t
		if s := messageTarget(norm); s != "" {
			norm = s
		}
		if f, ok := larkChatFeed(norm); ok {
			norm = f
		}
		if norm == "" {
			continue
		}
		sawAny = true
		if isLarkOpenPlatformID(norm) == chatIsOpen {
			// Same ID namespace, so a non-matching ID points to a different chat.
			return false
		}
	}
	return sawAny
}

func ownerStyleMatchKey(s string) string {
	return strings.Join(strings.Fields(s), "")
}

func ownerStyleTrimEllipsis(s string) (trimmed string, clipped bool) {
	s = strings.TrimSpace(s)
	if before, ok := strings.CutSuffix(s, "…"); ok {
		return strings.TrimSpace(before), true
	}
	return s, false
}

func ownerStyleMailTextMatches(body, bodyKey, rowText, rowKey, subject string) bool {
	bodyTrim, bodyClipped := ownerStyleTrimEllipsis(body)
	bodyTrimKey := ownerStyleMatchKey(bodyTrim)
	rowTrim, rowHasEllipsis := ownerStyleTrimEllipsis(rowText)
	rowTrimKey := ownerStyleMatchKey(rowTrim)
	rowClipped := rowHasEllipsis || utf8.RuneCountInString(rowText) >= ownerStyleClippedMinRune

	matchPair := func(archFull, archTrim, ledFull, ledTrim string) bool {
		if archFull == "" || ledFull == "" {
			return false
		}
		if archFull == ledFull {
			return true
		}
		if bodyClipped && archTrim != "" && strings.HasPrefix(ledFull, archTrim) {
			return true
		}
		if rowClipped && ledTrim != "" {
			if strings.HasPrefix(archFull, ledTrim) {
				return true
			}
			if bodyClipped && archTrim != "" && (strings.HasPrefix(archTrim, ledTrim) || strings.HasPrefix(ledTrim, archTrim)) {
				return true
			}
		}
		return false
	}

	if subject != "" {
		// Construct the exact archive wrapper directly so subjects containing "】" match cleanly.
		subjPrefix := "【" + subject + "】" // i18n-ignore: KB mail archive subject wrapper
		withSubjFull := ownerStyleMatchKey(subjPrefix + rowText)
		withSubjTrim := ownerStyleMatchKey(subjPrefix + rowTrim)
		if matchPair(bodyKey, bodyTrimKey, withSubjFull, withSubjTrim) {
			return true
		}
	}

	// Fallback when subject is absent or modified (e.g. reply prefix): compare body after "【...】".
	if withoutSubj := ownerStyleStripMailSubjectPrefix(body); withoutSubj != "" {
		archNoSubjFull := ownerStyleMatchKey(withoutSubj)
		archNoSubjTrim, _ := ownerStyleTrimEllipsis(withoutSubj)
		if matchPair(archNoSubjFull, ownerStyleMatchKey(archNoSubjTrim), rowKey, rowTrimKey) {
			return true
		}
	}
	return matchPair(bodyKey, bodyTrimKey, rowKey, rowTrimKey)
}

func ownerStyleMatchedByLedger(chat *kb.Chat, chatTargets map[string]bool, id kb.MessageIdentity, minute time.Time, body string, rows []db.SentAsUser) bool {
	if len(rows) == 0 {
		return false
	}
	chatConn := kbChatConnector(chat)
	chatLark := isLarkFamilySource(chatConn) || isLarkFamilySource(chat.Source)
	chatMail := chatConn == "mail" || chat.Source == "mail"

	// Pass 1: exact message_ref / message_id match (preferred first).
	if id.Ref != "" {
		for _, row := range rows {
			ref := ownerStyleSentRef(row)
			if ref == "" || ref != id.Ref {
				continue
			}
			rowLark := isLarkFamilySource(row.Connector)
			switch {
			case chatLark && rowLark:
				return true
			case chatConn == "github" && row.Connector == "github" && chat.Source == "github":
				return true
			case row.Connector == chatConn && ownerStyleRowMatchesTarget(chat, row, chatTargets):
				return true
			}
		}
	}

	// Pass 2: kbsent-compatible text + timestamp fallback (catches rows recorded before
	// message_ref capture, legacy archives without receipts, mail UID vs Message-ID mismatch,
	// and cross-connector larkcli -> lark gateway sends).
	bodyKey := ownerStyleMatchKey(body)
	strippedBodyKey := ownerStyleMatchKey(stripOwnerStyleAttachments(body))
	if bodyKey == "" && strippedBodyKey == "" {
		return false
	}

	var winStart, winEnd time.Time
	if !id.At.IsZero() {
		winStart = id.At.Add(-ownerStyleSentSlack)
		winEnd = id.At.Add(ownerStyleSentSlack)
	} else {
		winStart = minute.Add(-ownerStyleSentSlack)
		winEnd = minute.Add(time.Minute + ownerStyleSentSlack)
	}

	for _, row := range rows {
		if row.At.Before(winStart) || row.At.After(winEnd) {
			continue
		}
		rowLark := isLarkFamilySource(row.Connector)
		if chatLark && rowLark {
			// Match if target matches OR if one side uses open-platform oc_ IDs and the other
			// uses gateway feed IDs without a crosswalk entry yet.
			if !ownerStyleRowMatchesTarget(chat, row, chatTargets) && !ownerStyleCrossLarkFormatMismatch(chat, row) {
				continue
			}
		} else {
			if row.Connector != chatConn || !ownerStyleRowMatchesTarget(chat, row, chatTargets) {
				continue
			}
		}

		// If both archive and ledger carry non-empty IDs from the same ID namespace
		// and they did not match in Pass 1, this ledger row is a distinct message.
		rowRef := ownerStyleSentRef(row)
		if id.Ref != "" && rowRef != "" && ownerStyleSameRefNamespace(chatConn, row.Connector, id.Ref, rowRef) {
			continue
		}

		rowKey := ownerStyleMatchKey(row.Text)
		if rowKey == "" {
			continue
		}
		if chatMail {
			_, subj := ownerStyleMailMeta(row)
			if ownerStyleMailTextMatches(body, bodyKey, row.Text, rowKey, subj) {
				return true
			}
			continue
		}
		if rowKey == bodyKey || (strippedBodyKey != "" && rowKey == strippedBodyKey) {
			return true
		}
		// Handle long messages clipped by sent_as_user at connector.SentTextMost.
		rowTrim, rowHasEllipsis := ownerStyleTrimEllipsis(row.Text)
		if rowHasEllipsis || utf8.RuneCountInString(row.Text) >= ownerStyleClippedMinRune {
			rowPrefix := ownerStyleMatchKey(rowTrim)
			if rowPrefix != "" &&
				(strings.HasPrefix(bodyKey, rowPrefix) || (strippedBodyKey != "" && strings.HasPrefix(strippedBodyKey, rowPrefix))) {
				return true
			}
		}
	}
	return false
}

// ownerStyleRepeatedMinute matches kbsent's DST rollback ambiguity guard so a
// repeated local wall-clock minute without an exact receipt timestamp is skipped.
func ownerStyleRepeatedMinute(at time.Time, zone *time.Location) bool {
	if zone == nil {
		zone = time.UTC
	}
	local := at.In(zone)
	clock := local.Format("2006-01-02 15:04")
	start, end := local.ZoneBounds()
	_, offset := local.Zone()
	for _, edge := range []time.Time{start, end} {
		if edge.IsZero() {
			continue
		}
		for _, near := range []time.Time{edge.Add(-time.Second), edge} {
			_, other := near.In(zone).Zone()
			if other == offset {
				continue
			}
			shifted := at.Add(time.Duration(offset-other) * time.Second)
			if shifted.In(zone).Format("2006-01-02 15:04") == clock && !shifted.Equal(at) {
				return true
			}
		}
	}
	return false
}

func stripOwnerStyleAttachments(s string) string {
	s = ownerStyleAttachmentLinkRe.ReplaceAllString(s, " ")
	s = ownerStylePlaceholderRe.ReplaceAllString(s, " ")
	return s
}

func cleanOwnerStyleSample(raw string) (string, bool) {
	s := stripUnsafeToneControls(normalizeToneNewlines(raw))
	s = stripOwnerStyleAttachments(s)

	rawLines := strings.Split(s, "\n")
	cleanedLines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		compact := strings.Join(strings.Fields(line), " ")
		if compact == "" {
			continue
		}
		cleanedLines = append(cleanedLines, compact)
	}
	if len(cleanedLines) == 0 {
		return "", false
	}
	s = strings.Join(cleanedLines, "\n")
	if utf8.RuneCountInString(s) < ownerStyleMinSampleRunes || !stringContainsLetter(s) {
		return "", false
	}

	// Skip pure URL/link-only messages.
	if withoutURLs := strings.TrimSpace(ownerStyleBareURLRe.ReplaceAllString(s, " ")); !stringContainsLetter(withoutURLs) {
		return "", false
	}

	// Skip raw JSON payloads.
	if (s[0] == '{' || s[0] == '[') && json.Valid([]byte(s)) {
		return "", false
	}

	// Skip fenced code dumps (including unclosed pastes) with little or no surrounding human prose.
	if strings.Contains(s, "```") || strings.Contains(s, "~~~") {
		if startsWithToneFence(s) {
			blocks, nonFenced := splitToneFencedBlocks(s)
			if len(blocks) == 0 {
				return "", false
			}
			prose := strings.TrimSpace(strings.Join(nonFenced, " "))
			if utf8.RuneCountInString(prose) < 10 || !stringContainsLetter(prose) {
				return "", false
			}
		} else {
			blocks, nonFenced := splitToneFencedBlocks(s)
			if len(blocks) > 0 {
				prose := strings.TrimSpace(strings.Join(nonFenced, " "))
				if utf8.RuneCountInString(prose) < 10 || !stringContainsLetter(prose) {
					return "", false
				}
			}
		}
	}

	// Skip multi-line stack traces / raw log dumps.
	if len(cleanedLines) >= 5 {
		logLike := 0
		for _, l := range cleanedLines {
			if ownerStyleLogPrefixRe.MatchString(l) || strings.HasPrefix(l, "panic:") || strings.HasPrefix(l, "Traceback (") {
				logLike++
			}
		}
		if logLike*2 >= len(cleanedLines) {
			return "", false
		}
	}

	// Never inject private person-profile quotes/inferences or past credentials/PII.
	if kb.PrivateProfileLine(s) {
		return "", false
	}
	normalizedPrivacy := strings.Map(func(r rune) rune {
		if r >= '！' && r <= '～' { // i18n-ignore: ASCII fullwidth normalization for PII screening
			return r - '！' + '!' // i18n-ignore: ASCII fullwidth normalization for PII screening
		}
		return r
	}, html.UnescapeString(s))
	if hasOutboundPrivacySignal(normalizedPrivacy) {
		return "", false
	}

	if utf8.RuneCountInString(s) > ownerStyleMaxSampleRunes {
		s = clipOwnerStyleBudget(s, ownerStyleMaxSampleRunes, ownerStyleMaxTotalBytes)
	}
	if utf8.RuneCountInString(s) < ownerStyleMinSampleRunes || !stringContainsLetter(s) {
		return "", false
	}
	return s, true
}

func clipOwnerStyleBudget(s string, maxRunes, maxBytes int) string {
	const ellipsis = "…"
	if maxRunes <= 1 || maxBytes <= len(ellipsis) {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes && len(s) <= maxBytes {
		return s
	}
	limitBytes := maxBytes - len(ellipsis)
	cut := 0
	runes := 0
	for i, r := range s {
		rLen := utf8.RuneLen(r)
		if runes >= maxRunes-1 || i+rLen > limitBytes {
			break
		}
		cut = i + rLen
		runes++
	}
	if cut == 0 {
		return ""
	}
	return strings.TrimSpace(s[:cut]) + ellipsis
}

func ownerStyleDedupKey(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// newOwnerStyleTag generates a per-request random nonce XML-like delimiter tag
// ("owner-style-samples-<16hex>") guaranteed not to appear inside samples.
func newOwnerStyleTag(samples []string) string {
	return newIsolatedStyleNonceTag("owner-style-samples-", "", samples)
}

// newOutboundToneStyleTag generates a per-request random nonce XML-like delimiter tag
// ("style_samples_<16hex>") distinct from draftTag and absent from draft and samples.
func newOutboundToneStyleTag(draftTag, draft string, samples []string) string {
	combined := make([]string, 0, len(samples)+2)
	combined = append(combined, draftTag, draft)
	combined = append(combined, samples...)
	return newIsolatedStyleNonceTag("style_samples_", draftTag, combined)
}

func newIsolatedStyleNonceTag(prefix, avoid string, texts []string) string {
	lowerAvoid := strings.ToLower(avoid)
	lowerTexts := make([]string, len(texts))
	for i, t := range texts {
		lowerTexts[i] = strings.ToLower(t)
	}
	var raw [8]byte
	for range 8 {
		_, _ = rand.Read(raw[:])
		tag := prefix + hex.EncodeToString(raw[:])
		low := strings.ToLower(tag)
		if low == lowerAvoid {
			continue
		}
		if !slices.ContainsFunc(lowerTexts, func(s string) bool { return strings.Contains(s, low) }) {
			return tag
		}
	}
	return prefix + hex.EncodeToString(raw[:])
}
