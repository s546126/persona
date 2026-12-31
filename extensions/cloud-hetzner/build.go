package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-hetzner/internal/hetzner"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	return map[string]cloud.Result{
		"hetzner": cloud.Token("the Hetzner Cloud API token", s.Secret("api_token"), func(t string) (cloud.Adapter, error) {
			return hetzner.New(hetzner.Config{Tokens: t, BaseURL: baseURL})
		}),
	}, nil
}
