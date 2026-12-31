package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-oci/internal/oci"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	Compartments []string `json:"compartments"`
}

// endpoint points the adapter at a test server. Nil in the program, where it uses the vendor's own addresses.
var endpoint func(service, region string) string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	return map[string]cloud.Result{
		"oci": cloud.Token("the Oracle Cloud API configuration and private key", s.Secret("api_config"), func(conf string) (cloud.Adapter, error) {
			return oci.New(oci.Config{ConfigFile: conf, PrivateKey: s.Secret("private_key"),
				Compartments: cloud.CleanList(cfg.Compartments), DataDir: s.DataDir(), Endpoint: endpoint})
		}),
	}, nil
}
