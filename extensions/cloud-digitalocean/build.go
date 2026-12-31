package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-digitalocean/internal/digitalocean"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	return map[string]cloud.Result{
		"digitalocean": cloud.Token("the DigitalOcean API token", s.Secret("api_token"), func(t string) (cloud.Adapter, error) {
			return digitalocean.New(digitalocean.Config{Tokens: t, BaseURL: baseURL})
		}),
	}, nil
}
