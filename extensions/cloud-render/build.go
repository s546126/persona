package main

import (
	"github.com/nwverse/persona-extensions/extensions/cloud-render/internal/render"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

// baseURL points the adapter at a test server. Empty in the program, where it uses the vendor's own address.
var baseURL string

func build(s cloud.Setup) (map[string]cloud.Result, error) {
	return map[string]cloud.Result{
		"render": cloud.Token("the Render API key", s.Secret("api_key"), func(t string) (cloud.Adapter, error) {
			return render.New(render.Config{Tokens: t, BaseURL: baseURL})
		}),
	}, nil
}
