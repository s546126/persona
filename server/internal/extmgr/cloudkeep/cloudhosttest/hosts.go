// Package cloudhosttest is a made-up cloud vendor for the manager's tests: example-hosts, an extension with two
// cloud_hosts providers.
//
//persona:layer testkit
package cloudhosttest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/extension"
	pserve "github.com/nwverse/persona/server/internal/extension/serve"
	"github.com/nwverse/persona/server/internal/rpc"
)

// Serve is example-hosts' program: two cloud_hosts providers, "main" and "broken" (whose list
// always fails with not_signed_in), writing each call's method and params as a line of JSON to CLOUD_OUT. Its
// instances live in its memory: a start turns one starting, and the next read finds it running at a new address.
func Serve() {
	out := os.Getenv("CLOUD_OUT")
	var mu sync.Mutex
	note := func(method string, params json.RawMessage) {
		if f, err := os.OpenFile(out, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			b, _ := json.Marshal(map[string]any{"method": method, "params": params})
			_, _ = f.Write(append(b, '\n'))
			_ = f.Close()
		}
	}
	insts := map[wire.CloudInstanceID]*wire.CloudInstance{
		"i-spot": {Account: "acct", ID: "i-spot", DisplayName: "Spot\nbox", State: wire.CloudInstanceStatePreempted,
			PublicIps:  []string{"203.0.113.10", "not-an-ip", "fe80::1%eth0", "203.0.113.10"},
			ConsoleURL: "https://user:secret@console.example.com/i-spot", Lifecycle: &wire.CloudLifecycle{Spot: true},
			Actions:       []wire.CloudActionKind{"start", "custom", "snapshot_list", "sync_ip", "console"},
			CustomActions: []wire.CloudCustomActionID{"renew", "probe", "undeclared"}},
		"i-run": {Account: "acct", ID: "i-run", State: wire.CloudInstanceStateRunning, PublicIps: []string{"198.51.100.7"},
			ConsoleURL: "https://console.example.com/i-run",
			Actions:    []wire.CloudActionKind{"stop", "reboot", "force_stop", "snapshot_create", "sync_ip", "console"}},
		"i-stuck": {Account: "acct", ID: "i-stuck", State: wire.CloudInstanceStateStopped, PublicIps: []string{"192.0.2.5"},
			Actions: []wire.CloudActionKind{"start"}},
	}
	ids := []wire.CloudInstanceID{"i-spot", "i-run", "i-stuck"}
	_ = pserve.Serve(context.Background(), os.Stdin, os.Stdout, pserve.Program{ID: "example-hosts", Version: "1.0.0",
		Namespaces: map[string]pserve.Handler{
			"cloud": func(ctx context.Context, method string, params json.RawMessage) (any, error) {
				mu.Lock()
				defer mu.Unlock()
				note(method, params)
				var p struct {
					Contribution string                   `json:"contribution"`
					Instance     wire.CloudInstanceRef    `json:"instance"`
					Action       wire.CloudActionKind     `json:"action"`
					Custom       wire.CloudCustomActionID `json:"custom"`
					Name         string                   `json:"name"`
				}
				_ = json.Unmarshal(params, &p)
				if p.Contribution == "broken" {
					return nil, &rpc.Error{Code: string(wire.CloudErrorCodeNotSignedIn), Message: "The API key was refused."}
				}
				switch p.Instance.ID {
				case "i-garbled":
					return map[string]any{"account": "acct", "id": "i-garbled", "state": "exploded"}, nil
				case "i-wrongid":
					return wire.CloudInstance{Account: "acct", ID: "i-other", State: wire.CloudInstanceStateRunning}, nil
				}
				inst := insts[p.Instance.ID]
				switch method {
				case "instances":
					var list wire.CloudInstanceList
					for _, id := range ids {
						list.Instances = append(list.Instances, *insts[id])
					}
					return list, nil
				case "instance":
					if inst == nil {
						return nil, &rpc.Error{Code: string(wire.CloudErrorCodeNotFound), Message: "No such instance."}
					}
					now := *inst
					if inst.State == wire.CloudInstanceStateStarting {
						inst.State = wire.CloudInstanceStateRunning
						if inst.ID == "i-spot" {
							inst.PublicIps = []string{"203.0.113.20"}
						}
					}
					return now, nil
				case "snapshots":
					return wire.CloudSnapshotList{Snapshots: []wire.CloudSnapshot{{ID: "snap-0", Name: "Before\tupgrade", State: wire.CloudSnapshotStateReady}}}, nil
				case "action":
					switch p.Action {
					case "start":
						inst.State = wire.CloudInstanceStateStarting
						return wire.CloudActionResult{Status: wire.CloudActionStatusAccepted}, nil
					case "stop", "reboot":
						return wire.CloudActionResult{Status: wire.CloudActionStatusAccepted}, nil
					case "force_stop":
						return wire.CloudActionResult{Status: wire.CloudActionStatusDone}, nil
					case "sync_ip":
						return wire.CloudActionResult{Status: wire.CloudActionStatusDone, Instance: inst}, nil
					case "console":
						if inst.ID == "i-spot" {
							return wire.CloudActionResult{Status: wire.CloudActionStatusDone, URL: "http://console.example.com/plain"}, nil
						}
						return wire.CloudActionResult{Status: wire.CloudActionStatusDone, URL: "https://console.example.com/signed?t=1"}, nil
					case "custom":
						if p.Custom == "probe" && inst.ID == "i-spot" {
							inst.PublicIps = nil // the vendor took the address back while the instance is preempted
						}
						return wire.CloudActionResult{Status: wire.CloudActionStatusDone, Message: "Renewed\nuntil next year (" + string(p.Custom) + ")"}, nil
					case "snapshot_create":
						switch p.Name {
						case "refuse":
							return wire.CloudActionResult{Status: wire.CloudActionStatusRefused, Message: "Quota of snapshots reached."}, nil
						case string(wire.CloudErrorCodeCapacity), string(wire.CloudErrorCodeNotSignedIn), string(wire.CloudErrorCodeInvalidState),
							string(wire.CloudErrorCodeRateLimited):
							return nil, &rpc.Error{Code: p.Name, Message: "The vendor said " + p.Name}
						case "explode":
							return nil, &rpc.Error{Code: string(wire.CloudErrorCodeFailed), Message: "Internal\nerror"}
						}
						return wire.CloudActionResult{Status: wire.CloudActionStatusDone,
							Snapshot: &wire.CloudSnapshot{ID: "snap-1", Name: p.Name, State: wire.CloudSnapshotStateCreating}}, nil
					}
				}
				return nil, pserve.UnknownMethod(method)
			}}})
}

