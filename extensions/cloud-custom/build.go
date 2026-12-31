package main

import (
	"strings"

	"github.com/nwverse/persona-extensions/extensions/cloud-custom/internal/generic"
	"github.com/nwverse/persona-extensions/pluginkit/cloud"
)

type settings struct {
	Hosts      []string `json:"hosts"`
	WebhookURL string   `json:"webhook_url"`
}

// allowHTTP lets a test server's plain http address through. False in the program: a key must not travel in the clear.
var allowHTTP = false

// build needs the list of hosts only: the webhook address and its token are optional.
func build(s cloud.Setup) (map[string]cloud.Result, error) {
	var cfg settings
	if err := s.Config(&cfg); err != nil {
		return nil, err
	}
	hosts := cloud.CleanList(cfg.Hosts)
	if len(hosts) == 0 {
		return map[string]cloud.Result{"custom": cloud.NotSetUp("at least one custom host")}, nil
	}
	base := ""
	if strings.TrimSpace(cfg.WebhookURL) != "" {
		var err *cloud.Error
		if base, err = cloud.BaseURL(cfg.WebhookURL, allowHTTP); err != nil {
			return map[string]cloud.Result{"custom": cloud.Broken(err)}, nil
		}
	}
	return map[string]cloud.Result{"custom": cloud.Ready(generic.New(generic.Config{Hosts: hosts, WebhookBase: base,
		WebhookToken: s.Secret("webhook_token"), DataDir: s.DataDir()}))}, nil
}
