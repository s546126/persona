package assistant

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistant/repository"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/taskworkspace"
)

const (
	// Bounds for discovering Git repositories under a non-git task directory.
	maxReviewDiscoverDirs      = 24
	reviewDiscoverConcurrency  = 4
	reviewDiscoverListTimeout  = 10 * time.Second
	reviewDiscoverProbeTimeout = 15 * time.Second

	// Bounds for sibling repository metadata and supervisor notes.
	maxReviewOtherRepos     = 6
	maxReviewRepoLabelRunes = 64
	maxReviewOtherNoteRunes = 512

	methodReviewFsTaskList       = "fs.task.list"
	methodReviewFsList           = "fs.list"
	methodReviewFsStat           = "fs.stat"
	methodReviewWorkspaceResolve = "workspace.resolve"
	methodReviewWorktreeStatus   = "worktree.status"
)

// reviewDiscoverTimeout bounds the full non-git repository discovery phase (var for tests).
var reviewDiscoverTimeout = 45 * time.Second

type reviewDirListRequest struct {
	Cwd  string `json:"cwd"`
	Path string `json:"path"`
}

type reviewDirEntry struct {
	Name       string `json:"name"`
	Dir        bool   `json:"dir"`
	Symlink    bool   `json:"symlink,omitempty"`
	LinkTarget string `json:"link_target,omitempty"`
	LinkBroken bool   `json:"link_broken,omitempty"`
}

type reviewDirList struct {
	Path      string           `json:"path"`
	Entries   []reviewDirEntry `json:"entries"`
	Truncated bool             `json:"truncated"`
}

type reviewResolveRequest struct {
	Path string `json:"path"`
}

type reviewStatRequest struct {
	Paths  []string `json:"paths"`
	Detail bool     `json:"detail"`
}

type reviewPathStat struct {
	Path       string `json:"path"`
	Entry      string `json:"kind"`
	Symlink    bool   `json:"symlink,omitempty"`
	LinkTarget string `json:"link_target,omitempty"`
	LinkReal   string `json:"link_real,omitempty"`
	LinkBroken bool   `json:"link_broken,omitempty"`
}

type reviewStatResponse struct {
	Stats []reviewPathStat `json:"stats"`
}

type reviewRepoCandidate struct {
	path        string
	realPath    string
	bound       bool
	aliasMatch  bool
	underParent bool
}

type probedReviewRepo struct {
	root       string
	rev        *proto.GitReview
	scope      string
	bound      bool
	aliasMatch bool
}

type probeBatchOutcome struct {
	changed      []probedReviewRepo
	gitCount     int
	mainCheckout bool
	unverified   bool
	firstErr     error
}

type resolvedReviewRepo struct {
	root         string
	rev          *proto.GitReview
	scope        string
	otherRepos   []string
	noRepo       bool
	noChange     bool
	occupied     bool
	mainCheckout bool
	unverified   bool
}

// isNotGitRepoErr reports whether err is specifically git.review's "not a Git repository"
// refusal (proto.CodeNotGit), distinct from real runtime/git/permission/offline errors.
func isNotGitRepoErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == proto.CodeNotGit
}

func isNoFolderErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == proto.CodeNoFolder
}

func isMethodUnsupportedErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == proto.CodeNodeOutdated || re.Code == "method_not_found") {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unknown method") || strings.Contains(msg, "method not found")
}

func isFilesystemRoot(p string) bool {
	if !proto.NodeAbs(p) {
		return false
	}
	clean := proto.NodeClean(p)
	return proto.NodeClean(proto.NodeJoin(clean, "..")) == clean
}

