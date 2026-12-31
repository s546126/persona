package navprefs

import (
	"slices"
	"strings"
)

// OverviewSections are Overview's own sections every arrangement has, in their default order, as the web names them
// (SECTIONS in web/src/lib/overview-cards.ts).
var OverviewSections = []string{"computers", "tokens", "knowledge", "persona"}

// OverviewCard is a card there is now: the extension that draws it and the card's id.
type OverviewCard struct{ Extension, ID string }

// OverviewLayout is Overview as the user arranged it, resolved against the cards there are now, for a client that draws
// it as it comes (GET /api/v1/extensions/-/ui?overview=1, docs/protocol/protocol.md "Navigation").
type OverviewLayout struct {
	// Phone says the user's phones follow Items (Record.OverviewPhone).
	Phone bool `json:"phone"`
	// Items are every card in cards and every section, each once, in order. One a client does not draw is passed over.
	Items []OverviewPlace `json:"items"`
}

// ResolveOverview is prefs resolved against cards by the rule every client's editor arranges by
// (spec/fixtures/navigation/overview-arrangement.json holds them to it):
//   - an entry keeps its place, whether it is hidden and its width; a card not there now is left out;
//   - a section prefs do not name follows its default predecessor, hidden once prefs place any of OverviewSections;
//   - a card prefs do not name follows the last card placed (none: the end), hidden once anything is arranged. The
//     hub's own cards ("-pages") were each added to Overview by the user, so they start shown.
func ResolveOverview(cards []OverviewCard, prefs []OverviewPlace) []OverviewPlace {
	there := make(map[string]bool, len(cards))
	for _, c := range cards {
		there[c.Extension+"/"+c.ID] = true
	}
	out := make([]OverviewPlace, 0, len(cards)+len(prefs)+len(OverviewSections))
	placed := make(map[string]bool, cap(out))
	hasSections := false
	for _, e := range prefs {
		k := e.key()
		if placed[k] || e.Section == "" && !there[k] {
			continue
		}
		placed[k] = true
		hasSections = hasSections || slices.Contains(OverviewSections, e.Section)
		out = append(out, e)
	}
	for i, id := range OverviewSections {
		if placed["section:"+id] {
			continue
		}
		at := 0
		if i > 0 {
			at = 1 + slices.IndexFunc(out, func(e OverviewPlace) bool { return e.Section == OverviewSections[i-1] })
		}
		out = slices.Insert(out, at, OverviewPlace{Section: id, Hidden: hasSections})
	}
	at := len(out)
	for i, e := range slices.Backward(out) {
		if e.Section == "" {
			at = i + 1
			break
		}
	}
	for _, c := range cards {
		e := OverviewPlace{Extension: c.Extension, ID: c.ID}
		if placed[e.key()] {
			continue
		}
		placed[e.key()] = true
		if !validDashboardCard(c) {
			e.Hidden = len(prefs) > 0 || strings.HasPrefix(c.Extension, "-")
		}
		out = slices.Insert(out, at, e)
		at++
	}
	return out
}

func validDashboardCard(c OverviewCard) bool {
	return c.Extension == "-pages" && validOverviewCard(c.Extension, c.ID)
}

func (e OverviewPlace) key() string {
	if e.Section != "" {
		return "section:" + e.Section
	}
	return e.Extension + "/" + e.ID
}
