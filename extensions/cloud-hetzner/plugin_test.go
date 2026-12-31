package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

const hetznerToken = "test-hetzner-token-0001"

// hetznerMock is a small Hetzner Cloud API: one server that changes its public address when it is started.
type hetznerMock struct {
	mu       sync.Mutex
	status   string
	ip       string
	powerOns int
	images   int
	echo     bool // answer 401 with the token in the error body
}

func (m *hetznerMock) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Header.Get("Authorization") != "Bearer "+hetznerToken || m.echo {
		w.WriteHeader(http.StatusUnauthorized)
		fmt.Fprintf(w, `{"error":{"code":"unauthorized","message":"the token %s is not valid"}}`, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		return
	}
	server := func() string {
		return fmt.Sprintf(`{"id":4201,"name":"web-1","status":%q,"locked":false,
			"public_net":{"ipv4":{"ip":%q},"ipv6":{"ip":"2001:db8:10::/64"}},"private_net":[{"ip":"10.0.0.2"}],
			"server_type":{"name":"cx22","cores":2,"memory":4,"disk":40,"architecture":"x86"},
			"location":{"name":"fsn1"},"datacenter":{"name":"fsn1-dc14","location":{"name":"fsn1"}},"image":{"description":"Debian 13"}}`, m.status, m.ip)
	}
	switch path := strings.TrimPrefix(r.URL.Path, "/v1"); {
	case r.Method == http.MethodGet && path == "/servers":
		fmt.Fprintf(w, `{"servers":[%s],"meta":{"pagination":{"next_page":null}}}`, server())
	case r.Method == http.MethodGet && path == "/servers/4201":
		fmt.Fprintf(w, `{"server":%s}`, server())
	case r.Method == http.MethodPost && path == "/servers/4201/actions/poweron":
		m.powerOns++
		m.status, m.ip = "running", "203.0.113.77" // it comes back with another address
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"action":{"id":1,"status":"running","error":null}}`)
	case r.Method == http.MethodPost && path == "/servers/4201/actions/create_image":
		m.images++
		w.WriteHeader(http.StatusCreated)
		fmt.Fprint(w, `{"action":{"id":2,"status":"running","error":null},"image":{"id":9001,"type":"snapshot","status":"creating","description":"before upgrade","image_size":null,"created":"2026-11-20T10:00:00+00:00","deleted":null,"created_from":{"id":4201}}}`)
	case r.Method == http.MethodGet && path == "/images":
		fmt.Fprint(w, `{"images":[{"id":9001,"type":"snapshot","status":"available","description":"before upgrade","image_size":2.5,"created":"2026-11-20T10:00:00+00:00","deleted":null,"created_from":{"id":4201}}],"meta":{"pagination":{"next_page":null}}}`)
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `{"error":{"code":"not_found","message":"not found"}}`)
	}
}

func errCode(err error) string {
	var e *ext.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// noLeak fails when a credential appears in what the program answered.
func noLeak(t *testing.T, what any, secrets ...string) {
	t.Helper()
	text := fmt.Sprint(what)
	if raw, err := json.Marshal(what); err == nil {
		text += string(raw)
	}
	if err, ok := what.(error); ok {
		text += err.Error()
	}
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Fatalf("a credential leaked into an answer: %q in %q", s, text)
		}
	}
}

// One provider end to end over the protocol: the list, the spot-style "start, then read the new address back",
// request_id as an idempotency key, snapshots and the console link, each answer held to the schema by the fake hub.
func TestEndToEnd(t *testing.T) {
	mock := &hetznerMock{status: "off", ip: "203.0.113.10"}
	srv := httptest.NewServer(mock)
	defer srv.Close()
	baseURL = srv.URL + "/v1"
	defer func() { baseURL = "" }()

	h := cloudtest.Start(t, manifest, build, nil, map[string]string{"api_token": hetznerToken})
	if got := string(h.Init.Contributes["cloud_hosts"]); got != `[{"id":"hetzner"}]` {
		t.Fatalf("contributes.cloud_hosts: %s", got)
	}
	base := func() (string, string) { return "hetzner", "en" }
	contribution, locale := base()

	var list wire.CloudInstanceList
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: contribution, Locale: locale, Refresh: true}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 {
		t.Fatalf("instances: %+v", list)
	}
	in := list.Instances[0]
	if in.Account != "default" || in.ID != "4201" || in.State != wire.CloudInstanceStateStopped ||
		!slices.Contains(in.Actions, wire.CloudActionKindStart) || slices.Contains(in.Actions, wire.CloudActionKindStop) ||
		!slices.Equal(in.PublicIps[:1], []string{"203.0.113.10"}) || !strings.HasPrefix(in.ConsoleURL, "https://") {
		t.Fatalf("instance: %+v", in)
	}
	noLeak(t, list, hetznerToken)
	ref := wire.CloudInstanceRef{Account: in.Account, ID: in.ID}

	// start: accepted at once; the same request_id again is answered from the record, not sent twice.
	act := wire.CloudActionParams{Contribution: contribution, Locale: locale, Instance: ref, Action: wire.CloudActionKindStart, RequestID: "req-start-1"}
	for i := 0; i < 2; i++ {
		var res wire.CloudActionResult
		if err := h.Call("cloud.action", act, &res); err != nil {
			t.Fatal(err)
		}
		if res.Status != wire.CloudActionStatusAccepted && res.Status != wire.CloudActionStatusDone {
			t.Fatalf("start: %+v", res)
		}
	}
	if mock.powerOns != 1 {
		t.Fatalf("the vendor was asked to power on %d times for one request_id", mock.powerOns)
	}

	// The hub's follow-up: cloud.instance says running, with the address the instance came back with.
	var now wire.CloudInstance
	if err := h.Call("cloud.instance", wire.CloudInstanceParams{Contribution: contribution, Locale: locale, Instance: ref}, &now); err != nil {
		t.Fatal(err)
	}
	if now.State != wire.CloudInstanceStateRunning || now.PublicIps[0] != "203.0.113.77" || !slices.Contains(now.Actions, wire.CloudActionKindStop) {
		t.Fatalf("after start: %+v", now)
	}
	// sync_ip is the vendor's answer of now, also when the list was read before the start.
	var synced wire.CloudActionResult
	act.Action, act.RequestID = wire.CloudActionKindSyncIp, "req-sync-1"
	if err := h.Call("cloud.action", act, &synced); err != nil {
		t.Fatal(err)
	}
	if synced.Status != wire.CloudActionStatusDone || synced.Instance == nil || synced.Instance.PublicIps[0] != "203.0.113.77" {
		t.Fatalf("sync_ip: %+v", synced)
	}
	// The list without refresh does not answer the address from before the start either.
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: contribution, Locale: locale}, &list); err != nil {
		t.Fatal(err)
	}
	if list.Instances[0].PublicIps[0] != "203.0.113.77" {
		t.Fatalf("the list still says the old address: %+v", list.Instances[0])
	}

	// console: an https link without credentials.
	var console wire.CloudActionResult
	act.Action, act.RequestID = wire.CloudActionKindConsole, "req-console-1"
	if err := h.Call("cloud.action", act, &console); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(console.URL, "https://") || strings.Contains(console.URL, "@") {
		t.Fatalf("console: %+v", console)
	}

	// snapshot_create, twice with one request_id, then the list.
	act.Action, act.RequestID, act.Name = wire.CloudActionKindSnapshotCreate, "req-snap-1", "before upgrade"
	for i := 0; i < 2; i++ {
		var res wire.CloudActionResult
		if err := h.Call("cloud.action", act, &res); err != nil {
			t.Fatal(err)
		}
		if res.Snapshot == nil || res.Snapshot.ID != "9001" {
			t.Fatalf("snapshot_create: %+v", res)
		}
	}
	if mock.images != 1 {
		t.Fatalf("%d snapshots were taken for one request_id", mock.images)
	}
	var snaps wire.CloudSnapshotList
	if err := h.Call("cloud.snapshots", wire.CloudSnapshotsParams{Contribution: contribution, Locale: locale, Instance: ref}, &snaps); err != nil {
		t.Fatal(err)
	}
	if len(snaps.Snapshots) != 1 || snaps.Snapshots[0].State != wire.CloudSnapshotStateReady {
		t.Fatalf("snapshots: %+v", snaps)
	}

	// The closed error vocabulary: snapshot_list is never an action, a gone instance is not_found, an action the
	// provider does not declare is unsupported.
	act.Name = ""
	act.Action, act.RequestID = wire.CloudActionKindCustom, "req-custom-1"
	act.Custom = "renew"
	if err := h.Call("cloud.action", act, nil); errCode(err) != string(wire.CloudErrorCodeUnsupported) {
		t.Fatalf("an undeclared custom action: %v", err)
	}
	gone := wire.CloudInstanceRef{Account: "default", ID: "4999"}
	if err := h.Call("cloud.instance", wire.CloudInstanceParams{Contribution: contribution, Locale: locale, Instance: gone}, nil); errCode(err) != string(wire.CloudErrorCodeNotFound) {
		t.Fatalf("a gone instance: %v", err)
	}

	// A vendor that echoes the token back in its error: the answer names the failure, never the token.
	mock.mu.Lock()
	mock.echo = true
	mock.mu.Unlock()
	err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: contribution, Locale: locale, Refresh: true}, &list)
	if err == nil {
		noLeak(t, list, hetznerToken)
		if !list.Partial {
			t.Fatalf("a refused token must not read as a complete list: %+v", list)
		}
	} else {
		if errCode(err) != string(wire.CloudErrorCodeNotSignedIn) {
			t.Fatalf("a refused token: %v", err)
		}
		noLeak(t, err, hetznerToken)
	}
	err = h.Call("cloud.instance", wire.CloudInstanceParams{Contribution: contribution, Locale: locale, Instance: ref}, nil)
	if errCode(err) != string(wire.CloudErrorCodeNotSignedIn) {
		t.Fatalf("a refused token: %v", err)
	}
	noLeak(t, err, hetznerToken)
}
