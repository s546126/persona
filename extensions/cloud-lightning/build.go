package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-lightning/internal/lightning"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	return map[string]cloud.Result{
		"lightning": cloud.Token("the Lightning AI service-account key", s.Secret("api_key"), func(t string) (cloud.Adapter, error) {
			return lightning.New(lightning.Config{Tokens: t, BaseURL: baseURL})
		}),
	}, nil
}
