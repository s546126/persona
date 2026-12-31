package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-fly/internal/fly"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	Apps []string `json:"apps"`
	Orgs []string `json:"orgs"`
}

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	return map[string]cloud.Result{
		"fly-machines": cloud.Token("the Fly.io API token", s.Secret("api_token"), func(t string) (cloud.Adapter, error) {
			return fly.New(fly.Config{Tokens: t, Apps: cloud.CleanList(cfg.Apps), Orgs: cloud.CleanList(cfg.Orgs), BaseURL: baseURL})
		}),
	}, nil
}
