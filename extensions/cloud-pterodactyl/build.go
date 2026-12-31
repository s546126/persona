package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-pterodactyl/internal/pterodactyl"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	URL string `json:"url"`
}

// allowHTTP lets a test server's plain http address through. False in the program: a key must not travel in the clear.
var allowHTTP = false

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	credential := s.Secret("api_key")
	panel := cloud.Panel{What: "the Pterodactyl / Pelican panel", URL: cfg.URL, Credential: credential, AllowHTTP: allowHTTP}
	return map[string]cloud.Result{
		"pterodactyl": panel.Build(func(base string) (cloud.Adapter, error) {
			return pterodactyl.New(pterodactyl.Config{BaseURL: base, APIKey: credential})
		}),
	}, nil
}
