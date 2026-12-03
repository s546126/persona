package taskworkspace

import (
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/modapi"
)

const defaultStaleAfter = 72 * time.Hour

func boardHandler(todos modapi.TodoPort, logf func(string, ...any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query, ok := boardQuery(r.URL.Query())
		if !ok {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		board, err := todos.WorkspaceBoard(r.Context(), query)
		if err != nil {
			logf("read board: %v", err)
			http.Error(w, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(board); err != nil {
			logf("write board: %v", err)
		}
	}
}

func boardQuery(values url.Values) (modapi.WorkspaceBoardQuery, bool) {
	query := modapi.WorkspaceBoardQuery{
		Direction:  modapi.WorkspaceDirectionID(strings.TrimSpace(values.Get("direction"))),
		Repository: modapi.WorkspaceRepositoryID(strings.TrimSpace(values.Get("repository"))),
	}
	switch values.Get("include_open_children") {
	case "true":
		query.IncludeOpenChildren = true
	case "", "false":
	default:
		return query, false
	}
	stale := values.Get("stale")
	switch stale {
	case "true":
		query.StaleAfter = defaultStaleAfter
	case "", "false":
	default:
		return query, false
	}
	if raw := values.Get("stale_hours"); raw != "" {
		hours, err := strconv.ParseFloat(raw, 64)
		duration := hours * float64(time.Hour)
		if err != nil || !(duration >= 1 && duration < math.MaxInt64) {
			return query, false
		}
		if stale != "false" {
			query.StaleAfter = time.Duration(duration)
		}
	}
	return query, true
}
