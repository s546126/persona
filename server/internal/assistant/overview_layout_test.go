package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/navprefs"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/extmgr"
)

// The arrangement saved through navigation comes back resolved with the list of cards, only to a client that asks.
func TestOverviewLayoutComesWithTheCards(t *testing.T) {
	store := &platformtest.MemStore{}
	s, hub := navigationService(t, store)
	ext := extmgr.New(extmgr.Options{
		Dir: t.TempDir(), Pages: legacyPlaceSource{}, LegacyUIPlaces: legacyUIPlacementFeed, OverviewLayout: s.overviewLayout,
		Config: &extmgr.Config{}, Logf: testLogf(t),
	})
	runCtx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- ext.Run(runCtx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(5 * time.Second):
			t.Error("extensions Manager did not stop")
		}
	})
	list := func(query string) map[string]json.RawMessage {
		t.Helper()
		r, w := httptest.NewRequest(http.MethodGet, "/api/v1/extensions/-/ui?"+query, nil).WithContext(runCtx), httptest.NewRecorder()
		r.Header.Set(assistantwire.RoleHeader, "full")
		ext.ServeHTTP(w, r)
		var out map[string]json.RawMessage
		if err := json.Unmarshal(w.Body.Bytes(), &out); w.Code != http.StatusOK || err != nil {
			t.Fatalf("list: %d %s (%v)", w.Code, w.Body, err)
		}
		return out
	}
	layout := func() navprefs.OverviewLayout {
		t.Helper()
		var got navprefs.OverviewLayout
		if err := json.Unmarshal(list("pages_overview=1&overview=1")["overview"], &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	put := func(body string) {
		t.Helper()
		r, w := httptest.NewRequest(http.MethodPut, "/api/v1/navigation", strings.NewReader(body)), httptest.NewRecorder()
		r.Header.Set(assistantwire.RoleHeader, "full")
		s.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("PUT: %d %s", w.Code, w.Body)
		}
	}

	if _, there := list("pages_overview=1")["overview"]; there {
		t.Fatal("a client that did not ask got the layout")
	}
	if got := layout(); got.Phone || len(got.Items) != 5 {
		t.Fatalf("never arranged: %+v", got)
	}
	put(`{"overview":[{"extension":"-pages","id":"g_0123456789abcdef"},{"section":"tokens","hidden":true},{"section":"computers"},{"section":"knowledge"},{"section":"persona"}]}`)
	hub.take()
	put(`{"overview_phone":true}`)
	if sent := hub.take(); len(sent) != 1 || sent[0]["overview_phone"] != true || sent[0]["overview"] != nil {
		t.Fatalf("broadcast: %v", sent)
	}
	got := layout()
	want := []navprefs.OverviewPlace{{Section: "tokens", Hidden: true}, {Section: "computers"}, {Section: "knowledge"}, {Section: "persona"},
		{Extension: "-pages", ID: "existing-card", Hidden: true}}
	if !got.Phone || !reflect.DeepEqual(got.Items, want) {
		t.Fatalf("arranged: %+v", got)
	}
}
