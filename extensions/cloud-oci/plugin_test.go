package main

import (
	"testing"

	"github.com/nwverse/persona-extensions/pluginkit/cloud/cloudtest"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Synthetic credentials throughout: nothing here opens anything.

func TestConformance(t *testing.T) { cloudtest.Check(t, manifest, build) }

// A configuration without its private key is offered, so what is missing is shown.
func TestHalfSetUp(t *testing.T) {
	h := cloudtest.Start(t, manifest, build, nil, map[string]string{"api_config": "[DEFAULT]\nuser=ocid1.user.oc1..example\nfingerprint=00:11:22:33:44:55:66:77:88:99:aa:bb:cc:dd:ee:ff\ntenancy=ocid1.tenancy.oc1..example\nregion=us-ashburn-1\n"})
	if got := cloudtest.Offered(t, h); len(got) != 1 || got[0] != "oci" {
		t.Fatalf("offers %v", got)
	}
	err := h.Call("cloud.instances", wire.CloudInstancesParams{Contribution: "oci", Locale: "en"}, nil)
	if cloudtest.Code(err) != wire.CloudErrorCodeNotSignedIn {
		t.Fatalf("without the private key: %v", err)
	}
}
