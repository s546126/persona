package navprefs_test

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/navprefs"
)

func TestResolveOverviewFixture(t *testing.T) {
	data, err := os.ReadFile("../../../../spec/fixtures/navigation/overview-arrangement.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name  string
			Cards []string
			Prefs []navprefs.OverviewPlace
			Items []navprefs.OverviewPlace
		}
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var cards []navprefs.OverviewCard
			for _, key := range c.Cards {
				extension, id, _ := strings.Cut(key, "/")
				cards = append(cards, navprefs.OverviewCard{Extension: extension, ID: id})
			}
			got := navprefs.ResolveOverview(cards, c.Prefs)
			if !reflect.DeepEqual(got, c.Items) {
				t.Fatalf("items\n got %+v\nwant %+v", got, c.Items)
			}
			if again := navprefs.ResolveOverview(cards, got); !reflect.DeepEqual(again, got) {
				t.Fatalf("resolving the answer again changed it\n got %+v\nwant %+v", again, got)
			}
		})
	}
}

func TestOverviewPhoneIsItsOwnField(t *testing.T) {
	on, off := true, false
	r := navprefs.Record{Overview: &[]navprefs.OverviewPlace{{Section: "tokens"}}}
	if changed := r.Apply(navprefs.Record{OverviewPhone: &on}); changed.Overview != nil || changed.OverviewPhone == nil {
		t.Fatalf("changed: %+v", changed)
	}
	r.Apply(navprefs.Record{Overview: &[]navprefs.OverviewPlace{}})
	if r.OverviewPhone == nil || !*r.OverviewPhone {
		t.Fatal("a Reset of the arrangement turned the phones' switch off")
	}
	if err := (navprefs.Record{OverviewPhone: &off}).Check(); err != nil {
		t.Fatal(err)
	}
	r.Apply(navprefs.Record{OverviewPhone: &off})
	if *r.OverviewPhone {
		t.Fatal("not turned off")
	}
}
