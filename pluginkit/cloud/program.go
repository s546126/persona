package cloud

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"sync"

	"github.com/nwverse/persona-extensions/pluginkit"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Build makes the adapters of one run from what the user set up: one Result for every cloud_hosts contribution of the
// manifest, by its id.
type Build func(Setup) (map[string]Result, error)

// Setup is what the hub sent with initialize, as a Build reads it.
type Setup struct{ in *ext.Init }

// Config decodes the settings into out.
func (s Setup) Config(out any) error {
	if err := s.in.Config(out); err != nil {
		return &ext.Error{Message: "the configuration could not be read"}
	}
	return nil
}

// Secret is the secret name without surrounding blanks, "" when the user has not set it.
func (s Setup) Secret(name string) string { return strings.TrimSpace(s.in.Secrets[name]) }

// DataDir is the extension's own directory on the hub.
func (s Setup) DataDir() string { return s.in.Info().DataDir }

// Result is one contribution's adapter and whether the user set it up (its credentials or hosts are there, usable or
// not): only a contribution that was set up is offered to the hub.
type Result struct {
	adapter    Adapter
	configured bool
}

// NotSetUp is a contribution the user gave nothing for: what names what is missing.
func NotSetUp(what string) Result {
	return Result{adapter: failing{NotSignedIn("Not set up: add %s in this extension's settings.", what)}}
}

// Broken is a contribution that was set up and cannot work: every call answers why.
func Broken(err *Error) Result { return Result{adapter: failing{err}, configured: true} }

// Ready is an adapter's constructor's answer for a contribution that was set up. A constructor that refuses
// (credentials it cannot read) leaves a contribution that says so.
func Ready(a Adapter, err error) Result {
	if err != nil {
		return Broken(AsError(err))
	}
	return Result{adapter: a, configured: true}
}

// Token is a contribution that needs one credential and nothing else.
func Token(what, credential string, build func(credential string) (Adapter, error)) Result {
	if credential == "" {
		return NotSetUp(what)
	}
	return Ready(build(credential))
}

// Panel is a contribution that lives at an address the user gives.
type Panel struct {
	// What names it in "Not set up: …".
	What string
	// URL and Credential are the user's: both or neither.
	URL, Credential string
	// AllowHTTP lets the address be plain http. For tests only: a key must not travel in the clear, and the hub's
	// egress proxy lets a config: address through as https only.
	AllowHTTP bool
}

// Build is the panel's Result: build gets the checked address.
func (p Panel) Build(build func(base string) (Adapter, error)) Result {
	raw := strings.TrimSpace(p.URL)
	if raw == "" && p.Credential == "" {
		return NotSetUp(p.What)
	}
	if raw == "" || p.Credential == "" {
		return Broken(NotSignedIn("Not set up: %s needs both its address and its credential.", p.What))
	}
	base, err := BaseURL(raw, p.AllowHTTP)
	if err != nil {
		return Broken(err)
	}
	return Ready(build(base))
}

// BaseURL is a configured address when it is usable: https (or http when allowed), a host, no credentials in it.
func BaseURL(raw string, allowHTTP bool) (string, *Error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil {
		return "", Failed("The configured address is not a usable URL.")
	}
	if u.Scheme != "https" && !(allowHTTP && u.Scheme == "http") {
		return "", Failed("The configured address must start with https://.")
	}
	u.RawQuery, u.Fragment = "", ""
	return strings.TrimRight(u.String(), "/"), nil
}

// failing is the adapter of a contribution that cannot work.
type failing struct{ err *Error }

func (f failing) Instances(context.Context) ([]wire.CloudInstance, []string, error) {
	return nil, nil, f.err
}
func (f failing) Instance(context.Context, wire.CloudInstanceRef) (wire.CloudInstance, error) {
	return wire.CloudInstance{}, f.err
}
func (f failing) Action(context.Context, Action) (wire.CloudActionResult, error) {
	return wire.CloudActionResult{}, f.err
}
func (f failing) Snapshots(context.Context, wire.CloudInstanceRef) ([]wire.CloudSnapshot, error) {
	return nil, f.err
}

// declared is what a vendor extension's manifest says of itself: the one place its version, its contributions and
// the safety of their custom actions are written.
type declared struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	Contributes struct {
		CloudHosts []wire.CloudHostItem `json:"cloud_hosts"`
	} `json:"contributes"`
}

// NewProgram is the extension program of a vendor: manifest is its persona-extension.json as embedded, and build
// makes its adapters. Every credential comes from the hub's sealed secrets with initialize and stays in the process:
// nothing is written to disk, logged or answered.
func NewProgram(manifest []byte, build Build) ext.Program {
	packaged := pluginkit.PackagedManifest(manifest)
	var m declared
	if err := json.Unmarshal(packaged, &m); err != nil {
		panic(err)
	}
	r := &run{items: m.Contributes.CloudHosts, build: build}
	return ext.Program{
		ID: m.ID, Version: m.Version, Manifest: packaged,
		Init: func(_ context.Context, in *ext.Init, _ *ext.Hub) (map[string]any, error) {
			return r.init(in)
		},
		Namespaces: map[string]ext.Handler{ext.CloudNamespace: r.handle},
	}
}

// Main runs a vendor's program as the hub starts it.
func Main(manifest []byte, build Build) { ext.Main(NewProgram(manifest, build)) }

// run holds the providers of this run, by contribution id.
type run struct {
	items []wire.CloudHostItem
	build Build

	mu        sync.RWMutex
	providers map[string]*Provider
}

// init builds the providers and says which contributions this run has: the ones the user set up. The others stay
// registered and answer not_signed_in with what is missing, for a hub that asks anyway.
func (r *run) init(in *ext.Init) (map[string]any, error) {
	built, err := r.build(Setup{in})
	if err != nil {
		return nil, err
	}
	redactor := &Redactor{}
	for _, v := range in.Secrets {
		redactor.Add(v)
	}
	providers, active := map[string]*Provider{}, []map[string]string{}
	for _, item := range r.items {
		id := string(item.ID)
		res, ok := built[id]
		if !ok {
			res = Result{adapter: failing{NotSignedIn("This provider is not part of this version.")}}
		}
		custom := map[wire.CloudCustomActionID]wire.CloudSafety{}
		for _, a := range item.CustomActions {
			custom[a.ID] = a.Safety
		}
		providers[id] = NewProvider(res.adapter, Options{ID: id, Custom: custom, Redactor: redactor})
		if res.configured {
			active = append(active, map[string]string{"id": id})
		}
	}
	r.mu.Lock()
	r.providers = providers
	r.mu.Unlock()
	return map[string]any{"cloud_hosts": active}, nil
}

// handle answers one cloud.* call with the provider its contribution names.
func (r *run) handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	id := ext.Contribution(params)
	r.mu.RLock()
	p := r.providers[id]
	r.mu.RUnlock()
	if p == nil {
		return nil, ext.NoContribution(id)
	}
	return p.Methods().For(id)(ctx, method, params)
}
