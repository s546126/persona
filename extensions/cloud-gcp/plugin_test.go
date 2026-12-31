package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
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

// Cloud Run over the protocol: a service and a job are listed, and each write reaches Google once.
func TestCloudRun(t *testing.T) {
	const token = "ya29.test-cloud-run-access-token-0001"
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8})
	saRaw, err := json.Marshal(map[string]string{
		"type":           "service_account",
		"project_id":     "proj-serverless",
		"private_key_id": "kid-e2e-0001",
		"private_key":    string(pemBytes),
		"client_email":   "runner@proj-serverless.iam.gserviceaccount.com",
	})
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	counts := map[string]int{}
	sent := func(what string) func() int {
		return func() int { mu.Lock(); defer mu.Unlock(); return counts[what] }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"token_type":"Bearer"}`, token)
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprintf(w, `{"error":{"code":401,"status":"UNAUTHENTICATED","message":"bad token %s"}}`, r.Header.Get("Authorization"))
			return
		}
		counts[r.Method+" "+r.URL.Path]++
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v2/projects/proj-serverless/locations/us-central1/services":
			fmt.Fprint(w, `{"services":[{"name":"projects/proj-serverless/locations/us-central1/services/web","uri":"https://web-xyz.a.run.app","ingress":"INGRESS_TRAFFIC_ALL","latestReadyRevision":"projects/proj-serverless/locations/us-central1/services/web/revisions/web-00001","terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"},"template":{"scaling":{"minInstanceCount":1,"maxInstanceCount":5},"containers":[{"image":"gcr.io/demo/web:v1","resources":{"limits":{"cpu":"1000m","memory":"512Mi"}}}]}}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v2/projects/proj-serverless/locations/us-central1/services/web":
			fmt.Fprint(w, `{"name":"projects/proj-serverless/locations/us-central1/services/web","uri":"https://web-xyz.a.run.app","ingress":"INGRESS_TRAFFIC_ALL","latestReadyRevision":"projects/proj-serverless/locations/us-central1/services/web/revisions/web-00001","terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"},"template":{"scaling":{"minInstanceCount":1,"maxInstanceCount":5},"containers":[{"image":"gcr.io/demo/web:v1","resources":{"limits":{"cpu":"1000m","memory":"512Mi"}}}]}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v2/projects/proj-serverless/locations/us-central1/jobs":
			fmt.Fprint(w, `{"jobs":[{"name":"projects/proj-serverless/locations/us-central1/jobs/etl","terminalCondition":{"type":"Ready","state":"CONDITION_SUCCEEDED"},"template":{"taskCount":2,"template":{"containers":[{"image":"gcr.io/demo/etl:v1"}]}}}]}`)
		case r.Method == http.MethodPatch && r.URL.Path == "/v2/projects/proj-serverless/locations/us-central1/services/web":
			fmt.Fprint(w, `{"name":"op-scale","done":false}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v2/projects/proj-serverless/locations/us-central1/jobs/etl:run":
			fmt.Fprint(w, `{"name":"op-run","done":false}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"code":404,"status":"NOT_FOUND","message":"not found"}}`)
		}
	}))
	defer srv.Close()
	endpoints.token, endpoints.run = srv.URL+"/token", srv.URL+"/v2"
	defer func() { endpoints.token, endpoints.run = "", "" }()

	h := cloudtest.Start(t, manifest, build, settings{CloudRunRegions: []string{"us-central1"}}, map[string]string{"service_account": string(saRaw)})
	const project = "proj-serverless"
	const run = "/v2/projects/proj-serverless/locations/us-central1"
	var list wire.CloudInstanceList
	if err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: "gcp-cloud-run", Locale: "en", Refresh: true}, &list); err != nil || len(list.Instances) != 2 {
		t.Fatalf("instances: %+v %v", list, err)
	}
	for _, c := range []struct {
		custom wire.CloudCustomActionID
		id     wire.CloudInstanceID
		sent   string
	}{
		{"scale_zero", "service/us-central1/web", "PATCH " + run + "/services/web"},
		{"run_job", "job/us-central1/etl", "POST " + run + "/jobs/etl:run"},
	} {
		if _, err := cloudtest.Once(t, h, wire.CloudActionParams{Contribution: "gcp-cloud-run", Action: wire.CloudActionKindCustom, Custom: c.custom,
			Instance: wire.CloudInstanceRef{Account: project, ID: c.id}}, sent(c.sent), token, "kid-e2e-0001"); err != nil {
			t.Errorf("%s: %v", c.custom, err)
		}
	}
}
