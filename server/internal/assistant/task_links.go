package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
)

const maxTaskLinkBody = 64 << 10

var errTaskLinkManaged = errors.New("a personal delegation owns this link")

type taskLinkInputError struct{ error }

func (s *Service) taskLinkRoutes() {
	s.handleTask(assistantwire.RouteTaskListLinks, s.getTaskLinks)
	s.handleTask(assistantwire.RouteTaskAddLink, s.writeTaskLink)
	s.handleTask(assistantwire.RouteTaskUpdateLink, s.writeTaskLink)
	s.handleTask(assistantwire.RouteTaskPatchLink, s.writeTaskLink)
	s.handleTask(assistantwire.RouteTaskRemoveLink, s.removeTaskLink)
}

func (s *Service) taskLinkStore() (db.TaskLinkStore, bool) {
	if st, ok := s.store().(interface{ TaskLinks() db.TaskLinkStore }); ok {
		return st.TaskLinks(), true
	}
	return db.TaskLinkStore{}, false
}

func taskLinkRecord(l db.TaskLinkRow) assistantwire.TaskLinkRecord {
	return assistantwire.TaskLinkRecord{
		ID: assistantwire.TaskLinkID(l.ID), Kind: assistantwire.TaskLinkKind(l.Kind), ExternalRef: l.ExternalRef, SourceExtension: l.SourceExtension,
		Role: assistantwire.TaskLinkRole(l.Role.String()), DeliveryState: assistantwire.TaskLinkDeliveryState(l.DeliveryState), Label: l.Label, URL: l.URL,
		Meta: assistantwire.TaskLinkMetadata(l.MetaJSON), CreatedAt: l.CreatedAt, UpdatedAt: l.UpdatedAt,
	}
}

func (s *Service) listTaskLinks(ctx context.Context, id string) ([]assistantwire.TaskLinkRecord, error) {
	links := []assistantwire.TaskLinkRecord{}
	seen := map[string]bool{}
	appendLink := func(link assistantwire.TaskLinkRecord) {
		if key := taskLinkURLKey(link.URL); key != "" {
			if seen[key] {
				return
			}
			seen[key] = true
		}
		links = append(links, link)
	}
	if st, ok := s.store().(todoRepositoryStore); ok {
		set, err := st.TodoRepositories(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(set.Repositories) > 0 {
			todo, _ := s.todoNow(id)
			for _, row := range set.Repositories {
				for _, link := range row.Links {
					appendLink(repositoryTaskLinkRecord(row, link, todo))
				}
			}
		}
	}
	if st, ok := s.taskLinkStore(); ok {
		rows, err := st.ListForTask(ctx, id, nil)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			appendLink(taskLinkRecord(row))
		}
	}
	return links, nil
}

func (s *Service) getTaskLinks(w http.ResponseWriter, r *http.Request) {
	id, ok := s.ownerTaskID(w, r)
	if !ok {
		return
	}
	links, err := s.listTaskLinks(r.Context(), id)
	if err != nil {
		apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
		return
	}
	apierr.WriteJSON(w, assistantwire.TaskLinksReply{Links: links})
}

func (s *Service) writeTaskLink(w http.ResponseWriter, r *http.Request) {
	id, ok := s.ownerTaskID(w, r)
	if !ok {
		return
	}
	var in assistantwire.TaskLinkInput
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTaskLinkBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeBodyErr(w, err, err)
		return
	}
	link, err := s.saveTaskLink(r.Context(), id, in, r.Method == http.MethodPost)
	if err != nil {
		writeTaskLinkError(w, err)
		return
	}
	apierr.WriteJSON(w, assistantwire.TaskLinkReply{Link: link})
}

func (s *Service) saveTaskLink(ctx context.Context, id string, in assistantwire.TaskLinkInput, create bool) (assistantwire.TaskLinkRecord, error) {
	if !create && strings.HasPrefix(string(in.ID), repositoryTaskLinkPrefix) {
		edit := repository.LinkInput{Role: string(in.Role), Title: in.Label}
		return s.editRepositoryTaskLink(ctx, id, string(in.ID), &edit)
	}
	attributes, err := taskLinkAttributes(in)
	if err != nil {
		return assistantwire.TaskLinkRecord{}, taskLinkInputError{err}
	}
	kind, ref := strings.TrimSpace(string(in.Kind)), strings.TrimSpace(in.ExternalRef)
	if create {
		if in.ID != "" {
			return assistantwire.TaskLinkRecord{}, taskLinkInputError{errors.New("kind and external_ref are required for a new link")}
		}
		if kind == personalTodoLinkKind {
			return assistantwire.TaskLinkRecord{}, errTaskLinkManaged
		}
		if link, registered, err := s.addRegisteredRepositoryTaskLink(ctx, id, in, attributes.Role.String()); registered || err != nil {
			return link, err
		}
		if kind == "" || ref == "" {
			return assistantwire.TaskLinkRecord{}, taskLinkInputError{errors.New("kind and external_ref are required for a new link")}
		}
	}
	st, ok := s.taskLinkStore()
	if !ok {
		return assistantwire.TaskLinkRecord{}, errTodosUnavailable
	}
	now := time.Now().UTC()
	var row db.TaskLinkRow
	if create {
		row, err = st.CreateLink(ctx, db.TaskLinkRow{
			ID: "link_" + randomHex(8), TaskID: id, Kind: kind, ExternalRef: ref,
			TaskLinkAttributes: attributes, CreatedAt: now, UpdatedAt: now,
		})
	} else {
		current, lookupErr := taskLinkForWrite(ctx, st, id, string(in.ID))
		if lookupErr != nil {
			return assistantwire.TaskLinkRecord{}, lookupErr
		}
		if (in.Kind != "" && string(in.Kind) != current.Kind) || (in.ExternalRef != "" && in.ExternalRef != current.ExternalRef) {
			return assistantwire.TaskLinkRecord{}, taskLinkInputError{errors.New("a link's kind and external_ref cannot change")}
		}
		attributes.SourceExtension = current.SourceExtension
		row, err = st.UpdateLink(ctx, id, current.ID, attributes, now)
	}
	if err == nil {
		s.todosChanged(ctx)
	}
	return taskLinkRecord(row), err
}

