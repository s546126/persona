package assistant

import (
	"cmp"
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/i18n"
)

const repositoryTaskLinkPrefix = "repo_link:"

var errRepositoryTaskLinkRole = taskLinkInputError{i18n.ErrEnglish("task-repositories.link_role")}

type repositoryTaskLinkStore interface {
	AddRegisteredTodoRepositoryLink(context.Context, string, repository.Identity, repository.LinkInput) (repository.TaskSet, bool, error)
	EditTodoRepositoryLink(context.Context, string, string, string, string, *repository.LinkInput) (repository.TaskSet, repository.TaskSet, error)
}

func (s *Service) addRegisteredRepositoryTaskLink(ctx context.Context, id string, in assistantwire.TaskLinkInput, role string) (assistantwire.TaskLinkRecord, bool, error) {
	identity, link, parsed := parseTaskRepositoryURL(cmp.Or(in.URL, in.ExternalRef))
	st, available := s.store().(repositoryTaskLinkStore)
	if !parsed || !available {
		return assistantwire.TaskLinkRecord{}, false, nil
	}
	input := repository.LinkInput{URL: link.CanonicalURL, Role: role, Title: in.Label}
	set, registered, err := st.AddRegisteredTodoRepositoryLink(ctx, id, identity, input)
	if registered && in.Role == assistantwire.TaskLinkRoleContext && errors.Is(err, repository.Problem("invalid")) {
		return assistantwire.TaskLinkRecord{}, true, errRepositoryTaskLinkRole
	}
	if err != nil || !registered {
		return assistantwire.TaskLinkRecord{}, registered, err
	}

	s.reconcilePRLinkEdit(ctx, id, repository.TaskSet{}, set, prLinkEditInputs("", []repository.LinkInput{input}))
	s.todosChanged(ctx)
	out, err := s.projectSavedRepositoryTaskLink(set, func(row repository.TaskRepository, saved repository.TaskLink) bool {
		return row.SourceSnapshot.Identity == identity && saved.Kind == link.Kind && saved.Number == link.Number
	})
	return out, true, err
}

func (s *Service) editRepositoryTaskLink(ctx context.Context, id, linkID string, edit *repository.LinkInput) (assistantwire.TaskLinkRecord, error) {
	// The repository ID is last so it can contain the separator without escaping.
	parts := strings.SplitN(strings.TrimPrefix(linkID, repositoryTaskLinkPrefix), ":", 3)
	if len(parts) != 3 {
		return assistantwire.TaskLinkRecord{}, pgx.ErrNoRows
	}
	kind, number, repoID := parts[0], parts[1], parts[2]
	var explicit []prLinkEditInput
	if edit != nil {
		if _, problem := repository.NormalizeLinkRole(edit.Role); problem != "" {
			return assistantwire.TaskLinkRecord{}, errRepositoryTaskLinkRole
		}
		explicit = prLinkEditInputs(repoID, []repository.LinkInput{{Kind: kind, Number: number, Role: edit.Role}})
	}
	st, ok := s.store().(repositoryTaskLinkStore)
	if !ok {
		return assistantwire.TaskLinkRecord{}, errTodosUnavailable
	}
	before, after, err := st.EditTodoRepositoryLink(ctx, id, repoID, kind, number, edit)
	if err != nil {
		return assistantwire.TaskLinkRecord{}, err
	}
	s.reconcilePRLinkEdit(ctx, id, before, after, explicit)
	s.todosChanged(ctx)
	if edit == nil {
		return assistantwire.TaskLinkRecord{}, nil
	}
	return s.projectSavedRepositoryTaskLink(after, func(row repository.TaskRepository, link repository.TaskLink) bool {
		return row.RepoID == repoID && link.Kind == kind && link.Number == number
	})
}

func (s *Service) projectSavedRepositoryTaskLink(set repository.TaskSet, match func(repository.TaskRepository, repository.TaskLink) bool) (assistantwire.TaskLinkRecord, error) {
	for _, row := range set.Repositories {
		for _, link := range row.Links {
			if match(row, link) {
				todo, _ := s.todoNow(set.TodoID)
				return repositoryTaskLinkRecord(row, link, todo), nil
			}
		}
	}
	return assistantwire.TaskLinkRecord{}, pgx.ErrNoRows
}

func repositoryTaskLinkRecord(row repository.TaskRepository, link repository.TaskLink, todo Todo) assistantwire.TaskLinkRecord {
	identity := row.SourceSnapshot.Identity
	provider := identity.Provider
	if provider != repository.GitHub && provider != repository.GitLab {
		provider = "repository"
	}
	kind := "issue"
	if link.Kind == "pull_request" {
		kind = "pr"
		if provider == repository.GitLab {
			kind = "mr"
		}
	}
	role, _ := repository.NormalizeLinkRole(link.Role)
	ref := identity.Path + "#" + link.Number
	out := assistantwire.TaskLinkRecord{
		ID:          assistantwire.TaskLinkID(repositoryTaskLinkPrefix + link.Kind + ":" + link.Number + ":" + row.RepoID),
		Kind:        assistantwire.TaskLinkKind(provider + "_" + kind),
		ExternalRef: ref, SourceExtension: "repository", Role: assistantwire.TaskLinkRole(role),
		Label: cmp.Or(link.Title, ref), URL: link.CanonicalURL,
	}
	if link.Kind == "pull_request" && role == repository.LinkRoleDelivery {
		out.DeliveryState = observedRepositoryTaskLinkState(todo, link.CanonicalURL)
	}
	return out
}

func observedRepositoryTaskLinkState(todo Todo, raw string) assistantwire.TaskLinkDeliveryState {
	key := normalizeRepoGateURL(raw)
	state := ""
	if todo.PRStatus != nil && normalizeRepoGateURL(todo.PRStatus.URL) == key {
		state = todo.PRStatus.State
	} else {
		for _, pr := range todo.OtherPRs {
			if normalizeRepoGateURL(pr.URL) == key {
				state = pr.State
				break
			}
		}
	}
	switch state {
	case "open", "closed", "merged":
		return assistantwire.TaskLinkDeliveryState(state)
	default:
		return ""
	}
}

// parseTaskRepositoryURL accepts repository URLs copied from a browser. Validate the original
// address too if query, fragment, or trailing slash normalization changed it.
func parseTaskRepositoryURL(raw string) (repository.Identity, repository.TaskLink, bool) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.RawPath != "" {
		return repository.Identity{}, repository.TaskLink{}, false
	}
	u.RawQuery, u.Fragment, u.RawFragment, u.ForceQuery = "", "", "", false
	u.Path = strings.TrimSuffix(u.Path, "/")
	canonicalInput := u.String()
	identity, link, err := repository.ParseTaskLink(canonicalInput)
	if err == nil && canonicalInput != raw {
		_, err = repository.Parse(raw, identity.Provider)
	}
	return identity, link, err == nil
}

func taskLinkURLKey(raw string) string {
	if _, link, ok := parseTaskRepositoryURL(raw); ok {
		return link.CanonicalURL
	}
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return raw
	}
	u.Host = strings.ToLower(u.Host)
	if port := u.Port(); u.Scheme == "https" && port == "443" || u.Scheme == "http" && port == "80" {
		u.Host = strings.TrimSuffix(u.Host, ":"+port)
	}
	if u.Path == "" {
		u.Path = "/"
	}
	return u.String()
}
