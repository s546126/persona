package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-virtualizor/internal/virtualizor"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	URL         string `json:"url"`
	Fingerprint string `json:"tls_fingerprint"`
}

// allowHTTP lets a test server's plain http address through. False in the program: a key must not travel in the clear.
var allowHTTP = false

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	credential := s.Secret("credentials")
	panel := cloud.Panel{What: "the Virtualizor panel", URL: cfg.URL, Credential: credential, AllowHTTP: allowHTTP}
	return map[string]cloud.Result{
		"virtualizor": panel.Build(func(base string) (cloud.Adapter, error) {
			return virtualizor.New(virtualizor.Config{BaseURL: base, Credentials: credential, PinSHA256: cfg.Fingerprint})
		}),
	}, nil
}
