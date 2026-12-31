package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

const webhookToken = "test-webhook-token-0001"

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

// The custom provider end to end: a host found reachable by its probe, its webhook called once per request_id with
// the token, the read custom action, and renew moving the end of the term.
func TestCustomHostsEndToEnd(t *testing.T) {
	var mu sync.Mutex
	calls := map[string]int{}
	hooks := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+webhookToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		calls[r.URL.Path]++
		w.WriteHeader(http.StatusNoContent)
	}))
	defer hooks.Close()
	alive, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer alive.Close()
	go func() {
		for {
			c, err := alive.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	port := alive.Addr().(*net.TCPAddr).Port
	allowHTTP = true
	defer func() { allowHTTP = false }()
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")

	h := cloudtest.Start(t, manifest, build, settings{
		WebhookURL: hooks.URL,
		Hosts: []string{fmt.Sprintf("name=free-vps; title=Free VPS; address=127.0.0.1; probe=tcp:%d; stop=/free-vps/stop; "+
			"reboot=/free-vps/reboot; renew=/free-vps/renew; console=https://panel.example.com/vps/1; expires=2027-01-31; term_days=30", port)},
	}, map[string]string{"webhook_token": webhookToken})

	var list wire.CloudInstanceList
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: "custom", Locale: "en", Refresh: true}, &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 {
		t.Fatalf("%+v", list)
	}
	in := list.Instances[0]
	if in.Account != "custom" || in.ID != "free-vps" || in.State != wire.CloudInstanceStateRunning ||
		!slices.Contains(in.Actions, wire.CloudActionKindStop) || slices.Contains(in.Actions, wire.CloudActionKindStart) ||
		!slices.Contains(in.CustomActions, "renew") || !slices.Contains(in.CustomActions, "probe") ||
		in.Lifecycle == nil || in.Lifecycle.ExpiresAt.Format("2006-01-02") != "2027-01-31" {
		t.Fatalf("instance: %+v lifecycle %+v", in, in.Lifecycle)
	}
	noLeak(t, list, webhookToken, hooks.URL)
	ref := wire.CloudInstanceRef{Account: in.Account, ID: in.ID}

	act := wire.CloudActionParams{Contribution: "custom", Locale: "en", Instance: ref, Action: wire.CloudActionKindReboot, RequestID: "req-reboot-1"}
	for i := 0; i < 2; i++ {
		if err := h.Call("cloud.action", act, nil); err != nil {
			t.Fatal(err)
		}
	}
	// An action without a webhook is not offered and not done.
	act.Action, act.RequestID = wire.CloudActionKindForceStop, "req-force-1"
	if err := h.Call("cloud.action", act, nil); errCode(err) != string(wire.CloudErrorCodeUnsupported) {
		t.Fatalf("an action without a webhook: %v", err)
	}
	// The read custom action answers what it found.
	var probed wire.CloudActionResult
	act.Action, act.Custom, act.RequestID = wire.CloudActionKindCustom, "probe", "req-probe-1"
	if err := h.Call("cloud.action", act, &probed); err != nil {
		t.Fatal(err)
	}
	if probed.Status != wire.CloudActionStatusDone || probed.Message == "" {
		t.Fatalf("probe: %+v", probed)
	}
	// renew: the webhook once, the end of the term one term later.
	var renewed wire.CloudActionResult
	act.Custom, act.RequestID = "renew", "req-renew-1"
	for i := 0; i < 2; i++ {
		if err := h.Call("cloud.action", act, &renewed); err != nil {
			t.Fatal(err)
		}
	}
	if renewed.Instance == nil || renewed.Instance.Lifecycle == nil || renewed.Instance.Lifecycle.ExpiresAt.Format("2006-01-02") != "2027-03-02" {
		t.Fatalf("renew: %+v", renewed.Instance)
	}
	noLeak(t, renewed, webhookToken, hooks.URL)
	mu.Lock()
	defer mu.Unlock()
	if calls["/free-vps/reboot"] != 1 || calls["/free-vps/renew"] != 1 || calls["/free-vps/stop"] != 0 {
		t.Fatalf("webhook calls: %v", calls)
	}
}
