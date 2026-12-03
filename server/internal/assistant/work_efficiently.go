package assistant

import "context"

// The work-efficiently rule (agents/task_efficiency): every task Persona starts is asked to spend fewer turns. An Agent
// that makes one tool call per turn resends the whole conversation and reasons again for every call, so the same task
// costs several times the tokens it needs. Claude Code's and Codex's own instructions already ask for independent calls
// in one turn; other runtimes' may not, or may stop asking in a release without saying so, so Persona carries the rule
// with the task's framework rules (task_instructions where the node keeps them, else after the prompt) and does not
// depend on the runtime's. The rule also says that saving turns never means skipping a check.
//
// assistant.work_efficiently switches it, on by default: it adds a few hundred bytes to each start and never a model
// call. Off, tasks start without it. Like the other framework rules, it goes only with a new start: a resumed or
// continued Agent keeps what it started with.

// workEfficiently is assistant.work_efficiently in effect: on unless the owner turned it off.
func (s *Service) workEfficiently(ctx context.Context) bool {
	return quietOn(s.settings(ctx).WorkEfficiently)
}