// skipReviewChildDiscovery blocks Priority 2 directory scanning on filesystem roots,
// system temporary roots, machine home directories, and any ancestor containing home.
func (s *Service) skipReviewChildDiscovery(ctx context.Context, machine, dir string, key func(string) string) bool {
	if !proto.NodeAbs(dir) || isFilesystemRoot(dir) {
		return true
	}
	var home, homeReal string
	m, ok := s.machineByName(ctx, machine)
	if effective := s.effectiveBoardMachine(machine); !ok && effective != machine {
		m, ok = s.machineByName(ctx, effective)
	}
	if ok {
		home, homeReal = m.Home, m.HomeReal
	}
	if hostDir(dir, home, homeReal) {
		return true
	}
	dirKey := key(dir)
	rawDir := proto.NodeKey(dir)
	switch dirKey {
	case "/private/tmp", "/private/var/tmp":
		return true
	}
	if proto.NodeAbs(home) && nodePathWithin(proto.NodeKey(home), rawDir) {
		return true
	}
	if proto.NodeAbs(homeReal) && nodePathWithin(proto.NodeKey(homeReal), rawDir) {
		return true
	}
	return false
}

func safeReviewChildName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return false
	}
	if strings.HasPrefix(name, ".") {
		return false
	}
	if strings.EqualFold(name, "node_modules") || strings.EqualFold(name, "__pycache__") {
		return false
	}
	return true
}

