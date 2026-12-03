package externalbindingadapt

import (
	"github.com/nwverse/persona/server/internal/assistant/externalbinding"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// WatchAction validates and normalizes an explicit watch hit action.
func WatchAction(raw assistantwire.ExternalWatchAction) (assistantwire.ExternalWatchAction, error) {
	action, err := unpack(externalbinding.ParseWatchAction(string(raw)))
	return assistantwire.ExternalWatchAction(action.Wire()), err
}

// WatchStatus validates and normalizes a watch status.
func WatchStatus(raw assistantwire.ExternalWatchStatus) (assistantwire.ExternalWatchStatus, error) {
	status, err := unpack(externalbinding.ParseWatchStatus(string(raw)))
	return assistantwire.ExternalWatchStatus(status.Wire()), err
}

// WatchInput validates and normalizes a watch rule definition.
func WatchInput(in assistantwire.ExternalWatchInput) (assistantwire.ExternalWatchInput, error) {
	var zero assistantwire.ExternalWatchInput
	ref, err := refFromWire(in.ExternalRef)
	if err != nil {
		return zero, err
	}
	filter, err := filterFromWire(in.PreFilter)
	if err != nil {
		return zero, err
	}
	action, err := unpack(externalbinding.ParseWatchAction(string(in.OnMatch)))
	if err != nil {
		return zero, err
	}
	title, err := unpack(externalbinding.ParseWatchTitle(in.Title))
	if err != nil {
		return zero, err
	}
	instruction, err := unpack(externalbinding.ParseWatchInstruction(in.Instruction))
	if err != nil {
		return zero, err
	}
	return assistantwire.ExternalWatchInput{
		Title:           title.Wire(),
		ExternalRef:     refWire(ref),
		PreFilter:       filterWire(filter),
		OnMatch:         assistantwire.ExternalWatchAction(action.Wire()),
		OneShot:         in.OneShot,
		Instruction:     instruction.Wire(),
		MachineID:       in.MachineID,
		SessionID:       in.SessionID,
		NewConversation: in.NewConversation,
		Space:           in.Space,
	}, nil
}