// Package writes example-hosts' package, whose program is this test binary running Serve and writes its calls to out.
func Package(t *testing.T, out string) string {
	dir := t.TempDir()
	self, _ := os.Executable()
	_ = os.MkdirAll(filepath.Join(dir, "bin"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "bin", "hosts"), []byte("#!/bin/sh\nPERSONA_TEST_PLUGIN=cloud exec "+self+" \"$@\"\n"), 0o755)
	manifest := fmt.Sprintf(`{"manifest_version": 1, "id": "example-hosts", "name": "Example Hosts", "version": "1.0.0",
		"activation_events": ["on_startup"], "engines": {"plugin_protocol": 1},
		"runtime": {"command": {%q: "bin/hosts"}, "env": {"CLOUD_OUT": %q}},
		"contributes": {"cloud_hosts": [
			{"id": "main", "name": "Example Hosts", "vendor": "examplehosts", "custom_actions": [
				{"id": "renew", "title": "Renew", "safety": "confirm", "confirm": "Renew this server for another term?"},
				{"id": "probe", "title": "Keep-alive check", "safety": "read"}]},
			{"id": "broken", "name": "Broken Hosts", "vendor": "brokenhosts"}]}}`,
		runtime.GOOS+"-"+runtime.GOARCH, out)
	_ = os.WriteFile(filepath.Join(dir, extension.ManifestFile), []byte(manifest), 0o644)
	return dir
}
