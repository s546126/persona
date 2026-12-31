package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extmgr/cloudkeep/cloudhosttest"
	"github.com/nwverse/persona/server/internal/i18n"
)

// cloudDevices are the computers as the devices list them; Reconnect brings one online when it may come back.
type cloudDevices struct {
	mu         sync.Mutex
	online     map[string]bool
	comesBack  map[string]bool
	reconnects []string
}

func (d *cloudDevices) Has(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, ok := d.online[id]
	return ok
}

func (d *cloudDevices) CallNode(context.Context, string, string, json.RawMessage) (json.RawMessage, error) {
	return nil, errors.New("no node here")
}

func (d *cloudDevices) Views() []devices.View {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []devices.View
	for _, id := range slices.Sorted(func(yield func(string) bool) {
		for id := range d.online {
			if !yield(id) {
				return
			}
		}
	}) {
		out = append(out, devices.View{Summary: devices.Summary{ID: id, Name: "Server " + id, Online: d.online[id]}})
	}
	return out
}

func (d *cloudDevices) Reconnect(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.reconnects = append(d.reconnects, id)
	if d.comesBack[id] {
		d.online[id] = true
	}
	return nil
}

func (d *cloudDevices) remove(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.online, id)
}

func (d *cloudDevices) reconnected() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.reconnects)
}

// cloudStore is the extensions' test store that also reads the audit back.
type cloudStore struct{ *extensionStore }

func (s cloudStore) ExtensionAudits(_ context.Context, plugin string, limit int) ([]db.ExtensionAudit, error) {
	var out []db.ExtensionAudit
	rows := s.audits()
	at := time.Now()
	for i := len(rows) - 1; i >= 0 && len(out) < limit; i-- {
		if plugin == "" || rows[i].plugin == plugin {
			out = append(out, db.ExtensionAudit{Plugin: rows[i].plugin, Action: rows[i].action, Actor: rows[i].actor, Detail: rows[i].detail,
				At: at.Add(time.Duration(i) * time.Millisecond)})
		}
	}
	return out, nil
}

// cloudActionCalls counts the cloud.action calls the program heard (its handler is told the method without the
// namespace).
func cloudActionCalls(t *testing.T, out string) int {
	n := 0
	for _, c := range offloadCalls(t, out) {
		if c["method"] == "action" || c["method"] == "cloud.action" {
			n++
		}
	}
	return n
}

// fastCloudRecovery has h's recoveries run in milliseconds, for up to reconnect once the server runs.
func fastCloudRecovery(h *Manager, reconnect time.Duration) {
	recoveries, _ := h.cloudBack()
	recoveries.Within(3*time.Second, reconnect, 10*time.Millisecond)
}

