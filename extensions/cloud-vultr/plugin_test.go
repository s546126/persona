package main

import (
	"slices"
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

func TestOfferedOnceSetUp(t *testing.T) {
	h := cloudtest.Start(t, manifest, build, nil, map[string]string{"api_key": "TESTVULTRKEY0001"})
	if got := cloudtest.Offered(t, h); !slices.Equal(got, []string{"vultr"}) {
		t.Fatalf("offers %v", got)
	}
}
