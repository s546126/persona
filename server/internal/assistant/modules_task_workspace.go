package assistant

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/proto"
)

func (port briefTodoPort) WorkspaceBoard(ctx context.Context, query modapi.WorkspaceBoardQuery) (*modapi.WorkspaceBoard, error) {
	s := port.s
	cfg, _ := s.settingsLastGood(ctx)
	// The loaded module uses v2 buckets and Core task phases throughout its lifetime.
	cfg.TodosV2 = nil
	cfg.TasksKernel = tasksKernelSetting{state: tasksKernelEnabled}
	rows, err := s.collectTodoReadRows(ctx, true, false, nil, zoneOf(cfg.Timezone))
	if err != nil {
		return nil, err
	}
	now := s.todoViewNow()
	p := s.viewedWithSettings(ctx, rows, now, cfg)
	if p.err != nil {
		return nil, p.err
	}
	directions := s.todoDirectionLabels(ctx, cfg)
	// Resolve inherited directions with the full hierarchy before applying filters.
	s.populateTodoEffectiveDirections(rows, directions)
	matched := rows[:0]
	filtered := todoProjection{repos: p.repos}
	for i, row := range rows {
		task := p.tasks[i]
		if !task.listed {
			continue
		}
		applyWorkspaceTerminalSection(&row, task.summary.Phase)
		if !workspaceBoardMatches(row, p.repos[row.ID], p.facts[i].Sessions, now, query) {
			continue
		}
		row.ChildSummary = nil
		matched = append(matched, row)
		filtered.facts = append(filtered.facts, p.facts[i])
	}
	populateTodoParentTitles(matched)
	return s.todoBoardOf(ctx, matched, filtered, directions, todoBoardOptions{
		foldChildren: cfg.todosV2FoldChildrenOn(), includeOpenChildren: query.IncludeOpenChildren,
	}), nil
}

func applyWorkspaceTerminalSection(row *listedTodo, phase assistantwire.CoreTaskPhase) {
	var terminal assistantwire.TodoBoardSectionKey
	switch phase {
	case assistantwire.CoreTaskPhaseDone:
		terminal = boardSectionDone
	case assistantwire.CoreTaskPhaseCancelled:
		terminal = boardSectionCancelled
	default:
		return
	}
	// Keep the v2 sort order for rows already in the correct terminal bucket.
	if section, _ := classifyBoardSection(*row); section != terminal {
		row.stateSection = string(terminal)
	}
}

func workspaceBoardMatches(row listedTodo, repos []repository.TaskRepository, sessions []proto.Session, now time.Time, query modapi.WorkspaceBoardQuery) bool {
	if query.Direction != "" && row.EffectiveDirectionID != string(query.Direction) {
		return false
	}
	if query.Repository != "" && !slices.ContainsFunc(repos, func(repo repository.TaskRepository) bool {
		return repo.RepoID == string(query.Repository)
	}) {
		return false
	}
	if query.StaleAfter == 0 {
		return true
	}
	section, _ := classifyBoardSection(row)
	return isBoardOpenSection(section) && workspaceBoardProgressAt(row.Todo, sessions).Before(now.Add(-query.StaleAfter))
}

// The progress board measures time since a report or visible Agent activity. Renaming a task does not refresh it.
func workspaceBoardProgressAt(task Todo, sessions []proto.Session) time.Time {
	var last time.Time
	if sv := task.Supervision; sv != nil && sv.Progress != nil &&
		cmp.Or(strings.TrimSpace(sv.Progress.Line), strings.TrimSpace(sv.Progress.Text)) != "" {
		last = sv.Progress.At
	}
	for _, session := range sessions {
		if strings.TrimSpace(session.Activity) == "" && strings.TrimSpace(session.LastText) == "" {
			continue
		}
		if !slices.ContainsFunc(task.Agents, func(agent TodoAgent) bool {
			return agent.MachineID == session.MachineID && agent.SessionID == session.SessionID && agent.ReleasedAt == nil
		}) {
			continue
		}
		at := cmp.Or(session.UpdatedAt, session.StateSince)
		if session.ActivityAt != nil {
			at = *session.ActivityAt
		}
		if at.After(last) {
			last = at
		}
	}
	if last.IsZero() && task.Responsible != nil && strings.TrimSpace(task.Notes) != "" {
		last = task.UpdatedAt
	}
	return cmp.Or(last, task.CreatedAt)
}