func safeRelativeRepoPath(base, rel string) (string, bool) {
	if !proto.NodeAbs(base) {
		return "", false
	}
	rel = strings.TrimSpace(rel)
	if rel == "" || rel == "." || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, `\`) || proto.WindowsPath(rel) {
		return "", false
	}
	parts := strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' })
	if len(parts) == 0 {
		return "", false
	}
	joined := proto.NodeClean(base)
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", false
		}
		joined = proto.NodeJoin(joined, part)
	}
	if !nodePathWithin(joined, base) || proto.NodeKey(joined) == proto.NodeKey(base) {
		return "", false
	}
	return joined, true
}

func mapPathToRealParent(p, parentLogical, parentReal string, key func(string) string) string {
	if !proto.NodeAbs(p) || !proto.NodeAbs(parentLogical) || !proto.NodeAbs(parentReal) {
		return ""
	}
	pk, lk, rk := key(p), key(parentLogical), key(parentReal)
	if lk == rk || !nodePathWithin(pk, lk) {
		return ""
	}
	if pk == lk {
		return proto.NodeClean(parentReal)
	}
	normP := strings.ReplaceAll(proto.NodeClean(p), `\`, "/")
	normL := strings.TrimRight(strings.ReplaceAll(proto.NodeClean(parentLogical), `\`, "/"), "/")
	var suffix string
	if proto.WindowsPath(parentLogical) {
		if !strings.HasPrefix(strings.ToUpper(normP), strings.ToUpper(normL)+"/") {
			return ""
		}
		suffix = normP[len(normL)+1:]
	} else {
		var ok bool
		suffix, ok = strings.CutPrefix(normP, normL+"/")
		if !ok {
			return ""
		}
	}
	joined, ok := safeRelativeRepoPath(parentReal, suffix)
	if !ok {
		return ""
	}
	return joined
}

func matchesCandidatePath(gotKey string, expectedKeys ...string) bool {
	if gotKey == "" {
		return false
	}
	for _, want := range expectedKeys {
		if want != "" && gotKey == want {
			return true
		}
	}
	return false
}

func nodeBase(p string) string {
	clean := strings.TrimRight(strings.ReplaceAll(proto.NodeClean(p), `\`, "/"), "/")
	if clean == "" {
		return ""
	}
	if i := strings.LastIndexByte(clean, '/'); i >= 0 {
		return clean[i+1:]
	}
	return clean
}

func nodeParentAndBase(p string) string {
	clean := strings.TrimRight(strings.ReplaceAll(proto.NodeClean(p), `\`, "/"), "/")
	parts := strings.Split(clean, "/")
	if len(parts) >= 2 && parts[len(parts)-2] != "" && !strings.HasSuffix(parts[len(parts)-2], ":") {
		return parts[len(parts)-2] + "/" + parts[len(parts)-1]
	}
	return nodeBase(p)
}

func reviewRepoLabels(roots []string) []string {
	counts := make(map[string]int, len(roots))
	bases := make([]string, len(roots))
	for i, r := range roots {
		b := nodeBase(r)
		bases[i] = b
		counts[b]++
	}
	out := make([]string, len(roots))
	for i, r := range roots {
		label := bases[i]
		if counts[bases[i]] > 1 {
			label = nodeParentAndBase(r)
		}
		if utf8.RuneCountInString(label) > maxReviewRepoLabelRunes {
			label = clip(label, maxReviewRepoLabelRunes-1)
		}
		out[i] = label
	}
	return out
}

func (s *Service) resolveReviewParentRealPath(ctx context.Context, machine, dir string) (string, error) {
	if !proto.NodeAbs(dir) {
		return "", nil
	}
	qctx, cancel := context.WithTimeout(ctx, reviewDiscoverListTimeout)
	defer cancel()
	var ws proto.Workspace
	err := s.call(qctx, machine, methodReviewWorkspaceResolve, reviewResolveRequest{Path: dir}, &ws)
	if err != nil {
		if isMethodUnsupportedErr(err) {
			return "", nil
		}
		return "", err
	}
	if ws.Available && proto.NodeAbs(ws.Cwd) {
		return proto.NodeClean(ws.Cwd), nil
	}
	return "", nil
}

// checkDotGitSafe inspects <repoDir>/.git via fs.stat(detail=true) to block
// .git symlink escapes before running Git commands in the candidate directory.
// Returns "" when safe, or a whyReview* reason when rejected.
func (s *Service) checkDotGitSafe(ctx context.Context, machine, repoDir string) (string, error) {
	dotGit := proto.NodeJoin(repoDir, ".git")
	qctx, cancel := context.WithTimeout(ctx, reviewDiscoverListTimeout)
	defer cancel()
	var res reviewStatResponse
	err := s.call(qctx, machine, methodReviewFsStat, reviewStatRequest{Paths: []string{dotGit}, Detail: true}, &res)
	if err != nil {
		if isMethodUnsupportedErr(err) {
			return "", nil
		}
		return whyReviewUnknown, err
	}
	if len(res.Stats) == 0 {
		return "", nil
	}
	st := res.Stats[0]
	if st.Entry == "denied" {
		return whyReviewUnknown, errors.New("permission denied inspecting .git")
	}
	if st.Symlink || st.LinkBroken || st.LinkTarget != "" || st.LinkReal != "" {
		return whyReviewUnknown, nil
	}
	return "", nil
}

// verifyReviewRepoWorktree enforces #21624's linked-worktree guard on any resolved or
// discovered candidate repository: rejects main checkouts, .git symlinks, unverified
// roots, and (for non-bound Priority 2 child directories) foreign worktrees (!st.Ours).
// Returns "" when verified, or whyReviewMain / whyReviewUnknown when rejected.
func (s *Service) verifyReviewRepoWorktree(ctx context.Context, machine, repoRoot, expectedLogical, expectedReal string, requireOurs bool, key func(string) string) (string, error) {
	why, err := s.checkDotGitSafe(ctx, machine, repoRoot)
	if err != nil || why != "" {
		return why, err
	}
	return s.verifyReviewRepoWorktreeStatus(ctx, machine, repoRoot, expectedLogical, expectedReal, requireOurs, key)
}

func (s *Service) verifyReviewRepoWorktreeStatus(ctx context.Context, machine, repoRoot, expectedLogical, expectedReal string, requireOurs bool, key func(string) string) (string, error) {
	qctx, cancel := context.WithTimeout(ctx, reviewDiscoverProbeTimeout)
	defer cancel()
	var wt proto.WorktreeStatus
	if err := s.call(qctx, machine, methodReviewWorktreeStatus, map[string]string{"cwd": repoRoot}, &wt); err != nil {
		return whyReviewUnknown, err
	}
	if !proto.NodeAbs(wt.Path) {
		return whyReviewUnknown, nil
	}
	wtKey := key(wt.Path)
	if !matchesCandidatePath(wtKey, key(repoRoot), expectedLogical, expectedReal) {
		return whyReviewUnknown, nil
	}
	if !wt.Worktree {
		return whyReviewMain, nil
	}
	if !proto.NodeAbs(wt.Root) || key(wt.Root) == wtKey {
		return whyReviewUnknown, nil
	}
	if requireOurs && !wt.Ours {
		return whyReviewUnknown, nil
	}
	return "", nil
}

// collectBoundReviewRepos returns Priority 1 bound repository / workspace paths on
// run.MachineID, plus lowercased alias names from todo_repositories to prioritize
// matching depth-1 subdirectories under run.Cwd during Priority 2 discovery.
func (s *Service) collectBoundReviewRepos(ctx context.Context, t Todo, run AutoReview, parentReal string, key func(string) string) ([]reviewRepoCandidate, map[string]bool) {
	targetMachine := s.effectiveBoardMachine(run.MachineID)
	parentKey := key(run.Cwd)
	seen := map[string]bool{parentKey: true}
	if parentReal != "" {
		seen[key(parentReal)] = true
	}
	skipRepoIDs := map[string]bool{}
	skipPaths := map[string]bool{}
	markSkippedPath := func(raw string) {
		raw = strings.TrimSpace(raw)
		if !proto.NodeAbs(raw) {
			return
		}
		clean := proto.NodeClean(raw)
		skipPaths[key(clean)] = true
		if realMapped := mapPathToRealParent(clean, run.Cwd, parentReal, key); realMapped != "" {
			skipPaths[key(realMapped)] = true
		}
	}
	var out []reviewRepoCandidate
	add := func(raw string) {
		raw = strings.TrimSpace(raw)
		if !proto.NodeAbs(raw) {
			return
		}
		clean := proto.NodeClean(raw)
		k := key(clean)
		if k == "" || seen[k] || skipPaths[k] {
			return
		}
		realMapped := mapPathToRealParent(clean, run.Cwd, parentReal, key)
		if realMapped != "" && (seen[key(realMapped)] || skipPaths[key(realMapped)]) {
			return
		}
		seen[k] = true
		if realMapped != "" {
			seen[key(realMapped)] = true
		}
		out = append(out, reviewRepoCandidate{path: clean, realPath: realMapped, bound: true})
	}

	var resolvedWS *TaskWorkspaceResolved
	var planOpID string
	if p, i, err := s.currentPlanAssignment(ctx, t); err == nil && p != nil && i >= 0 && i < len(p.Tasks) {
		if w := p.Tasks[i].WorkspaceResolved; w != nil && s.effectiveBoardMachine(w.Machine) == targetMachine {
			resolvedWS = w
			planOpID = strings.TrimSpace(w.OperationID)
		}
	}

	var taskWorkspaces []*taskworkspace.Record
	if st, ok := s.store().(taskWorkspaceStore); ok {
		ops := []string{""}
		if planOpID != "" {
			ops = append(ops, planOpID)
		}
		seenOp := map[string]bool{}
		for _, op := range ops {
			rec, err := st.TaskWorkspace(ctx, t.ID, op)
			if err != nil || rec == nil || rec.State == "removed" {
				continue
			}
			if rec.OperationID != "" {
				if seenOp[rec.OperationID] {
					continue
				}
				seenOp[rec.OperationID] = true
			}
			if s.effectiveBoardMachine(rec.Plan.Source.MachineID) != targetMachine {
				continue
			}
			taskWorkspaces = append(taskWorkspaces, rec)
			for _, inst := range rec.Repositories {
				if inst.Removed || inst.State == "removed" || inst.State == "failed" {
					if inst.RepoID != "" {
						skipRepoIDs[inst.RepoID] = true
					}
					markSkippedPath(inst.Path)
				}
			}
		}
	}

	if resolvedWS != nil {
		for _, repo := range resolvedWS.Repositories {
			if repo.ResolvedCommit == "" || (repo.RepoID != "" && skipRepoIDs[repo.RepoID]) {
				continue
			}
			if proto.NodeAbs(repo.AbsolutePath) {
				add(repo.AbsolutePath)
			} else if joined, ok := safeRelativeRepoPath(resolvedWS.Path, repo.RelativePath); ok {
				add(joined)
			}
		}
		add(resolvedWS.Path)
	}

	for _, rec := range taskWorkspaces {
		for _, inst := range rec.Repositories {
			if inst.Removed || inst.State == "removed" || inst.State == "failed" {
				continue
			}
			add(inst.Path)
		}
		if rec.State == "ready" {
			for _, rp := range rec.Plan.Repositories {
				if rp.RepoID != "" && skipRepoIDs[rp.RepoID] {
					continue
				}
				add(rp.AbsolutePath)
			}
			add(rec.Plan.RootPath)
		}
	}

	// Copy task-owned workspace claims without holding s.tasks.mu across any RPC/store work.
	var claimed []string
	prefix := targetMachine + "\x00"
	s.tasks.mu.Lock()
	for claim, owner := range s.tasks.workspaceClaims {
		if owner == t.ID {
			if dir, ok := strings.CutPrefix(claim, prefix); ok {
				claimed = append(claimed, dir)
			}
		}
	}
	s.tasks.mu.Unlock()
	slices.Sort(claimed)
	for _, dir := range claimed {
		add(dir)
	}

	var aliases map[string]bool
	if set, err := s.savedTodoRepositories(ctx, t.ID); err == nil && len(set.Repositories) > 0 {
		aliases = make(map[string]bool, len(set.Repositories)*2)
		for _, row := range set.Repositories {
			if name := strings.TrimSpace(row.DirectoryAlias); safeReviewChildName(name) {
				aliases[strings.ToLower(name)] = true
			}
			if def := strings.TrimSpace(repository.DefaultAlias(row.SourceSnapshot.Identity)); safeReviewChildName(def) {
				aliases[strings.ToLower(def)] = true
			}
		}
	}

	return out, aliases
}

func (s *Service) isBoundReviewRepo(ctx context.Context, t Todo, run AutoReview, repoRoot, parentReal string, key func(string) string) bool {
	rk := key(repoRoot)
	if rk == "" {
		return false
	}
	bound, _ := s.collectBoundReviewRepos(ctx, t, run, parentReal, key)
	for _, c := range bound {
		if key(c.path) == rk || (c.realPath != "" && key(c.realPath) == rk) {
			return true
		}
	}
	return false
}

// listChildReviewRepos lists immediate depth-1 non-symlink subdirectories under parentDir
// on machine using fs.task.list (falling back to fs.list only on nodes that lack fs.task.list).
func (s *Service) listChildReviewRepos(ctx context.Context, machine, parentDir, parentReal string, key func(string) string, seen map[string]bool, aliases map[string]bool, limit int) ([]reviewRepoCandidate, error) {
	if limit <= 0 || s.skipReviewChildDiscovery(ctx, machine, parentDir, key) || (parentReal != "" && s.skipReviewChildDiscovery(ctx, machine, parentReal, key)) {
		return nil, nil
	}
	req := reviewDirListRequest{Cwd: parentDir, Path: "."}
	callList := func(method string) (reviewDirList, error) {
		var out reviewDirList
		qctx, cancel := context.WithTimeout(ctx, reviewDiscoverListTimeout)
		defer cancel()
		err := s.call(qctx, machine, method, req, &out)
		return out, err
	}
	res, err := callList(methodReviewFsTaskList)
	if err != nil && isMethodUnsupportedErr(err) {
		res, err = callList(methodReviewFsList)
	}
	if err != nil {
		return nil, err
	}

	parentKey := key(parentDir)
	parentRealKey := ""
	if parentReal != "" {
		parentRealKey = key(parentReal)
	}
	var prioritized, others []reviewRepoCandidate
	for _, e := range res.Entries {
		if !e.Dir || e.Symlink || e.LinkBroken || e.LinkTarget != "" || !safeReviewChildName(e.Name) {
			continue
		}
		child := proto.NodeJoin(parentDir, e.Name)
		if !proto.NodeAbs(child) {
			continue
		}
		childKey := key(child)
		if childKey == parentKey || !nodePathWithin(childKey, parentKey) || seen[childKey] {
			continue
		}
		childReal := ""
		if parentReal != "" {
			childReal = proto.NodeJoin(parentReal, e.Name)
			childRealKey := key(childReal)
			if childRealKey == parentRealKey || !nodePathWithin(childRealKey, parentRealKey) || seen[childRealKey] {
				continue
			}
			seen[childRealKey] = true
		}
		seen[childKey] = true
		cand := reviewRepoCandidate{path: child, realPath: childReal, underParent: true}
		if aliases[strings.ToLower(e.Name)] {
			cand.aliasMatch = true
			prioritized = append(prioritized, cand)
		} else {
			others = append(others, cand)
		}
	}
	cmpPath := func(a, b reviewRepoCandidate) int { return strings.Compare(key(a.path), key(b.path)) }
	slices.SortFunc(prioritized, cmpPath)
	slices.SortFunc(others, cmpPath)
	all := append(prioritized, others...)
	if len(all) > limit {
		all = all[:limit]
	}
	return all, nil
}

func (s *Service) probeReviewRepos(ctx context.Context, machine, parentDir, parentReal string, candidates []reviewRepoCandidate, key func(string) string) probeBatchOutcome {
	if len(candidates) == 0 {
		return probeBatchOutcome{}
	}
	type probeResult struct {
		isGit        bool
		mainCheckout bool
		unverified   bool
		repo         probedReviewRepo
		err          error
	}
	results := make([]probeResult, len(candidates))
	jobs := make(chan int, len(candidates))
	for i := range candidates {
		jobs <- i
	}
	close(jobs)

	parentKey := key(parentDir)
	parentRealKey := ""
	if parentReal != "" {
		parentRealKey = key(parentReal)
	}
	workers := min(reviewDiscoverConcurrency, len(candidates))
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if err := ctx.Err(); err != nil {
					results[idx] = probeResult{err: err}
					continue
				}
				cand := candidates[idx]
				dotGitWhy, dotGitErr := s.checkDotGitSafe(ctx, machine, cand.path)
				if dotGitErr != nil {
					results[idx] = probeResult{err: dotGitErr}
					continue
				}
				if dotGitWhy != "" {
					results[idx] = probeResult{unverified: true}
					continue
				}
				rev, scope, err := s.reviewChangeWithTimeout(ctx, machine, cand.path, reviewDiscoverProbeTimeout)
				if err != nil {
					if isNotGitRepoErr(err) || (!cand.bound && isNoFolderErr(err)) {
						continue
					}
					results[idx] = probeResult{err: err}
					continue
				}
				if !proto.NodeAbs(rev.Root) {
					results[idx] = probeResult{unverified: true}
					continue
				}
				rootKey := key(rev.Root)
				expectedLogical := key(cand.path)
				expectedReal := ""
				if cand.realPath != "" {
					expectedReal = key(cand.realPath)
				}
				if !matchesCandidatePath(rootKey, expectedLogical, expectedReal) {
					results[idx] = probeResult{unverified: true}
					continue
				}
				if cand.underParent {
					inLogical := nodePathWithin(rootKey, parentKey) && rootKey != parentKey
					inReal := parentRealKey != "" && nodePathWithin(rootKey, parentRealKey) && rootKey != parentRealKey
					if !inLogical && !inReal {
						results[idx] = probeResult{unverified: true}
						continue
					}
				}
				repoRoot := proto.NodeClean(rev.Root)
				var wtWhy string
				var wtErr error
				if key(repoRoot) == expectedLogical {
					wtWhy, wtErr = s.verifyReviewRepoWorktreeStatus(ctx, machine, repoRoot, expectedLogical, expectedReal, !cand.bound, key)
				} else {
					wtWhy, wtErr = s.verifyReviewRepoWorktree(ctx, machine, repoRoot, expectedLogical, expectedReal, !cand.bound, key)
				}
				if wtErr != nil {
					results[idx] = probeResult{err: wtErr}
					continue
				}
				switch wtWhy {
				case whyReviewMain:
					results[idx] = probeResult{mainCheckout: true}
					continue
				case whyReviewUnknown:
					results[idx] = probeResult{unverified: true}
					continue
				}
				results[idx] = probeResult{
					isGit: true,
					repo:  probedReviewRepo{root: repoRoot, rev: rev, scope: scope, bound: cand.bound, aliasMatch: cand.aliasMatch},
				}
			}
		}()
	}
	wg.Wait()

	seenRoots := map[string]bool{}
	var out probeBatchOutcome
	for _, r := range results {
		if r.err != nil {
			if out.firstErr == nil {
				out.firstErr = r.err
			}
			continue
		}
		if r.mainCheckout {
			out.mainCheckout = true
			continue
		}
		if r.unverified {
			out.unverified = true
			continue
		}
		if !r.isGit {
			continue
		}
		rk := key(r.repo.root)
		if seenRoots[rk] {
			continue
		}
		seenRoots[rk] = true
		out.gitCount++
		if len(r.repo.rev.Files) > 0 || r.repo.rev.Truncated {
			out.changed = append(out.changed, r.repo)
		}
	}
	return out
}

// resolveAutoReviewRepo resolves the real Git repository root(s) when run.Cwd is not a Git
// repository: Priority 1 checks bound task repositories/workspaces on run.MachineID; Priority 2
// safely inspects immediate depth-1 child directories under run.Cwd. Pure non-code tasks with
// no Git repository anywhere return noRepo=true so runAutoReview skips gracefully.
func (s *Service) resolveAutoReviewRepo(ctx context.Context, t Todo, run AutoReview, worker proto.Session, list []proto.Session) (resolvedReviewRepo, error) {
	dctx, cancel := context.WithTimeout(ctx, reviewDiscoverTimeout)
	defer cancel()

	key := s.taskDirKey(dctx, run.MachineID)
	parentReal, err := s.resolveReviewParentRealPath(dctx, run.MachineID, run.Cwd)
	if err != nil {
		return resolvedReviewRepo{}, err
	}
	seen := map[string]bool{key(run.Cwd): true}
	if parentReal != "" {
		seen[key(parentReal)] = true
	}

	boundCandidates, aliases := s.collectBoundReviewRepos(dctx, t, run, parentReal, key)
	if len(boundCandidates) > maxReviewDiscoverDirs {
		boundCandidates = boundCandidates[:maxReviewDiscoverDirs]
	}
	for _, c := range boundCandidates {
		seen[key(c.path)] = true
		if c.realPath != "" {
			seen[key(c.realPath)] = true
		}
	}

	var allChanged []probedReviewRepo
	totalGit := 0
	var firstErr error
	occupiedChanged := false
	mainCheckoutFound := false
	unverifiedFound := false

	filterEligible := func(repos []probedReviewRepo) []probedReviewRepo {
		var eligible []probedReviewRepo
		for _, r := range repos {
			if s.reviewDirOccupied(ctx, t.ID, worker, r.root, "", list) {
				occupiedChanged = true
				continue
			}
			eligible = append(eligible, r)
		}
		return eligible
	}

	if len(boundCandidates) > 0 {
		batch := s.probeReviewRepos(dctx, run.MachineID, run.Cwd, parentReal, boundCandidates, key)
		if dctx.Err() != nil {
			return resolvedReviewRepo{}, dctx.Err()
		}
		if batch.firstErr != nil {
			return resolvedReviewRepo{}, batch.firstErr
		}
		totalGit += batch.gitCount
		mainCheckoutFound = mainCheckoutFound || batch.mainCheckout
		unverifiedFound = unverifiedFound || batch.unverified
		allChanged = append(allChanged, filterEligible(batch.changed)...)
	}

	// Only scan depth-1 child directories when Priority 1 found no eligible changed repository.
	if len(allChanged) == 0 {
		remaining := maxReviewDiscoverDirs - len(boundCandidates)
		childCandidates, listErr := s.listChildReviewRepos(dctx, run.MachineID, run.Cwd, parentReal, key, seen, aliases, remaining)
		if listErr != nil {
			return resolvedReviewRepo{}, listErr
		}
		if len(childCandidates) > 0 {
			batch := s.probeReviewRepos(dctx, run.MachineID, run.Cwd, parentReal, childCandidates, key)
			totalGit += batch.gitCount
			mainCheckoutFound = mainCheckoutFound || batch.mainCheckout
			unverifiedFound = unverifiedFound || batch.unverified
			if firstErr == nil && batch.firstErr != nil {
				firstErr = batch.firstErr
			}
			allChanged = append(allChanged, filterEligible(batch.changed)...)
		}
	}

	if dctx.Err() != nil {
		return resolvedReviewRepo{}, dctx.Err()
	}
	if len(allChanged) > 0 {
		// Deduplicate across stages and choose primary changed repo deterministically:
		// bound repos first, then bound alias matches, then most changed files (truncated highest), then lexical root key.
		deduped := make([]probedReviewRepo, 0, len(allChanged))
		seenRoot := map[string]bool{}
		for _, r := range allChanged {
			rk := key(r.root)
			if seenRoot[rk] {
				continue
			}
			seenRoot[rk] = true
			deduped = append(deduped, r)
		}
		slices.SortFunc(deduped, func(a, b probedReviewRepo) int {
			if a.bound != b.bound {
				if a.bound {
					return -1
				}
				return 1
			}
			if a.aliasMatch != b.aliasMatch {
				if a.aliasMatch {
					return -1
				}
				return 1
			}
			if a.rev.Truncated != b.rev.Truncated {
				if a.rev.Truncated {
					return -1
				}
				return 1
			}
			if c := cmp.Compare(len(b.rev.Files), len(a.rev.Files)); c != 0 {
				return c
			}
			return strings.Compare(key(a.root), key(b.root))
		})
		chosen := deduped[0]
		out := resolvedReviewRepo{root: chosen.root, rev: chosen.rev, scope: chosen.scope}
		if len(deduped) > 1 {
			roots := make([]string, len(deduped))
			for i, r := range deduped {
				roots[i] = r.root
			}
			labels := reviewRepoLabels(roots)
			others := labels[1:]
			shownCount := min(len(others), maxReviewOtherRepos)
			out.otherRepos = append([]string(nil), others[:shownCount]...)
			otherDetails := make([]string, 0, shownCount+1)
			for i := 1; i <= shownCount; i++ {
				if deduped[i].rev.Truncated {
					otherDetails = append(otherDetails, fmt.Sprintf("%s（多文件）", labels[i])) // i18n-ignore: the reviewer's prompt, as agents/review.md
				} else {
					otherDetails = append(otherDetails, fmt.Sprintf("%s（%d 个文件）", labels[i], len(deduped[i].rev.Files))) // i18n-ignore: the reviewer's prompt, as agents/review.md
				}
			}
			if extra := len(others) - shownCount; extra > 0 {
				summary := fmt.Sprintf("等另 %d 个仓库", extra) // i18n-ignore: the reviewer's prompt, as agents/review.md
				out.otherRepos = append(out.otherRepos, summary)
				otherDetails = append(otherDetails, summary)
			}
			out.scope = fmt.Sprintf("%s（仓库 %s；同工作区另有 %d 个仓库存在改动：%s，本轮仅独立评审主改动仓库）",
				chosen.scope, labels[0], len(others), strings.Join(otherDetails, "、")) // i18n-ignore: the reviewer's prompt, as agents/review.md
		}
		return out, nil
	}

	if firstErr != nil {
		return resolvedReviewRepo{}, firstErr
	}
	if mainCheckoutFound {
		return resolvedReviewRepo{mainCheckout: true}, nil
	}
	if unverifiedFound {
		return resolvedReviewRepo{unverified: true}, nil
	}
	if occupiedChanged {
		return resolvedReviewRepo{occupied: true}, nil
	}
	if totalGit > 0 {
		return resolvedReviewRepo{noChange: true}, nil
	}
	return resolvedReviewRepo{noRepo: true}, nil
}

func appendOtherReposNote(findings string, otherRepos []string) string {
	if len(otherRepos) == 0 {
		return findings
	}
	shown := otherRepos
	if len(shown) > maxReviewOtherRepos+1 {
		shown = append(slices.Clone(shown[:maxReviewOtherRepos]), fmt.Sprintf("等另 %d 个仓库", len(otherRepos)-maxReviewOtherRepos)) // i18n-ignore: supervisor prompt
	}
	note := fmt.Sprintf("注：同工作区另有其他存在改动的仓库未纳入本轮独立评审：%s", strings.Join(shown, "、")) // i18n-ignore: supervisor prompt
	if utf8.RuneCountInString(note) > maxReviewOtherNoteRunes {
		note = clip(note, maxReviewOtherNoteRunes-1)
	}
	if findings == "" {
		return note
	}
	budget := max(reviewFindingMax-utf8.RuneCountInString(note)-2, 1)
	return clipMiddle(findings, budget) + "\n\n" + note
}
