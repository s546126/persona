package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-gcp/internal/gcp"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	Projects        []string `json:"projects"`
	CloudRunRegions []string `json:"cloud_run_regions"`
}

// endpoints points the adapters at test servers. Empty in the program, where they use the vendor's own addresses.
var endpoints struct{ compute, run, token string }

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	const what = "the Google Cloud service account key"
	keys := s.Secret("service_account")
	if keys == "" {
		return map[string]cloud.Result{"gcp": cloud.NotSetUp(what), "gcp-cloud-run": cloud.NotSetUp(what)}, nil
	}
	projects := cloud.CleanList(cfg.Projects)
	out := map[string]cloud.Result{
		"gcp": cloud.Ready(gcp.New(gcp.Config{ServiceAccounts: keys, Projects: projects,
			ComputeBase: endpoints.compute, TokenURL: endpoints.token})),
		"gcp-cloud-run": cloud.NotSetUp("the Cloud Run regions"),
	}
	if regions := cloud.CleanList(cfg.CloudRunRegions); len(regions) > 0 {
		out["gcp-cloud-run"] = cloud.Ready(gcp.NewCloudRun(gcp.CloudRunConfig{ServiceAccounts: keys, Projects: projects,
			Regions: regions, RunBase: endpoints.run, TokenURL: endpoints.token}))
	}
	return out, nil
}
