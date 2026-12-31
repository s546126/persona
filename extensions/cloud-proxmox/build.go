package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-proxmox/internal/proxmox"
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
	credential := s.Secret("api_token")
	panel := cloud.Panel{What: "the Proxmox VE node", URL: cfg.URL, Credential: credential, AllowHTTP: allowHTTP}
	return map[string]cloud.Result{
		"proxmox": panel.Build(func(base string) (cloud.Adapter, error) {
			return proxmox.New(proxmox.Config{BaseURL: base, Token: credential, PinSHA256: cfg.Fingerprint})
		}),
	}, nil
}
