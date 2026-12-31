package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-aws/internal/aws"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	Regions          []string `json:"regions"`
	LightsailRegions []string `json:"lightsail_regions"`
	AppRunnerRegions []string `json:"app_runner_regions"`
}

// endpoint points the adapters at a test server. Nil in the program, where they use the vendor's own addresses.
var endpoint func(service, region string) string

// build makes the three services from one credentials file. Lightsail and App Runner are offered only where the user
// named their regions.
func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var in settings
	if err := s.Config(&in); err != nil {
		return nil, err
	}
	const what = "the AWS credentials"
	credentials := s.Secret("credentials")
	if credentials == "" {
		return map[string]cloud.Result{"aws-ec2": cloud.NotSetUp(what), "aws-lightsail": cloud.NotSetUp(what),
			"aws-app-runner": cloud.NotSetUp(what)}, nil
	}
	cfg := aws.Config{Credentials: credentials, Regions: cloud.CleanList(in.Regions),
		LightsailRegions: cloud.CleanList(in.LightsailRegions), AppRunnerRegions: cloud.CleanList(in.AppRunnerRegions), Endpoint: endpoint}
	out := map[string]cloud.Result{
		"aws-ec2":        cloud.Ready(aws.NewEC2(cfg)),
		"aws-lightsail":  cloud.NotSetUp("the Lightsail regions"),
		"aws-app-runner": cloud.NotSetUp("the App Runner regions"),
	}
	if len(cfg.LightsailRegions) > 0 {
		out["aws-lightsail"] = cloud.Ready(aws.NewLightsail(cfg))
	}
	if len(cfg.AppRunnerRegions) > 0 {
		out["aws-app-runner"] = cloud.Ready(aws.NewAppRunner(cfg))
	}
	return out, nil
}
