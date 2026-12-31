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
	cloudtest.Refuses(t, manifest, build, "virtualizor", func(address string) any { return settings{URL: address} },
		map[string]string{"credentials": "test-key-0001:test-password-0001"})
}
