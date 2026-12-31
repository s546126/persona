// Package cloudanswer holds what a cloud_hosts provider answers, and what is asked of one, to the contract
// (docs/design/machine-cloud-ops.md "Re-checks") before the manager uses it or passes it on.
//
//persona:layer library
package cloudanswer

import (
	"cmp"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extension"
)

const (
	// TextMost bounds a provider's line of text.
	TextMost        = 300
	shortMost       = 80
	displayNameMost = 200
)

// RequestOK holds an action request to its schema and to what its action takes.
func RequestOK(in wire.CloudActionRequest) bool {
	if raw, err := json.Marshal(in); err != nil || wire.ValidateJSON("CloudActionRequest", raw) != nil {
		return false
	}
	if strings.IndexFunc(in.Name, unicode.IsControl) >= 0 || strings.IndexFunc(string(in.ID), unicode.IsControl) >= 0 {
		return false
	}
	return in.Action.Valid() && in.Action != wire.CloudActionKindSnapshotList &&
		(in.Action == wire.CloudActionKindCustom) == (in.ID != "") && (!in.Reconnect || in.Action == wire.CloudActionKindStart) &&
		(in.Name == "" || in.Action == wire.CloudActionKindSnapshotCreate)
}

// Instance is inst as the hub passes it on: text on one line and clipped, only plain IP addresses, the
// console link only when it is https without credentials, only the standard actions (each once) and only the custom
// actions of declared, the provider's manifest.
func Instance(declared []wire.CloudCustomAction, inst wire.CloudInstance) wire.CloudInstance {
	inst.DisplayName = Line(inst.DisplayName, displayNameMost)
	inst.StateDetail = Line(inst.StateDetail, TextMost)
	inst.Region = Line(inst.Region, shortMost)
	inst.Zone = Line(inst.Zone, shortMost)
	inst.PublicIps = addresses(inst.PublicIps)
	inst.PrivateIps = addresses(inst.PrivateIps)
	if inst.Spec != nil {
		s := *inst.Spec
		s.Size, s.Arch, s.OS = Line(s.Size, shortMost), Line(s.Arch, 20), Line(s.OS, shortMost)
		inst.Spec = &s
	}
	if inst.Lifecycle != nil {
		l := *inst.Lifecycle
		inst.Lifecycle = &l
	}
	if !Link(inst.ConsoleURL) {
		inst.ConsoleURL = ""
	}
	var actions []wire.CloudActionKind
	for _, a := range inst.Actions {
		if slices.Contains(extension.CloudStandardActions, a) && !slices.Contains(actions, a) {
			actions = append(actions, a)
		}
	}
	inst.Actions = actions
	var custom []wire.CloudCustomActionID
	for _, id := range inst.CustomActions {
		if _, ok := Custom(declared, id); ok && !slices.Contains(custom, id) {
			custom = append(custom, id)
		}
	}
	inst.CustomActions = custom
	return inst
}

// Custom is the declaration of the custom action id among declared.
func Custom(declared []wire.CloudCustomAction, id wire.CloudCustomActionID) (wire.CloudCustomAction, bool) {
	i := slices.IndexFunc(declared, func(a wire.CloudCustomAction) bool { return a.ID == id })
	if i < 0 || id == "" {
		return wire.CloudCustomAction{}, false
	}
	return declared[i], true
}

// Rule names where an answer broke def: the definition and the JSON path of the first error, never the
// value found there.
func Rule(def string, err error) string {
	var ve *wire.ValidationError
	if !errors.As(err, &ve) || len(ve.Errors) == 0 {
		return "does not match " + def
	}
	path, _, _ := strings.Cut(ve.Errors[0], ": ")
	if !strings.HasPrefix(path, "$") {
		return "does not match " + def
	}
	return "does not match " + cmp.Or(ve.Def, def) + " at " + Line(path, TextMost)
}

// addresses are the plain IPv4 and IPv6 addresses of list (no zone, no port, no name), each once, in their order.
func addresses(list []string) []string {
	var out []string
	for _, s := range list {
		a, err := netip.ParseAddr(strings.TrimSpace(s))
		if err != nil || a.Zone() != "" {
			continue
		}
		if v := a.String(); !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// Link reports whether s is an https address with a host and without credentials.
func Link(s string) bool {
	if s == "" || strings.ContainsFunc(s, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.User == nil && u.Host != ""
}

// Line is a provider's text on one line with no control characters, clipped to most.
func Line(s string, most int) string {
	if s == "" {
		return ""
	}
	line := []rune(strings.Join(strings.FieldsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " "))
	if len(line) <= most {
		return string(line)
	}
	return string(line[:most]) + "…"
}
