package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

func TestSuspendOnce(t *testing.T) {
	const token = "fo1_test-fly-token-0001"
	var mu sync.Mutex
	counts := map[string]int{}
	sent := func(what string) func() int {
		return func() int { mu.Lock(); defer mu.Unlock(); return counts[what] }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `{"error":"invalid %s"}`, r.Header.Get("Authorization"))
			return
		}
		counts[r.Method+" "+r.URL.Path]++
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/edge/machines":
			fmt.Fprint(w, `[{"id":"m001","name":"edge-nrt","state":"started","region":"nrt","private_ip":"fdaa:0:1::2","config":{"image":"registry.fly.io/edge:v1","guest":{"cpu_kind":"shared","cpus":1,"memory_mb":256}}}]`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/edge/machines/m001":
			fmt.Fprint(w, `{"id":"m001","name":"edge-nrt","state":"started","region":"nrt"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/edge/machines/m001/suspend":
			fmt.Fprint(w, `{"ok":true}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":"not found"}`)
		}
	}))
	defer srv.Close()
	baseURL = srv.URL + "/v1"
	defer func() { baseURL = "" }()

	h := cloudtest.Start(t, manifest, build, settings{Apps: []string{"edge"}}, map[string]string{"api_token": token})
	if list := cloudtest.Reads(t, h, "fly-machines", token); len(list) != 1 || list[0].ID != "edge/m001" {
		t.Fatalf("instances: %+v", list)
	}
	if _, err := cloudtest.Once(t, h, wire.CloudActionParams{Contribution: "fly-machines", Action: wire.CloudActionKindCustom, Custom: "suspend",
		Instance: wire.CloudInstanceRef{Account: "default", ID: "edge/m001"}}, sent("POST /v1/apps/edge/machines/m001/suspend"), token); err != nil {
		t.Fatal(err)
	}
}
