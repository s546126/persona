package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

// The program over the protocol: a sleeping Studio is listed as stopped, and a start that finds no machine is sent
// once, answered with Lightning's reason, and never with the access token the vendor echoed.
func TestStartWithoutCapacity(t *testing.T) {
	const key, token = "lit_sa_test-lightning-key-0001", "test-lightning-access-0001"
	var mu sync.Mutex
	counts := map[string]int{}
	sent := func(what string) func() int {
		return func() int { mu.Lock(); defer mu.Unlock(); return counts[what] }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		counts[r.Method+" "+r.URL.Path]++
		if r.URL.Path == "/oidc/token" && r.FormValue("client_secret") == key {
			fmt.Fprint(w, `{"access_token":"`+token+`","expires_in":3600}`)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		const studio = `{"id":"st1","name":"studio","codeConfig":{"computeConfig":{"name":"cpu-4"}},"codeStatus":{}}`
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/memberships":
			fmt.Fprint(w, `{"memberships":[{"projectId":"ts1","balance":11.5}]}`)
		case "GET /v1/projects/ts1":
			fmt.Fprint(w, `{"id":"ts1"}`)
		case "GET /v1/projects/ts1/cloudspaces":
			fmt.Fprint(w, `{"cloudspaces":[`+studio+`]}`)
		case "GET /v1/projects/ts1/cloudspaces/st1":
			fmt.Fprint(w, studio)
		case "POST /v1/projects/ts1/cloudspaces/st1/start":
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"message":"no capacity for `+token+`"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	baseURL = srv.URL
	defer func() { baseURL = "" }()

	h := cloudtest.Start(t, manifest, build, nil, map[string]string{"api_key": key})
	list := cloudtest.Reads(t, h, "lightning", key, token)
	if len(list) != 1 || list[0].ID != "ts1/st1" || list[0].State != wire.CloudInstanceStateStopped {
		t.Fatalf("instances: %+v", list)
	}
	_, err := cloudtest.Once(t, h, wire.CloudActionParams{Contribution: "lightning", Action: wire.CloudActionKindStart,
		Instance: wire.CloudInstanceRef{Account: "default", ID: "ts1/st1"}}, sent("POST /v1/projects/ts1/cloudspaces/st1/start"), key, token)
	if err == nil || !strings.Contains(err.Error(), "no capacity for [redacted]") {
		t.Fatalf("start: %v", err)
	}
}
