package taskworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/modapi"
)

type testTaskPort struct {
	modapi.TaskPort
	ready bool
}

func (p *testTaskPort) FleetReady() bool { return p.ready }

type testTodoPort struct {
	modapi.TodoPort
	loaded bool
	board  func(modapi.WorkspaceBoardQuery) (*modapi.WorkspaceBoard, error)
}

func (p *testTodoPort) InventoryLoaded() bool { return p.loaded }
func (p *testTodoPort) WorkspaceConfig() modapi.WorkspaceConfigPort {
	return nil // Probe and role tests never enter the configuration handlers.
}
func (p *testTodoPort) WorkspaceOrchestration() modapi.WorkspaceOrchestrationPort {
	return nil
}
func (p *testTodoPort) WorkspaceGovernance() modapi.WorkspaceGovernancePort {
	return nil
}
func (p *testTodoPort) WorkspaceBoard(_ context.Context, q modapi.WorkspaceBoardQuery) (*modapi.WorkspaceBoard, error) {
	return p.board(q)
}

type testHost struct {
	modapi.Host
	mux   *http.ServeMux
	tasks testTaskPort
	todos testTodoPort
}

func (h *testHost) AddHubRoute(pattern string, handler http.HandlerFunc) error {
	h.mux.HandleFunc(pattern, handler)
	return nil
}

func (h *testHost) Tasks() modapi.TaskPort { return &h.tasks }
func (h *testHost) Todos() modapi.TodoPort { return &h.todos }
func (*testHost) Logf(string, ...any)      {}

func TestTaskWorkspaceBoardQuery(t *testing.T) {
	h := &testHost{mux: http.NewServeMux()}
	if err := (Module{}).Register(h); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, params string
		query        modapi.WorkspaceBoardQuery
		readErr      error
		status       int
	}{
		{name: "unfiltered", status: http.StatusOK},
		{name: "filters", params: "?direction=dir_release&repository=repo_web&stale=true",
			query: modapi.WorkspaceBoardQuery{Direction: "dir_release", Repository: "repo_web", StaleAfter: 72 * time.Hour}, status: http.StatusOK},
		{name: "direction tree", params: "?direction=dir_release&include_open_children=true",
			query: modapi.WorkspaceBoardQuery{Direction: "dir_release", IncludeOpenChildren: true}, status: http.StatusOK},
		{name: "default folding", params: "?include_open_children=false", status: http.StatusOK},
		{name: "invalid child option", params: "?include_open_children=perhaps", status: http.StatusBadRequest},
		{name: "custom age in hours", params: "?stale_hours=0.5",
			query: modapi.WorkspaceBoardQuery{StaleAfter: 30 * time.Minute}, status: http.StatusOK},
		{name: "explicitly include fresh work", params: "?stale=false&stale_hours=12", status: http.StatusOK},
		{name: "invalid stale", params: "?stale=perhaps", status: http.StatusBadRequest},
		{name: "invalid age", params: "?stale_hours=NaN", status: http.StatusBadRequest},
		{name: "age must be positive", params: "?stale_hours=0", status: http.StatusBadRequest},
		{name: "unavailable", readErr: errors.New("ledger unavailable"), status: http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			h.todos.board = func(query modapi.WorkspaceBoardQuery) (*modapi.WorkspaceBoard, error) {
				called = true
				if query != tc.query {
					t.Errorf("query = %+v, want %+v", query, tc.query)
				}
				return &modapi.WorkspaceBoard{}, tc.readErr
			}
			r := httptest.NewRequest(http.MethodGet, modapi.TaskWorkspacePath+"/board"+tc.params, nil)
			r.Header.Set("X-Persona-Role", "full")
			w := httptest.NewRecorder()
			h.mux.ServeHTTP(w, r)
			if w.Code != tc.status || called != (tc.status != http.StatusBadRequest) {
				t.Fatalf("board = %d %s, ledger read = %v, want status %d", w.Code, w.Body, called, tc.status)
			}
			if w.Code == http.StatusOK && w.Header().Get("Content-Type") != "application/json" {
				t.Errorf("content type = %q", w.Header().Get("Content-Type"))
			}
		})
	}
}

func TestTaskWorkspaceProbes(t *testing.T) {
	m := Module{}
	h := &testHost{mux: http.NewServeMux()}
	if err := m.Register(h); err != nil {
		t.Fatal(err)
	}
	get := func(path, role string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("X-Persona-Role", role)
		w := httptest.NewRecorder()
		h.mux.ServeHTTP(w, r)
		return w
	}
	for _, pattern := range m.Info().HubRoutes {
		method, path, _ := strings.Cut(pattern, " ")
		path = strings.NewReplacer("{id}", "example", "{task_id}", "example").Replace(path)
		for _, role := range []string{"answer", "extension"} {
			r := httptest.NewRequest(method, path, nil)
			r.Header.Set("X-Persona-Role", role)
			w := httptest.NewRecorder()
			h.mux.ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Errorf("%s for %s credentials = %d, want 403", pattern, role, w.Code)
			}
		}
	}
	w := get(modapi.TaskWorkspacePath+"/capabilities", "full")
	var features []string
	if err := json.Unmarshal(w.Body.Bytes(), &features); w.Code != http.StatusOK || err != nil || !slices.Equal(features, []string{"module.task-workspace"}) {
		t.Fatalf("capabilities = %d %s, err = %v", w.Code, w.Body, err)
	}
	for _, tc := range []struct {
		fleetReady, inventoryLoaded bool
		status                      int
	}{
		{false, true, http.StatusServiceUnavailable},
		{true, false, http.StatusServiceUnavailable},
		{true, true, http.StatusNoContent},
	} {
		h.tasks.ready, h.todos.loaded = tc.fleetReady, tc.inventoryLoaded
		if w := get(modapi.TaskWorkspacePath+"/health", "full"); w.Code != tc.status {
			t.Errorf("health with fleet ready = %v, inventory loaded = %v: got %d, want %d", tc.fleetReady, tc.inventoryLoaded, w.Code, tc.status)
		}
	}
}
