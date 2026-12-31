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

func TestDeployOnce(t *testing.T) {
	const token = "rnd_test-render-key-0001"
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
			fmt.Fprintf(w, `{"message":"invalid %s"}`, r.Header.Get("Authorization"))
			return
		}
		counts[r.Method+" "+r.URL.Path]++
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services":
			fmt.Fprint(w, `[{"cursor":"c1","service":{"id":"srv-e2e0001","name":"api-render","type":"web_service","suspended":"not_suspended","dashboardUrl":"https://dashboard.render.com/web/srv-e2e0001","serviceDetails":{"url":"https://api-render.onrender.com","region":"oregon","plan":"starter","runtime":"docker","numInstances":1}}}]`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/services/srv-e2e0001/deploys":
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, `{"id":"dep-1","status":"created"}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"message":"not found"}`)
		}
	}))
	defer srv.Close()
	baseURL = srv.URL + "/v1"
	defer func() { baseURL = "" }()

	h := cloudtest.Start(t, manifest, build, nil, map[string]string{"api_key": token})
	var list wire.CloudInstanceList
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: "render", Locale: "en", Refresh: true}, &list); err != nil ||
		len(list.Instances) != 1 || list.Instances[0].ID != "srv-e2e0001" {
		t.Fatalf("instances: %+v %v", list, err)
	}
	if _, err := cloudtest.Once(t, h, wire.CloudActionParams{Contribution: "render", Action: wire.CloudActionKindCustom, Custom: "trigger_deploy",
		Instance: wire.CloudInstanceRef{Account: "default", ID: "srv-e2e0001"}}, sent("POST /v1/services/srv-e2e0001/deploys"), token); err != nil {
		t.Fatal(err)
	}
}