// The cloud routes end to end against a provider program: listing, binding, the gates, the actions with every
// re-check, snapshots, the audit, start-and-reconnect, and a provider switched off.
func TestCloudRoutes(t *testing.T) {
	h := newTestManager(t)
	fastCloudRecovery(h, 300*time.Millisecond)
	store := cloudStore{newExtensionStore()}
	h.store = store
	devs := &cloudDevices{online: map[string]bool{"mac-spot": false, "mac-run": true, "mac-other": true, "mac-stuck": false},
		comesBack: map[string]bool{"mac-spot": true}}
	h.opts.Devices = devs
	startTestExtensions(t, h)
	mux := h.routes()
	master := h.cfg.Token
	out := filepath.Join(t.TempDir(), "calls.jsonl")
	c, pv := call(t, mux, "POST", "/api/v1/plugins/-/preview", master, `{"source": "dir:`+cloudhosttest.Package(t, out)+`"}`)
	if c != 200 {
		t.Fatalf("preview %d %v", c, pv)
	}
	if c, body := call(t, mux, "POST", "/api/v1/plugins/-/install", master, fmt.Sprintf(`{"preview_id": %q, "permissions_digest": %q}`, pv["preview_id"], pv["permissions_digest"])); c != 200 {
		t.Fatalf("install: %d %v", c, body)
	}
	var hosts map[string]any
	waitLong(t, "the provider answering", func() bool {
		c, body := call(t, mux, "GET", "/api/v1/extensions/-/cloud/instances", master, "")
		hosts = body
		list, _ := body["hosts"].([]any)
		return c == 200 && len(list) == 3
	})

	// Providers: the enabled contributions, no program asked.
	before := len(offloadCalls(t, out))
	c, providers := call(t, mux, "GET", "/api/v1/extensions/-/cloud", master, "")
	if c != 200 || fmt.Sprint(providers["providers"]) != "[map[extension:example-hosts id:main name:Example Hosts vendor:examplehosts] "+
		"map[extension:example-hosts id:broken name:Broken Hosts vendor:brokenhosts]]" || len(offloadCalls(t, out)) != before {
		t.Fatalf("providers %d %v", c, providers)
	}
	// Instances: the failing provider is a problem, the other's instances are listed, re-checked.
	problems, _ := hosts["problems"].([]any)
	if len(problems) != 1 || problems[0].(map[string]any)["code"] != "not_signed_in" || problems[0].(map[string]any)["provider"] != "broken" ||
		problems[0].(map[string]any)["error"] == "" {
		t.Fatalf("problems %v", hosts["problems"])
	}
	spot := hosts["hosts"].([]any)[0].(map[string]any)
	inst := spot["instance"].(map[string]any)
	if fmt.Sprint(inst["public_ips"]) != "[203.0.113.10]" || inst["console_url"] != nil || inst["display_name"] != "Spot box" ||
		fmt.Sprint(inst["actions"]) != "[start snapshot_list sync_ip console]" || fmt.Sprint(inst["custom_actions"]) != "[renew probe]" {
		t.Fatalf("re-checked instance %v", inst)
	}
	if got := fmt.Sprint(spot["actions"]); got != "[map[action:start safety:confirm] map[action:snapshot_list safety:read] map[action:sync_ip safety:read] "+
		"map[action:console safety:read] map[action:custom confirm_text:Renew this server for another term? id:renew safety:confirm title:Renew] "+
		"map[action:custom id:probe safety:read title:Keep-alive check]]" {
		t.Fatalf("host actions %s", got)
	}
	if spot["machine_id"] != nil {
		t.Fatalf("an unbound host names a computer: %v", spot)
	}

	// Binding.
	bind := func(mid, instance string) (int, map[string]any) {
		return call(t, mux, "PUT", "/api/v1/machines/"+mid+"/cloud", master,
			fmt.Sprintf(`{"extension": "example-hosts", "provider": "main", "account": "acct", "instance": %q}`, instance))
	}
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac-run/cloud", master, ""); c != 200 || body["bound"] != false || len(body) != 1 {
		t.Fatalf("unbound %d %v", c, body)
	}
	if c, body := bind("mac-run", "i-run"); c != 200 || body["bound"] != true || body["host"].(map[string]any)["machine_id"] != "mac-run" ||
		body["binding"].(map[string]any)["public_ip"] != "198.51.100.7" || body["binding"].(map[string]any)["vendor"] != "examplehosts" {
		t.Fatalf("bind %d %v", c, body)
	}
	if c, body := bind("mac-spot", "i-spot"); c != 200 {
		t.Fatalf("bind spot %d %v", c, body)
	}
	if c, body := bind("mac-stuck", "i-stuck"); c != 200 {
		t.Fatalf("bind stuck %d %v", c, body)
	}
	if c, body := bind("mac-other", "i-run"); c != 409 || body["code"] != "already_bound" || body["machine_id"] != "mac-run" || body["error"] == "" {
		t.Fatalf("already bound %d %v", c, body)
	}
	for _, tc := range []struct {
		mid, instance string
		status        int
		code          string
	}{
		{"mac-other", "i-missing", 404, "not_found"},
		{"mac-other", "i-garbled", 502, "plugin_failed"},
		{"mac-other", "i-wrongid", 502, "plugin_failed"},
		{"nowhere", "i-run", 404, "not_found"},
	} {
		if c, body := bind(tc.mid, tc.instance); c != tc.status || body["code"] != tc.code || body["error"] == "" {
			t.Errorf("bind %s to %s: %d %v, want %d %s", tc.mid, tc.instance, c, body, tc.status, tc.code)
		}
	}
	for _, body := range []string{`{"extension": "example-hosts", "provider": "main", "account": "acct"}`,
		`{"extension": "example-hosts", "provider": "main", "account": "acct", "instance": "i-run", "extra": 1}`} {
		if c, got := call(t, mux, "PUT", "/api/v1/machines/mac-other/cloud", master, body); c != 400 || got["code"] != "bad_request" {
			t.Errorf("bind %s: %d %v", body, c, got)
		}
	}
	if c, body := call(t, mux, "PUT", "/api/v1/machines/mac-other/cloud", master, `{"extension": "example-hosts", "provider": "nobody", "account": "a", "instance": "b"}`); c != 404 || body["code"] != "not_found" {
		t.Errorf("an unknown provider: %d %v", c, body)
	}
	c, list := call(t, mux, "GET", "/api/v1/extensions/-/cloud/bindings", master, "")
	if bs, _ := list["bindings"].([]any); c != 200 || len(bs) != 3 {
		t.Fatalf("bindings %d %v", c, list)
	}
	if c, body := call(t, mux, "GET", "/api/v1/extensions/-/cloud/instances", master, ""); c != 200 || body["hosts"].([]any)[1].(map[string]any)["machine_id"] != "mac-run" {
		t.Fatalf("instances with bindings %d %v", c, body)
	}

	act := func(mid, body string) (int, map[string]any) {
		return call(t, mux, "POST", "/api/v1/machines/"+mid+"/cloud/actions", master, body)
	}
	// The gates: nothing reaches the program before they pass.
	n := cloudActionCalls(t, out)
	for _, tc := range []struct {
		mid, body    string
		status       int
		code, safety string
	}{
		{"mac-run", `{"action": "stop"}`, 400, "confirmation_required", "confirm"},
		{"mac-run", `{"action": "force_stop", "confirm": true}`, 400, "acknowledgement_required", "destructive"},
		{"mac-run", `{"action": "force_stop", "confirm": true, "acknowledge": "i-wrong"}`, 400, "acknowledgement_required", "destructive"},
		{"mac-spot", `{"action": "custom", "id": "renew"}`, 400, "confirmation_required", "confirm"},
		// Not offered now (a running instance offers no start): refused before the gate, so nobody confirms it.
		{"mac-run", `{"action": "start"}`, 422, "unsupported", ""},
		{"mac-run", `{"action": "snapshot_create"}`, 400, "confirmation_required", "confirm"},
		{"mac-run", `{"action": "start", "confirm": true}`, 422, "unsupported", ""},
		{"mac-spot", `{"action": "custom", "id": "undeclared", "confirm": true}`, 422, "unsupported", ""},
		{"mac-run", `{"action": "snapshot_list"}`, 400, "bad_request", ""},
		{"mac-run", `{"action": "teleport", "confirm": true}`, 400, "bad_request", ""},
		{"mac-run", `{"action": "stop", "confirm": true, "reconnect": true}`, 400, "bad_request", ""},
		{"mac-run", `{"action": "custom", "confirm": true}`, 400, "bad_request", ""},
		{"mac-other", `{"action": "stop", "confirm": true}`, 404, "not_bound", ""},
		{"mac-run", `{"action": "snapshot_create", "confirm": true, "name": "` + strings.Repeat("n", 81) + `"}`, 400, "bad_request", ""},
		{"mac-run", `{"action": "snapshot_create", "confirm": true, "name": "nightly\nrun"}`, 400, "bad_request", ""},
	} {
		c, body := act(tc.mid, tc.body)
		if c != tc.status || body["code"] != tc.code || body["error"] == "" || (tc.safety != "" && body["safety"] != tc.safety) {
			t.Errorf("%s %s: %d %v, want %d %s", tc.mid, tc.body, c, body, tc.status, tc.code)
		}
	}
	// An approval given for another binding than the computer has now acts on nothing.
	stale := wire.CloudBinding{Extension: "example-hosts", Provider: "main", Account: "acct", Instance: "i-spot"}
	if _, f := h.cloudAct(context.Background(), i18n.En, "test", h.machineByID("mac-run"),
		wire.CloudActionRequest{Action: wire.CloudActionKindStop, Confirm: true}, &stale); f == nil || f.code != codeCloudBadRequest {
		t.Errorf("an action approved for another binding: %+v", f)
	}
	if got := cloudActionCalls(t, out); got != n {
		t.Fatalf("the program heard %d actions before a gate passed", got-n)
	}

	// Actions that pass.
	if c, body := act("mac-run", `{"action": "stop", "confirm": true}`); c != 202 || body["status"] != "accepted" {
		t.Errorf("stop %d %v", c, body)
	}
	if got := cloudActionCalls(t, out); got != n+1 {
		t.Fatalf("the program heard %d actions for one that passed the gate", got-n)
	}
	if c, body := act("mac-run", `{"action": "force_stop", "confirm": true, "acknowledge": "i-run"}`); c != 200 || body["status"] != "done" {
		t.Errorf("force stop %d %v", c, body)
	}
	if c, body := act("mac-run", `{"action": "sync_ip"}`); c != 200 || body["host"] == nil {
		t.Errorf("sync ip %d %v", c, body)
	}
	if c, body := act("mac-run", `{"action": "console"}`); c != 200 || body["url"] != "https://console.example.com/signed?t=1" {
		t.Errorf("console %d %v", c, body)
	}
	if c, body := act("mac-spot", `{"action": "console"}`); c != 502 || body["code"] != "plugin_failed" {
		t.Errorf("a console link that is not https %d %v", c, body)
	}
	if c, body := act("mac-spot", `{"action": "custom", "id": "renew", "confirm": true}`); c != 200 || body["message"] != "Renewed until next year (renew)" {
		t.Errorf("custom renew %d %v", c, body)
	}
	if c, body := act("mac-spot", `{"action": "custom", "id": "probe"}`); c != 200 || body["status"] != "done" {
		t.Errorf("custom probe (read) %d %v", c, body)
	}
	// Read without an address (the probe made the vendor take it back), the binding keeps the last one it had.
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac-spot/cloud", master, ""); c != 200 ||
		body["binding"].(map[string]any)["public_ip"] != "203.0.113.10" || body["host"].(map[string]any)["instance"].(map[string]any)["public_ips"] != nil {
		t.Fatalf("the computer with no address now %d %v", c, body)
	}
	if c, body := act("mac-run", `{"action": "snapshot_create", "confirm": true, "name": "nightly"}`); c != 200 || body["snapshot"].(map[string]any)["id"] != "snap-1" {
		t.Errorf("snapshot %d %v", c, body)
	}
	// What a provider answers with a code.
	for _, tc := range []struct {
		name   string
		status int
		code   string
	}{
		{"capacity", 503, "capacity"},
		{"not_signed_in", 409, "not_signed_in"},
		{"invalid_state", 409, "invalid_state"},
		{"rate_limited", 429, "rate_limited"},
		{"refuse", 422, "refused"},
		{"explode", 502, "plugin_failed"},
	} {
		c, body := act("mac-run", fmt.Sprintf(`{"action": "snapshot_create", "confirm": true, "name": %q}`, tc.name))
		if c != tc.status || body["code"] != tc.code || body["error"] == "" || body["detail"] == "" || strings.ContainsAny(fmt.Sprint(body["detail"]), "\n") {
			t.Errorf("snapshot %s: %d %v, want %d %s", tc.name, c, body, tc.status, tc.code)
		}
	}

	// A client that went away after the gate passed neither cancels the write nor leaves it audited as failed.
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	audited, heard := len(store.audits()), cloudActionCalls(t, out)
	if res, f := h.cloudAct(gone, i18n.En, "test", h.machineByID("mac-run"),
		wire.CloudActionRequest{Action: wire.CloudActionKindSnapshotCreate, Confirm: true, Name: "gone"}, nil); f != nil || res.Snapshot == nil {
		t.Fatalf("a write whose client went away: %+v %+v", res, f)
	}
	if got := store.audits(); cloudActionCalls(t, out) != heard+1 || len(got) != audited+1 || !strings.Contains(string(got[len(got)-1].detail), `"outcome":"done"`) {
		t.Fatalf("a write whose client went away: %d calls, audit %+v", cloudActionCalls(t, out)-heard, got[audited:])
	}

	// Snapshots.
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac-spot/cloud/snapshots", master, ""); c != 200 ||
		fmt.Sprint(body["snapshots"]) != "[map[id:snap-0 name:Before upgrade state:ready]]" {
		t.Errorf("snapshots %d %v", c, body)
	}
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac-run/cloud/snapshots", master, ""); c != 422 || body["code"] != "unsupported" {
		t.Errorf("snapshots of an instance that has none %d %v", c, body)
	}

	// Start and reconnect: the instance comes back at another address and the computer reconnects.
	c, started := act("mac-spot", `{"action": "start", "confirm": true, "reconnect": true}`)
	if c != 202 || started["recovery"].(map[string]any)["phase"] != "starting" {
		t.Fatalf("start and reconnect %d %v", c, started)
	}
	var view map[string]any
	waitLong(t, "the recovery ending", func() bool {
		_, view = call(t, mux, "GET", "/api/v1/machines/mac-spot/cloud", master, "")
		rec, _ := view["recovery"].(map[string]any)
		return rec != nil && (rec["phase"] == "done" || rec["phase"] == "failed")
	})
	if rec := view["recovery"].(map[string]any); rec["phase"] != "done" || rec["ip_changed"] != true || !slices.Contains(devs.reconnected(), "mac-spot") {
		t.Fatalf("recovery %v (reconnects %v)", rec, devs.reconnected())
	}
	if view["binding"].(map[string]any)["public_ip"] != "203.0.113.20" || view["host"].(map[string]any)["instance"].(map[string]any)["state"] != "running" {
		t.Fatalf("the computer after the start %v", view)
	}
	// One that never reconnects fails, saying why.
	if c, body := act("mac-stuck", `{"action": "start", "confirm": true, "reconnect": true}`); c != 202 {
		t.Fatalf("start stuck %d %v", c, body)
	}
	waitLong(t, "the stuck recovery ending", func() bool {
		_, view = call(t, mux, "GET", "/api/v1/machines/mac-stuck/cloud", master, "")
		rec, _ := view["recovery"].(map[string]any)
		return rec != nil && (rec["phase"] == "done" || rec["phase"] == "failed")
	})
	if rec := view["recovery"].(map[string]any); rec["phase"] != "failed" || rec["error"] == "" || rec["ip_changed"] == true {
		t.Fatalf("stuck recovery %v", rec)
	}

	// The audit: binds and every write, never an address or the provider's words.
	c, audit := call(t, mux, "GET", "/api/v1/machines/mac-run/cloud/audit", master, "")
	rows, _ := audit["audit"].([]any)
	if c != 200 || len(rows) == 0 {
		t.Fatalf("audit %d %v", c, audit)
	}
	events := map[string]int{}
	for _, r := range rows {
		row := r.(map[string]any)
		events[fmt.Sprint(row["event"], "/", row["action"], "/", row["outcome"])]++
		if row["machine_id"] != "mac-run" || row["extension"] != "example-hosts" || row["actor"] == "" {
			t.Errorf("audit row %v", row)
		}
	}
	for _, want := range []string{"cloud_bind/<nil>/done", "cloud_action/stop/accepted", "cloud_action/force_stop/done",
		"cloud_action/snapshot_create/done", "cloud_action/snapshot_create/refused", "cloud_action/snapshot_create/failed"} {
		if events[want] == 0 {
			t.Errorf("no audit row %s in %v", want, events)
		}
	}
	for k := range events {
		if strings.Contains(k, "sync_ip") || strings.Contains(k, "console") {
			t.Errorf("a read was audited: %s", k)
		}
	}
	for _, row := range store.audits() {
		if s := string(row.detail); strings.Contains(s, "203.0.113") || strings.Contains(s, "198.51.100") || strings.Contains(s, "vendor said") ||
			strings.Contains(s, "acct") {
			t.Errorf("audit detail says too much: %s", s)
		}
	}
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac-run/cloud/audit?limit=x", master, ""); c != 400 || body["code"] != "bad_request" {
		t.Errorf("bad limit %d %v", c, body)
	}

	// A recovery whose binding goes stops: it reconnects nothing more.
	fastCloudRecovery(h, 5*time.Second)
	asked := len(devs.reconnected())
	// Started by a client that went away at once: the recovery begins all the same.
	if res, f := h.cloudAct(gone, i18n.En, "test", h.machineByID("mac-stuck"),
		wire.CloudActionRequest{Action: wire.CloudActionKindStart, Confirm: true, Reconnect: true}, nil); f != nil || res.Recovery == nil {
		t.Fatalf("start stuck again by a client that went away: %+v %+v", res, f)
	}
	waitLong(t, "the second recovery reconnecting", func() bool { return len(devs.reconnected()) > asked })

	// Unbinding, audited.
	if c, body := call(t, mux, "DELETE", "/api/v1/machines/mac-stuck/cloud", master, ""); c != 200 || body["bound"] != false {
		t.Fatalf("unbind %d %v", c, body)
	}
	// Its goroutine ends well before the reconnect wait (5 s, a Reconnect every 50 ms) would end it: had the unbind not
	// stopped it, it would have asked again many times by then.
	asked = len(devs.reconnected())
	waitLong(t, "the forgotten recovery's goroutine ending", func() bool { return h.cloud.recoveries.Live() == 0 })
	if got := len(devs.reconnected()); got > asked+1 || h.cloud.recoveries.Of("mac-stuck") != nil {
		t.Fatalf("a forgotten recovery reconnected %d more times (%v)", got-asked, h.cloud.recoveries.Of("mac-stuck"))
	}
	_, audit = call(t, mux, "GET", "/api/v1/machines/mac-stuck/cloud/audit?limit=1", master, "")
	if rows, _ := audit["audit"].([]any); len(rows) != 1 || rows[0].(map[string]any)["event"] != "cloud_unbind" {
		t.Fatalf("unbind audit %v", audit)
	}
	// A computer the devices no longer list is dropped from the bindings.
	devs.remove("mac-spot")
	if _, list := call(t, mux, "GET", "/api/v1/extensions/-/cloud/bindings", master, ""); len(list["bindings"].([]any)) != 1 {
		t.Fatalf("bindings after a computer went: %v", list)
	}

	// Only a device with full credentials.
	for _, p := range []principal{{ID: "watch", Role: roleAnswer}, {Role: roleFull, Extension: "example-hosts"}} {
		for _, r := range []*http.Request{httptest.NewRequest("GET", "/api/v1/extensions/-/cloud", nil),
			httptest.NewRequest("GET", "/api/v1/extensions/-/cloud/bindings", nil),
			httptest.NewRequest("GET", "/api/v1/machines/mac-run/cloud", nil),
			httptest.NewRequest("POST", "/api/v1/extensions/-/cloud/actions", strings.NewReader("{}")),
			httptest.NewRequest("PUT", "/api/v1/machines/mac-run/cloud/keep", strings.NewReader("{}")),
			httptest.NewRequest("POST", "/api/v1/machines/mac-run/cloud/actions", strings.NewReader(`{"action": "stop", "confirm": true}`))} {
			rec := httptest.NewRecorder()
			h.apiMux.ServeHTTP(rec, r.WithContext(withPrincipal(r.Context(), p)))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"read_only"`) {
				t.Errorf("%+v %s: %d %s", p, r.URL, rec.Code, rec.Body)
			}
		}
	}

	// A provider switched off: the binding stands, the computer's page says why, actions are refused.
	if c, body := call(t, mux, "PUT", "/api/v1/extensions/example-hosts/-/enabled", master, `{"enabled": false}`); c != 200 {
		t.Fatalf("disable %d %v", c, body)
	}
	c, view = call(t, mux, "GET", "/api/v1/machines/mac-run/cloud", master, "")
	if pr, _ := view["problem"].(map[string]any); c != 200 || view["bound"] != true || pr == nil || pr["code"] != "provider_off" || pr["error"] == "" || view["host"] != nil {
		t.Fatalf("provider off %d %v", c, view)
	}
	if c, body := act("mac-run", `{"action": "stop", "confirm": true}`); c != 409 || body["code"] != "provider_off" {
		t.Errorf("an action with the provider off %d %v", c, body)
	}
	if _, list := call(t, mux, "GET", "/api/v1/extensions/-/cloud/bindings", master, ""); len(list["bindings"].([]any)) != 1 {
		t.Fatalf("bindings with the provider off: %v", list)
	}
	if _, body := call(t, mux, "GET", "/api/v1/extensions/-/cloud", master, ""); len(body["providers"].([]any)) != 0 {
		t.Fatalf("providers when off: %v", body)
	}
}

// Without a database the bindings are empty and cannot be written.
func TestCloudNoDatabase(t *testing.T) {
	h := newTestManager(t)
	h.opts.Devices = &cloudDevices{online: map[string]bool{"mac": true}}
	mux := h.routes()
	master := h.cfg.Token
	if c, body := call(t, mux, "GET", "/api/v1/extensions/-/cloud/bindings", master, ""); c != 200 || fmt.Sprint(body["bindings"]) != "[]" {
		t.Fatalf("bindings %d %v", c, body)
	}
	if c, body := call(t, mux, "GET", "/api/v1/extensions/-/cloud", master, ""); c != 200 || fmt.Sprint(body["providers"]) != "[]" {
		t.Fatalf("providers %d %v", c, body)
	}
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac/cloud", master, ""); c != 200 || body["bound"] != false {
		t.Fatalf("machine %d %v", c, body)
	}
	if c, body := call(t, mux, "PUT", "/api/v1/machines/mac/cloud", master, `{"extension": "x", "provider": "y", "account": "a", "instance": "b"}`); c != 503 || body["code"] != "no_database" {
		t.Fatalf("bind %d %v", c, body)
	}
	if c, body := call(t, mux, "DELETE", "/api/v1/machines/mac/cloud", master, ""); c != 503 || body["code"] != "no_database" {
		t.Fatalf("unbind %d %v", c, body)
	}
	if c, body := call(t, mux, "GET", "/api/v1/machines/mac/cloud/audit", master, ""); c != 200 || fmt.Sprint(body["audit"]) != "[]" {
		t.Fatalf("audit %d %v", c, body)
	}
}

// A binding made before its extension was renamed is still its instance's: the instance lists its computer and no
// second computer can be bound to it.
func TestCloudBindingRenamedExtension(t *testing.T) {
	h := newTestManager(t)
	h.extensions = newExtensions(h.cfg.dir, nil, h.logf)
	manifest := json.RawMessage(`{"manifest_version": 1, "id": "new-hosts", "name": "Example Hosts", "version": "1.0.0",
		"engines": {"plugin_protocol": 1}, "runtime": {"command": "bin/hosts"}, "activation_events": ["on_startup"],
		"contributes": {"cloud_hosts": [{"id": "main", "name": "Example Hosts", "vendor": "examplehosts"}]}}`)
	store := newExtensionStore()
	store.rows["new-hosts"] = extension.Record{ID: "new-hosts", StorageID: "old-hosts", PreviousID: "old-hosts", Aliases: []string{"old-hosts"},
		Source: extension.SourceInstalled, Version: "1.0.0", Manifest: manifest, Enabled: true, InstalledAt: time.Now().UTC()}
	reg := extension.NewRegistry(h.extensions.root, store, nil, 0)
	if err := reg.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	h.extensions.reg = reg
	if got := reg.CanonicalID("old-hosts"); got != "new-hosts" {
		t.Fatalf("the old id names %q", got)
	}
	list := []wire.CloudBinding{{MachineID: "mac-a", Extension: "old-hosts", Provider: "main", Account: "acct", Instance: "i-1"}}
	p := cloudProvider{extension: "new-hosts", contribution: "main"}
	if b := h.cloudBindingFor(list, p, "acct", "i-1"); b == nil || b.MachineID != "mac-a" {
		t.Fatalf("the renamed extension's binding: %+v", b)
	}
	if b := h.cloudBindingFor(list, p, "acct", "i-2"); b != nil {
		t.Fatalf("another instance's binding: %+v", b)
	}
	other := cloudProvider{extension: "other-hosts", contribution: "main"}
	if b := h.cloudBindingFor(list, other, "acct", "i-1"); b != nil {
		t.Fatalf("another extension's binding: %+v", b)
	}
	// The registry's provider, found by the old id too; nothing for another contribution or extension.
	if got, ok := h.cloudProviderOf("old-hosts", "main"); !ok || got.extension != "new-hosts" || got.name != "Example Hosts" ||
		got.vendor != "examplehosts" {
		t.Fatalf("the provider by its old id: %+v %v", got, ok)
	}
	if _, ok := h.cloudProviderOf("new-hosts", "nope"); ok {
		t.Fatal("no such contribution")
	}
	if _, ok := h.cloudProviderOf("other-hosts", "main"); ok {
		t.Fatal("no such extension")
	}
}

// cloudFixture is a manager with example-hosts installed, mac-spot and mac-run linked and answering.
func cloudFixture(t *testing.T) (h *Manager, mux http.Handler, devs *cloudDevices, out string) {
	t.Helper()
	h = newTestManager(t)
	fastCloudRecovery(h, 300*time.Millisecond)
	h.store = cloudStore{newExtensionStore()}
	devs = &cloudDevices{online: map[string]bool{"mac-spot": false, "mac-run": true, "mac-stuck": false}, comesBack: map[string]bool{"mac-spot": true}}
	h.opts.Devices = devs
	startTestExtensions(t, h)
	h.extensions.reg.MayRemove = nil // it asks a table the test store does not have
	mux, out = h.routes(), filepath.Join(t.TempDir(), "calls.jsonl")
	installForTest(t, h, cloudhosttest.Package(t, out))
	for mid, instance := range map[string]string{"mac-spot": "i-spot", "mac-run": "i-run"} {
		waitLong(t, "linking "+mid, func() bool {
			c, _ := call(t, mux, "PUT", "/api/v1/machines/"+mid+"/cloud", h.cfg.Token,
				fmt.Sprintf(`{"extension": "example-hosts", "provider": "main", "account": "acct", "instance": %q}`, instance))
			return c == 200
		})
	}
	return h, mux, devs, out
}

// cloudWants sends each {method, path, body, want} in turn and holds the answer to its status and code.
func cloudWants(t *testing.T, mux http.Handler, token string, wants [][4]string) {
	t.Helper()
	for _, r := range wants {
		if c, body := call(t, mux, r[0], r[1], token, r[2]); fmt.Sprint(c, " ", body["code"]) != r[3] {
			t.Errorf("%s %s %s: %d %v, want %s", r[0], r[1], r[2], c, body, r[3])
		}
	}
}

// Keeping a computer online through the manager: a person's yes, the start with its recovery and audit, and a server
// shut down here staying down. The rules and the loop are cloudkeep's tests.
func TestCloudKeepOnline(t *testing.T) {
	h, mux, _, out := cloudFixture(t)
	token := h.cfg.Token
	keep := func(mid string) string { return "/api/v1/machines/" + mid + "/cloud/keep" }
	cloudWants(t, mux, token, [][4]string{
		{"PUT", keep("mac-spot"), `{"on": true}`, "400 confirmation_required"},
		{"PUT", keep("mac-stuck"), `{"on": true, "confirm": true}`, "404 not_bound"},
		{"PUT", keep("mac-spot"), `{"on": true, "confirm": true, "per_day": 99}`, "400 bad_request"},
		{"PUT", keep("mac-spot"), `{"on": true, "confirm": true}`, "200 <nil>"},
		{"PUT", keep("mac-run"), `{"on": true, "confirm": true, "per_hour": 1}`, "200 <nil>"},
		{"POST", "/api/v1/machines/mac-run/cloud/actions", `{"action": "stop", "confirm": true}`, "202 <nil>"},
	})
	_, keeper := h.cloudBack()
	n := cloudActionCalls(t, out)
	keeper.Round(t.Context(), h.store, time.Now().UTC())
	waitLong(t, "mac-spot coming online", func() bool { return (cloudKeepHost{h}).Online("mac-spot") })
	keeper.Round(t.Context(), h.store, time.Now().UTC())
	_, list := call(t, mux, "GET", "/api/v1/extensions/-/cloud/keep", token, "")
	if s := fmt.Sprint(list["keeps"]); cloudActionCalls(t, out) != n+1 || !strings.Contains(s, "last_action:start") || !strings.Contains(s, "reason:shut_down") {
		t.Fatalf("%d actions, keeps %s", cloudActionCalls(t, out)-n, s)
	}
	_, audit := call(t, mux, "GET", "/api/v1/machines/mac-spot/cloud/audit", token, "")
	if s := fmt.Sprint(audit["audit"]); !strings.Contains(s, "action:start actor:keep_online") || !strings.Contains(s, "action:keep_on") {
		t.Fatalf("audit %s", s)
	}
}

// A computer linked through an extension uninstalled since: said plainly, nothing is asked of the server by anyone,
// and it can still be unlinked.
func TestCloudProviderUninstalled(t *testing.T) {
	h, mux, _, out := cloudFixture(t)
	token := h.cfg.Token
	cloudWants(t, mux, token, [][4]string{{"PUT", "/api/v1/machines/mac-spot/cloud/keep", `{"on": true, "confirm": true}`, "200 <nil>"}})
	cloudWants(t, mux, token, [][4]string{{"DELETE", "/api/v1/extensions/example-hosts/-/", "", "200 <nil>"}})
	n := len(offloadCalls(t, out))
	c, view := call(t, mux, "GET", "/api/v1/machines/mac-spot/cloud", token, "")
	if pr := fmt.Sprint(view["problem"]); c != 200 || view["bound"] != true || view["host"] != nil || !strings.Contains(pr, "code:not_installed") ||
		!strings.Contains(pr, "provider_name:Example Hosts") {
		t.Fatalf("the computer %d %v", c, view)
	}
	cloudWants(t, mux, token, [][4]string{
		{"POST", "/api/v1/machines/mac-spot/cloud/actions", `{"action": "start", "confirm": true, "reconnect": true}`, "404 not_installed"},
		{"GET", "/api/v1/machines/mac-spot/cloud/snapshots", "", "404 not_installed"},
		{"PUT", "/api/v1/machines/mac-spot/cloud/keep", `{"on": true, "confirm": true}`, "404 not_installed"},
		{"POST", "/api/v1/extensions/-/cloud/actions", cloudServerAction("i-spot", `{"action": "start", "confirm": true}`), "404 not_installed"},
	})
	_, keeper := h.cloudBack()
	keeper.Round(t.Context(), h.store, time.Now().UTC())
	_, list := call(t, mux, "GET", "/api/v1/extensions/-/cloud/keep", token, "")
	_, known := call(t, mux, "GET", "/api/v1/extensions/-/cloud", token, "")
	if len(offloadCalls(t, out)) != n || !strings.Contains(fmt.Sprint(list), "reason:not_installed") || fmt.Sprint(known["providers"]) != "[]" ||
		fmt.Sprint(known["known"]) != "[map[computers:2 extension:example-hosts id:main name:Example Hosts status:not_installed vendor:examplehosts]]" {
		t.Fatalf("asked %d times, keeps %v, providers %v", len(offloadCalls(t, out))-n, list, known)
	}
	cloudWants(t, mux, token, [][4]string{{"DELETE", "/api/v1/machines/mac-spot/cloud", "", "200 <nil>"}})
}

func cloudServerAction(instance, request string) string {
	return fmt.Sprintf(`{"extension": "example-hosts", "provider": "main", "account": "acct", "instance": %q, "request": %s}`, instance, request)
}

// An action on a server named by itself passes the same gate; a linked computer's audit has it.
func TestCloudServerAction(t *testing.T) {
	h, mux, _, out := cloudFixture(t)
	const path = "/api/v1/extensions/-/cloud/actions"
	n := cloudActionCalls(t, out)
	cloudWants(t, mux, h.cfg.Token, [][4]string{
		{"POST", path, cloudServerAction("i-stuck", `{"action": "start"}`), "400 confirmation_required"},
		{"POST", path, cloudServerAction("i-run", `{"action": "force_stop", "confirm": true}`), "400 acknowledgement_required"},
		{"POST", path, cloudServerAction("i-stuck", `{"action": "start", "confirm": true, "reconnect": true}`), "400 bad_request"}, // no computer
		{"POST", path, cloudServerAction("i-stuck", `{"action": "stop", "confirm": true}`), "422 unsupported"},
		{"POST", path, cloudServerAction("i-missing", `{"action": "start", "confirm": true}`), "404 not_found"},
	})
	if got := cloudActionCalls(t, out); got != n {
		t.Fatalf("%d actions before a gate passed", got-n)
	}
	cloudWants(t, mux, h.cfg.Token, [][4]string{
		{"POST", path, cloudServerAction("i-stuck", `{"action": "start", "confirm": true}`), "202 <nil>"},
		{"POST", path, cloudServerAction("i-run", `{"action": "stop", "confirm": true}`), "202 <nil>"},
	})
	_, audit := call(t, mux, "GET", "/api/v1/machines/mac-run/cloud/audit", h.cfg.Token, "")
	if s := fmt.Sprint(audit["audit"]); !strings.Contains(s, "action:stop") {
		t.Errorf("the linked computer's audit %s", s)
	}
}
