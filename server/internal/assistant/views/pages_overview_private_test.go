package views

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/i18n"
)

// A page kept by a conversation in a protected space keeps its place on Overview, but neither the list of cards nor
// the card itself says what it is, on any client.
func TestOverviewMasksPagesOfProtectedSpaces(t *testing.T) {
	_, host, database := pagesTestService(t)
	c := New(pageSpaceHost{host})
	ctx, at := t.Context(), time.Now().Add(-time.Hour)
	titles := map[string]string{}
	for owner, title := range map[string]string{"conv-1": "Morning run", "conv-2": "Trip notes", "conv-3": "Other notes"} {
		row := keptPage(t, database, title, owner, at, false)
		if _, _, err := database.SetAssistantPageOverview(ctx, row.ID, true, time.Now()); err != nil {
			t.Fatal(err)
		}
		titles[OverviewCardID(row.ID)] = title
	}

	cards := map[string]string{}
	for _, place := range c.pagePlacesFor(ctx, i18n.En, "overview_card", true) {
		title := titles[place.ID]
		res, err := c.PageUI(ctx, i18n.En, place.ID, wire.UIRequest{Context: &wire.UIContext{UIVersion: 19}}, "phone")
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(res.View)
		if err != nil {
			t.Fatal(err)
		}
		cards[title] = place.Title + "\n" + string(raw)
		if place.Opens == "" {
			t.Errorf("%s: the card opens nothing", title)
		}
	}
	if len(cards) != 3 {
		t.Fatalf("cards: %v", cards)
	}
	if got := cards["Trip notes"]; !strings.HasPrefix(got, "Trip notes\n") || strings.Contains(got, "Private dashboard") {
		t.Errorf("an ordinary page's card changed: %s", got)
	}
	for _, title := range []string{"Morning run", "Other notes"} {
		got := cards[title]
		if !strings.HasPrefix(got, "Private dashboard\n") || strings.Contains(got, title) || strings.Contains(got, "12 days") {
			t.Errorf("%s: the card says what the page is: %s", title, got)
		}
	}
}
