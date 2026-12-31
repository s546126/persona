package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

const (
	keyID     = "AKIAEXAMPLEEXAMPLE00"
	secretKey = "test-aws-secret-key-00000000000000000000"
	service   = "arn:aws:apprunner:us-east-1:123456789012:service/edge-api/8fe1e10304f84fd2b0df550fe98a71fa"
)

var secrets = map[string]string{"credentials": "[default]\naws_access_key_id = " + keyID + "\naws_secret_access_key = " + secretKey + "\n"}

// One credentials file serves the three services; Lightsail and App Runner appear where their regions are named.
func TestOffered(t *testing.T) {
	for _, c := range []struct {
		cfg  settings
		want []string
	}{
		{settings{Regions: []string{"us-east-1"}}, []string{"aws-ec2"}},
		{settings{LightsailRegions: []string{"eu-central-1"}}, []string{"aws-ec2", "aws-lightsail"}},
		{settings{AppRunnerRegions: []string{"us-east-1"}}, []string{"aws-ec2", "aws-app-runner"}},
	} {
		if got := cloudtest.Offered(t, cloudtest.Start(t, manifest, build, c.cfg, secrets)); !slices.Equal(got, c.want) {
			t.Errorf("%+v offers %v, want %v", c.cfg, got, c.want)
		}
	}
}

func TestRedeployOnce(t *testing.T) {
	var mu sync.Mutex
	counts := map[string]int{}
	sent := func(what string) func() int {
		return func() int { mu.Lock(); defer mu.Unlock(); return counts[what] }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/x-amz-json-1.0")
		target := r.Header.Get("X-Amz-Target")
		counts[target]++
		const about = `"ServiceArn":"` + service + `","ServiceName":"edge-api","ServiceId":"8fe1e10304f84fd2b0df550fe98a71fa","ServiceUrl":"edge-api.us-east-1.awsapprunner.com","Status":"RUNNING"`
		switch target {
		case "AppRunner.ListServices":
			fmt.Fprint(w, `{"ServiceSummaryList":[{`+about+`}]}`)
		case "AppRunner.DescribeService":
			fmt.Fprint(w, `{"Service":{`+about+`,"InstanceConfiguration":{"Cpu":"1024","Memory":"2048"}}}`)
		case "AppRunner.StartDeployment":
			fmt.Fprint(w, `{"OperationId":"op-deploy-1"}`)
		default:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"__type":"InvalidRequestException","message":"unknown target"}`)
		}
	}))
	defer srv.Close()
	endpoint = func(string, string) string { return srv.URL }
	defer func() { endpoint = nil }()

	h := cloudtest.Start(t, manifest, build, settings{AppRunnerRegions: []string{"us-east-1"}}, secrets)
	list := cloudtest.Reads(t, h, "aws-app-runner", keyID, secretKey)
	if len(list) != 1 || list[0].ID != service {
		t.Fatalf("instances: %+v", list)
	}
	if _, err := cloudtest.Once(t, h, wire.CloudActionParams{Contribution: "aws-app-runner", Action: wire.CloudActionKindCustom, Custom: "redeploy",
		Instance: wire.CloudInstanceRef{Account: "default/us-east-1", ID: service}}, sent("AppRunner.StartDeployment"), keyID, secretKey); err != nil {
		t.Fatal(err)
	}
}
