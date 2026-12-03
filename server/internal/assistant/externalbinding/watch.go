package externalbinding

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

// WatchAction is what happens when an external watch rule matches an event. The zero WatchAction is no action.
type WatchAction struct{ watchAction string }

// WatchActionNotify pushes the matched event directly to the owner with zero model calls.
func WatchActionNotify() WatchAction { return WatchAction{watchAction: "notify"} }

// WatchActionWake wakes the originating or a new conversation with the matched event.
func WatchActionWake() WatchAction { return WatchAction{watchAction: "wake"} }

// ParseWatchAction recognizes an explicit hit action. There is no default action.
func ParseWatchAction(raw string) (out outcome.Of[WatchAction, Fail]) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "notify":
		return out.Ok(WatchActionNotify())
	case "wake":
		return out.Ok(WatchActionWake())
	default:
		return out.Err(wrong("watch.action.invalid", "onMatch"))
	}
}

// Wire is the hit action as the wire carries it. Adapters only.
func (a WatchAction) Wire() string { return a.watchAction }

// WatchStatus is the lifecycle state of a watch rule. The zero WatchStatus is no status.
type WatchStatus struct{ watchStatus string }

// WatchStatusActive is an active rule matching incoming events.
func WatchStatusActive() WatchStatus { return WatchStatus{watchStatus: "active"} }

// WatchStatusPaused is a rule paused by the owner.
func WatchStatusPaused() WatchStatus { return WatchStatus{watchStatus: "paused"} }

// WatchStatusCompleted is a one-shot rule that has already fired once.
func WatchStatusCompleted() WatchStatus { return WatchStatus{watchStatus: "completed"} }

// ParseWatchStatus recognizes a watch status.
func ParseWatchStatus(raw string) (out outcome.Of[WatchStatus, Fail]) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "active":
		return out.Ok(WatchStatusActive())
	case "paused":
		return out.Ok(WatchStatusPaused())
	case "completed":
		return out.Ok(WatchStatusCompleted())
	default:
		return out.Err(wrong("watch.status.invalid", "status"))
	}
}

// Wire is the status as the wire carries it. Adapters only.
func (s WatchStatus) Wire() string { return s.watchStatus }

// WatchTitle is a short plain-language label for a watch rule. The zero WatchTitle is empty.
type WatchTitle struct{ watchTitle string }

// ParseWatchTitle validates an optional short watch title.
func ParseWatchTitle(raw string) (out outcome.Of[WatchTitle, Fail]) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return out.Ok(WatchTitle{})
	}
	if !validText(text, 200) {
		return out.Err(wrong("watch.title.invalid", "title"))
	}
	return out.Ok(WatchTitle{watchTitle: text})
}

// Wire is the title as the wire carries it. Adapters only.
func (t WatchTitle) Wire() string { return t.watchTitle }

// WatchInstruction is an optional short instruction delivered when a watch wakes a conversation. The zero WatchInstruction is empty.
type WatchInstruction struct{ watchInstruction string }

// ParseWatchInstruction validates an optional wake instruction.
func ParseWatchInstruction(raw string) (out outcome.Of[WatchInstruction, Fail]) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return out.Ok(WatchInstruction{})
	}
	if len(text) > 1000 || !utf8.ValidString(text) || strings.ContainsFunc(text, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) {
		return out.Err(wrong("watch.instruction.invalid", "instruction"))
	}
	return out.Ok(WatchInstruction{watchInstruction: text})
}

// Wire is the instruction as the wire carries it. Adapters only.
func (i WatchInstruction) Wire() string { return i.watchInstruction }
