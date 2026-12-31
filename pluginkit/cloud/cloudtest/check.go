package cloudtest

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud"
	"github.com/nwverse/persona/sdk/go/exttest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Check is the test every vendor extension runs without a vendor: the protocol, the rules a manifest that speaks for a
// cloud vendor keeps, and what the program answers before the user has set anything up. build is the extension's own.
func Check(t *testing.T, manifest []byte, build cloud.Build) {
	t.Helper()
	prog := cloud.NewProgram(manifest, build)
	t.Run("protocol", func(t *testing.T) {
		res := exttest.Check(t, prog.Manifest, exttest.Serve(t, prog))
		if got := string(res.Contributes["cloud_hosts"]); got != "[]" {
			t.Errorf("with nothing set up the program offers %s, want []", got)
		}
	})
	var m wire.Manifest
	if err := json.Unmarshal(prog.Manifest, &m); err != nil {
		t.Fatal(err)
	}
	t.Run("manifest", func(t *testing.T) { checkManifest(t, &m, prog.Manifest) })
	t.Run("not set up", func(t *testing.T) {
		h := Start(t, manifest, build, nil, nil)
		for _, c := range hosts(t, prog.Manifest) {
			id := string(c.ID)
			err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: id, Locale: "en"}, nil)
			if Code(err) != wire.CloudErrorCodeNotSignedIn {
				t.Errorf("%s: cloud.instances answers %v, want not_signed_in", id, err)
			}
			err = h.Call("cloud.action", wire.CloudActionParams{Contribution: id, Locale: "en",
				Instance: wire.CloudInstanceRef{Account: "a", ID: "b"}, Action: wire.CloudActionKindStart, RequestID: "not-set-up"}, nil)
			if Code(err) != wire.CloudErrorCodeNotSignedIn {
				t.Errorf("%s: cloud.action answers %v, want not_signed_in", id, err)
			}
		}
		if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: "nope", Locale: "en"}, nil); string(Code(err)) != wire.ErrorCodeNoContribution {
			t.Errorf("an unknown contribution answers %v, want no_contribution", err)
		}
	})
}

// hosts are the manifest's cloud_hosts contributions.
func hosts(t testing.TB, manifest []byte) []wire.CloudHostItem {
	t.Helper()
	var m struct {
		Contributes struct {
			CloudHosts []wire.CloudHostItem `json:"cloud_hosts"`
		} `json:"contributes"`
	}
	if err := json.Unmarshal(manifest, &m); err != nil {
		t.Fatal(err)
	}
	return m.Contributes.CloudHosts
}

// credentialWords are what a setting that should have been a secret is usually called.
var credentialWords = []string{"key", "token", "secret", "password", "credential", "hash"}

