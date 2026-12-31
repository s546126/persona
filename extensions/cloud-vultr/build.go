package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-vultr/internal/vultr"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	return map[string]cloud.Result{
		"vultr": cloud.Token("the Vultr API key", s.Secret("api_key"), func(t string) (cloud.Adapter, error) {
			return vultr.New(vultr.Config{Tokens: t, BaseURL: baseURL})
		}),
	}, nil
}
