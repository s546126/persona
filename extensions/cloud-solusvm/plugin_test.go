package main

import (
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

// An address without its key and a plain http address are both offered, so their problem is shown, and neither
// reaches the network.
func TestRefusals(t *testing.T) {
	cloudtest.Refuses(t, manifest, build, "solusvm", func(address string) any { return settings{V1URL: address} },
		map[string]string{"v1_credentials": "test-key-0001:test-hash-0001"})
	cloudtest.Refuses(t, manifest, build, "solusvm2", func(address string) any { return settings{V2URL: address} },
		map[string]string{"v2_api_token": "test-token-0001"})
}