// checkManifest holds a vendor's manifest to what the hub cannot see from outside: no credential among the plain
// settings, no key sent in the clear, a network list that names hosts, and a question before every write of its own.
func checkManifest(t *testing.T, m *wire.Manifest, raw []byte) {
	items := hosts(t, raw)
	if len(items) == 0 {
		t.Error("the manifest contributes no cloud_hosts")
	}
	for _, c := range items {
		for _, a := range c.CustomActions {
			if !a.Safety.Valid() || (a.Safety != wire.CloudSafetyRead && strings.TrimSpace(a.Confirm) == "") {
				t.Errorf("%s/%s: safety %q needs a confirmation sentence", c.ID, a.ID, a.Safety)
			}
		}
	}
	var rest struct {
		Configuration struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"configuration"`
		Permissions map[string]json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal(raw, &rest); err != nil {
		t.Fatal(err)
	}
	for field := range rest.Configuration.Properties {
		for _, word := range credentialWords {
			if slices.Contains(strings.Split(field, "_"), word) {
				t.Errorf("the setting %q looks like a credential: declare it under secrets", field)
			}
		}
	}
	var network []string
	if err := json.Unmarshal(rest.Permissions["network"], &network); err != nil || len(network) == 0 {
		t.Errorf("permissions.network must name the hosts the vendor is reached at: %v", err)
	}
	for _, entry := range network {
		if entry == "*" || strings.HasSuffix(entry, ":http") {
			t.Errorf("permissions.network %q: name the vendor's own https hosts", entry)
		}
	}
	for name := range rest.Permissions {
		if name != "network" {
			t.Errorf("permissions.%s: a vendor extension needs the vendor's hosts and nothing of the hub's", name)
		}
	}
}

// Start runs the extension against a fake hub with the given settings and secrets.
func Start(t testing.TB, manifest []byte, build cloud.Build, config any, secrets map[string]string) *exttest.Host {
	t.Helper()
	prog := cloud.NewProgram(manifest, build)
	raw := json.RawMessage("{}")
	if config != nil {
		var err error
		if raw, err = json.Marshal(config); err != nil {
			t.Fatal(err)
		}
	}
	return exttest.StartWith(t, prog.Manifest, exttest.Serve(t, prog), func(p *wire.InitializeParams) {
		p.Config, p.Secrets = raw, secrets
	})
}

// Offered are the contributions the run offers, in the manifest's order.
func Offered(t testing.TB, h *exttest.Host) []string {
	t.Helper()
	var got []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(h.Init.Contributes["cloud_hosts"], &got); err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, g := range got {
		ids = append(ids, g.ID)
	}
	return ids
}

// Reads lists contribution's instances and reads each back by the name the list gave it, as the hub does before
// every action. Nothing answered may carry one of secrets.
func Reads(t testing.TB, h *exttest.Host, contribution string, secrets ...string) []wire.CloudInstance {
	t.Helper()
	var list wire.CloudInstanceList
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: contribution, Locale: "en", Refresh: true}, &list); err != nil {
		t.Fatalf("%s: cloud.instances: %v", contribution, err)
	}
	noLeakIn(t, list, secrets)
	for _, in := range list.Instances {
		var one wire.CloudInstance
		ref := wire.CloudInstanceRef{Account: in.Account, ID: in.ID}
		if err := h.Call("cloud.instance", wire.CloudInstanceParams{Contribution: contribution, Locale: "en", Instance: ref}, &one); err != nil {
			t.Fatalf("%s: cloud.instance %v: %v", contribution, ref, err)
		}
		if one.Account != in.Account || one.ID != in.ID {
			t.Fatalf("%s: asked for %v, answered %s/%s", contribution, ref, one.Account, one.ID)
		}
		noLeakIn(t, one, secrets)
	}
	return list.Instances
}

// Once asks for one action twice with the same request id, as a hub does whose first answer was lost, and fails
// unless the vendor heard of it exactly once (sent counts what reached the vendor). It returns the answer.
func Once(t testing.TB, h *exttest.Host, a wire.CloudActionParams, sent func() int, secrets ...string) (wire.CloudActionResult, error) {
	t.Helper()
	if a.Locale == "" {
		a.Locale = "en"
	}
	if a.RequestID == "" {
		a.RequestID = wire.CloudRequestID(fmt.Sprintf("once-%s-%s", a.Action, a.Custom))
	}
	before := sent()
	var res wire.CloudActionResult
	var err error
	for range 2 {
		res = wire.CloudActionResult{}
		err = h.Call("cloud.action", a, &res)
		noLeakIn(t, res, secrets)
		if err != nil {
			NoLeak(t, err.Error(), secrets...)
		}
	}
	if n := sent() - before; n != 1 {
		t.Fatalf("%s: one request id reached the vendor %d times", a.Action, n)
	}
	return res, err
}

func noLeakIn(t testing.TB, v any, secrets []string) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	NoLeak(t, string(raw), secrets...)
}

// Refuses starts a panel's extension the two ways it must not work, and neither may reach the network: an address
// without its credential, and an address that would carry the credential in the clear. config makes the settings from
// the address, secrets are complete and usable.
func Refuses(t *testing.T, manifest []byte, build cloud.Build, contribution string, config func(address string) any, secrets map[string]string) {
	t.Helper()
	ask := func(h *exttest.Host) error {
		if !slices.Contains(Offered(t, h), contribution) {
			t.Fatalf("%s is not offered, so its problem would not be shown", contribution)
		}
		return h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: contribution, Locale: "en"}, nil)
	}
	if err := ask(Start(t, manifest, build, config("https://panel.example.com"), nil)); Code(err) != wire.CloudErrorCodeNotSignedIn {
		t.Errorf("an address without its credential answers %v, want not_signed_in", err)
	}
	err := ask(Start(t, manifest, build, config("http://panel.example.com:8006"), secrets))
	if Code(err) != wire.CloudErrorCodeFailed || !strings.Contains(err.Error(), "https://") {
		t.Fatalf("a plain http address answers %v, want failed and the word https://", err)
	}
	for _, s := range secrets {
		NoLeak(t, err.Error(), s)
	}
}
