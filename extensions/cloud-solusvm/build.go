package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-solusvm/internal/solusvm"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	V1URL         string `json:"v1_url"`
	V1Fingerprint string `json:"v1_tls_fingerprint"`
	V2URL         string `json:"v2_url"`
}

// allowHTTP lets a test server's plain http address through. False in the program: a key must not travel in the clear.
var allowHTTP = false

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	v1 := cloud.Panel{What: "the SolusVM panel", URL: cfg.V1URL, Credential: s.Secret("v1_credentials"), AllowHTTP: allowHTTP}
	v2 := cloud.Panel{What: "the SolusVM 2 panel", URL: cfg.V2URL, Credential: s.Secret("v2_api_token"), AllowHTTP: allowHTTP}
	return map[string]cloud.Result{
		"solusvm": v1.Build(func(base string) (cloud.Adapter, error) {
			return solusvm.NewV1(solusvm.V1Config{BaseURL: base, Credentials: v1.Credential, PinSHA256: cfg.V1Fingerprint})
		}),
		"solusvm2": v2.Build(func(base string) (cloud.Adapter, error) {
			return solusvm.NewV2(solusvm.V2Config{BaseURL: base, Token: v2.Credential})
		}),
	}, nil
}