func (s *Service) removeTaskLink(w http.ResponseWriter, r *http.Request) {
	id, ok := s.ownerTaskID(w, r)
	if !ok {
		return
	}
	if err := s.deleteTaskLink(r.Context(), id, r.URL.Query().Get("id")); err != nil {
		writeTaskLinkError(w, err)
		return
	}
	apierr.WriteJSON(w, assistantwire.TaskWriteOK{OK: true})
}

func (s *Service) deleteTaskLink(ctx context.Context, taskID, linkID string) error {
	if strings.HasPrefix(linkID, repositoryTaskLinkPrefix) {
		_, err := s.editRepositoryTaskLink(ctx, taskID, linkID, nil)
		return err
	}
	st, ok := s.taskLinkStore()
	if !ok {
		return errTodosUnavailable
	}
	row, err := taskLinkForWrite(ctx, st, taskID, linkID)
	if err != nil {
		return err
	}
	if err := st.DeleteLink(ctx, taskID, row.ID); err != nil {
		return err
	}
	s.todosChanged(ctx)
	return nil
}

func taskLinkForWrite(ctx context.Context, st db.TaskLinkStore, taskID, id string) (db.TaskLinkRow, error) {
	if strings.TrimSpace(id) == "" {
		return db.TaskLinkRow{}, taskLinkInputError{errors.New("link id is required")}
	}
	row, err := st.GetLink(ctx, id)
	switch {
	case err != nil:
		return db.TaskLinkRow{}, err
	case row.TaskID != taskID:
		return db.TaskLinkRow{}, pgx.ErrNoRows
	case row.Kind == personalTodoLinkKind:
		return db.TaskLinkRow{}, errTaskLinkManaged
	default:
		return row, nil
	}
}

func taskLinkAttributes(in assistantwire.TaskLinkInput) (db.TaskLinkAttributes, error) {
	var role db.TaskLinkRole
	switch in.Role {
	case "", assistantwire.TaskLinkRoleReference:
		role = db.TaskLinkReference()
	case assistantwire.TaskLinkRoleContext:
		role = db.TaskLinkContext()
	case assistantwire.TaskLinkRoleDelivery:
		role = db.TaskLinkDelivery()
	default:
		return db.TaskLinkAttributes{}, db.ErrInvalidTaskLinkRole
	}
	if in.DeliveryState != "" && role != db.TaskLinkDelivery() {
		return db.TaskLinkAttributes{}, errors.New("delivery_state requires a delivery link")
	}
	if in.URL != "" {
		u, err := url.Parse(in.URL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
			return db.TaskLinkAttributes{}, errors.New("url must be an absolute HTTP(S) URL")
		}
	}
	return db.TaskLinkAttributes{
		Role: role, DeliveryState: string(in.DeliveryState), Label: in.Label, URL: in.URL, MetaJSON: json.RawMessage(in.Meta),
	}, nil
}

func writeTaskLinkError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	var inputErr taskLinkInputError
	var repositoryErr repository.Problem
	switch {
	case errors.As(err, &inputErr):
		apierr.Write(w, http.StatusBadRequest, inputErr.error)
	case errors.Is(err, errTaskLinkManaged):
		apierr.WriteCode(w, http.StatusConflict, "task_link_managed", err)
	case errors.Is(err, errTodosUnavailable):
		apierr.Write(w, http.StatusServiceUnavailable, errTodosUnavailable)
	case errors.Is(err, db.ErrTodoNotFound):
		writeTaskNotFound(w)
	case errors.Is(err, pgx.ErrNoRows):
		apierr.WriteCode(w, http.StatusNotFound, "task_link_not_found", errors.New("task link not found"))
	case errors.As(err, &repositoryErr):
		taskRepositoriesError(w, err)
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		apierr.WriteCode(w, http.StatusConflict, "task_link_exists", errors.New("the task already has this link"))
	case pgErr != nil && pgErr.Code == "23503":
		writeTaskNotFound(w)
	default:
		apierr.Write(w, http.StatusInternalServerError, err)
	}
}
