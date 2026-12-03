package assistant

import (
	"context"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

// A task Persona starts carries the fewer-turns rule (work_efficiently.go) in the user's language while
// assistant.work_efficiently is unset or on, and starts without it once the owner turns it off.
func TestWorkEfficientlyRuleFollowsTheSwitch(t *testing.T) {
	for _, tc := range []struct {
		locale, want string
	}{
		{"zh-Hans", "放在同一轮里一起发"},
		{"en", "make them together in one turn rather than one per turn"},
		{"ja", "同じターンでまとめて実行してください"},
	} {
		t.Run(tc.locale, func(t *testing.T) {
			start := func(s *Service, f *fakeHub) string {
				t.Helper()
				before := len(startsOf(f))
				todo := Todo{ID: "todo_" + tc.locale, Title: "Fix the build"}
				putTodo(s, todo)
				last := proto.Session{MachineID: "box", SessionID: "old", Cwd: "/code", Launcher: "claude", Agent: "claude"}
				if _, err := s.startTaskSuccessor(context.Background(), todo, last, "Continue"); err != nil {
					t.Fatalf("startTaskSuccessor: %v", err)
				}
				starts := startsOf(f)
				if len(starts) != before+1 {
					t.Fatalf("got %d starts, want %d", len(starts), before+1)
				}
				prompt, _ := starts[len(starts)-1]["prompt"].(string)
				instructions, _ := starts[len(starts)-1]["task_instructions"].(string)
				return prompt + "\n\n" + instructions
			}
			f := newFakeHub().withMachine()
			f.sessions["box"] = nil
			f.hello.Locale = tc.locale
			s := newStorelessService(t, f)
			if !s.workEfficiently(context.Background()) || !s.view(context.Background(), false).WorkEfficiently {
				t.Fatal("work_efficiently is not on by default")
			}
			if got := start(s, f); !strings.Contains(got, tc.want) {
				t.Fatalf("default start lacks the rule %q:\n%s", tc.want, got)
			}
			setSettings(t, s, func(v *Settings) { v.WorkEfficiently = new(false) })
			if s.workEfficiently(context.Background()) || s.view(context.Background(), false).WorkEfficiently {
				t.Fatal("work_efficiently stayed on after it was turned off")
			}
			if got := start(s, f); strings.Contains(got, tc.want) {
				t.Fatalf("start with the switch off still carries the rule:\n%s", got)
			}
		})
	}
}

// A task_plan start carries the rule with its other framework rules while the switch is on, and not once it is off.
func TestWorkEfficientlyRuleOnTaskPlan(t *testing.T) {
	const marker = "make them together in one turn rather than one per turn"
	s, f, _ := taskHandoffTestFixture(t, "codex")
	f.hello.Locale = "en"
	if prompt := taskHandoffTestStart(t, s, f, "task_plan"); !strings.Contains(prompt, marker) {
		t.Fatalf("task_plan start lacks the rule:\n%s", prompt)
	}
	s, f, _ = taskHandoffTestFixture(t, "codex")
	f.hello.Locale = "en"
	setSettings(t, s, func(v *Settings) { v.WorkEfficiently = new(false) })
	if prompt := taskHandoffTestStart(t, s, f, "task_plan"); strings.Contains(prompt, marker) {
		t.Fatalf("task_plan start with the switch off still carries the rule:\n%s", prompt)
	}
}
