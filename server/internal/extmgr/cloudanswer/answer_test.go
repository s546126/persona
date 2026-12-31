package cloudanswer

import (
	"errors"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/archguard/domainrules"
)

// The domain rules for this package and the code that imports it (docs/server/architecture.md "Domain model").
func TestDomainRules(t *testing.T) { domainrules.Check(t) }

// A refused answer is logged by its definition and path, never by the value the validator found there.
func TestRuleSaysNoValue(t *testing.T) {
	raw := []byte(`{"account": "acct", "id": "i-1", "state": "rebooting 203.0.113.7", "secret 198.51.100.1": 1}`)
	err := wire.ValidateJSON("CloudInstance", raw)
	if err == nil {
		t.Fatal("the answer passed")
	}
	rule := Rule("CloudInstance", err)
	if !strings.HasPrefix(rule, "does not match CloudInstance") || strings.Contains(rule, "203.0.113") || strings.Contains(rule, "198.51.100") ||
		strings.Contains(rule, "rebooting") || strings.Contains(rule, "secret") {
		t.Fatalf("rule %q (from %v)", rule, err)
	}
	if rule := Rule("CloudInstance", errors.New("203.0.113.7")); rule != "does not match CloudInstance" {
		t.Fatalf("another error's rule %q", rule)
	}
}
