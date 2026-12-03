package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/prompts"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestConversationReplyQuestion(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"!42 要不要上线，回『上线』我就按顺序做", true},
		{"Would you like me to publish the update?", true},
		{"Shall I proceed?", true},
		{"# Decision\nShall I proceed?", true},
		{"**Decision**\nShall I proceed?", true},
		{"Would you like me to **publish**?", true},
		{"続けましょうか？", true},
		{"> Shall I proceed?", false},
		{"```text\nShall I proceed?\n```", false},
		{"~~~\n要不要上线\n~~~", false},
		{"Example: `Shall I proceed?`", false},
		{"The previous message said “Shall I proceed?”", false},
		{"引用：「要不要上线？」", false},
		{"    Shall I proceed?", false},
		{"难道你要不要上线还不清楚吗？", false},
		{"Wouldn't it be odd to ask shall I proceed?", false},
		{"The update is deployed.", false},
		{"Why would you like me to publish this?", false},
	} {
		t.Run(tc.text, func(t *testing.T) {
			if got := conversationReplyQuestion(tc.text); (got != "") != tc.want {
				t.Fatalf("question=%q, want present=%v", got, tc.want)
			}
		})
	}
}

func conversationReplyRig(t *testing.T, extra ...proto.Item) (*Service, *fakeHub) {
	t.Helper()
	s, f := workService(t)
	c := stopped("lead", "Shall I publish the update?")
	c.Assistant, c.UpdatedAt = true, time.Now().UTC()
	f.sessions["box"] = []proto.Session{c}
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		items := []proto.Item{{Role: "user", Kind: proto.KindText, Text: "Check the update."}}
		items = append(items, extra...)
		items = append(items, proto.Item{Role: "assistant", Kind: proto.KindText, Text: c.LastText})
		return map[string]any{"items": items}, nil
	})
	return s, f
}

func assertNoConversationReplyWork(t *testing.T, s *Service) {
	t.Helper()
	if cards := s.workCards(); len(cards) != 0 {
		t.Fatalf("unexpected cards: %+v", cards)
	}
	if asks := s.pendingQuestions(); len(asks) != 0 {
		t.Fatalf("unexpected questions: %+v", asks)
	}
	snap := s.snapshot(context.Background())
	if len(snap.Interactions) != 0 {
		t.Fatalf("snapshot interactions: %+v", snap.Interactions)
	}
	if report := s.workReport(context.Background()); len(report.Sessions) != 0 {
		t.Fatalf("pending work: %+v", report.Sessions)
	}
}

func TestConversationReplyReminderOnly(t *testing.T) {
	_, f := conversationReplyRig(t)
	st := &workMemStore{}
	s := newServiceOn(t, f, st)
	ctx := context.Background()
	s.conversationReplySettled(ctx, "box", "lead")
	s.conversationReplySettled(ctx, "box", "lead")
	assertNoConversationReplyWork(t, s)
	st.wmu.Lock()
	persisted := len(st.rows)
	st.wmu.Unlock()
	if persisted != 0 {
		t.Fatalf("prose created %d persisted work entries", persisted)
	}
	// A native new message must not erase guidance before the next context is assembled.
	s.UserSpoke(ctx, SessionRef{MachineID: "box", SessionID: "lead"})
	s.TurnStarted(ctx, SessionRef{MachineID: "box", SessionID: "lead"})
	out := s.contextResult(ctx, ContextParams{MachineID: "box", SessionID: "lead"}, "Live snapshot", "", true)
	if !strings.Contains(out.Text, prompts.RenderConversationReplyReminder(string(s.lang(ctx)))) || !strings.Contains(out.Text, "ask_user") {
		t.Fatalf("next live context has no reminder: %s", out.Text)
	}
	assertNoConversationReplyWork(t, s)
	if got := f.pushed(); len(got) != 0 {
		t.Fatalf("prose reminder pushed to user: %v", got)
	}
	if got := f.sentToAgents(); len(got) != 0 {
		t.Fatalf("reminder woke an agent: %v", got)
	}
}

func TestConversationReplyStructuredCardSuppressesReminder(t *testing.T) {
	for _, name := range []string{"ask_user", "task_review"} {
		for _, failed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/failed=%v", name, failed), func(t *testing.T) {
				s, _ := conversationReplyRig(t,
					proto.Item{Kind: "tool_use", ToolName: name, ToolUseID: "call", ToolInput: json.RawMessage(`{"verdict":"needs_user"}`)},
					proto.Item{Kind: "tool_result", ToolUseID: "call", IsError: failed})
				s.conversationReplySettled(context.Background(), "box", "lead")
				assertNoConversationReplyWork(t, s)
				if got := s.conversationReplyReminder("box", "lead", "en"); (got != "") != failed {
					t.Fatalf("reminder=%q failed=%v", got, failed)
				}
			})
		}
	}
}

func TestConversationReplyTurnEnded(t *testing.T) {
	s, _ := conversationReplyRig(t)
	s.TurnEnded(context.Background(), SessionRef{MachineID: "box", SessionID: "lead"})
	waitFor(t, "optional prose reminder", func() bool { return s.conversationReplyReminder("box", "lead", "en") != "" })
	assertNoConversationReplyWork(t, s)
}

func TestConversationReplyHeadingsDoNotRemind(t *testing.T) {
	for _, text := range []string{"# Shall I proceed?", "## 要不要上线", "**根上要不要修**", "__Shall I proceed?__"} {
		t.Run(text, func(t *testing.T) {
			s, f := conversationReplyRig(t)
			f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
				return map[string]any{"items": []proto.Item{{Role: "assistant", Kind: proto.KindText, Text: text}}}, nil
			})
			s.conversationReplySettled(context.Background(), "box", "lead")
			if got := s.conversationReplyReminder("box", "lead", "en"); got != "" {
				t.Fatalf("heading triggered reminder: %s", got)
			}
			assertNoConversationReplyWork(t, s)
		})
	}
}

func TestConversationReplyNextSettledAnswerClearsReminder(t *testing.T) {
	s, f := conversationReplyRig(t)
	ctx := context.Background()
	s.conversationReplySettled(ctx, "box", "lead")
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
		return map[string]any{"items": []proto.Item{{Role: "assistant", Kind: proto.KindText, Text: "The update remains local."}}}, nil
	})
	s.conversationReplySettled(ctx, "box", "lead")
	if got := s.conversationReplyReminder("box", "lead", "en"); got != "" {
		t.Fatalf("obsolete reminder: %s", got)
	}
}

func TestConversationReplyLegacyCardsRetiredAfterUpgrade(t *testing.T) {
	for _, alreadyUp := range []bool{false, true} {
		t.Run(fmt.Sprintf("hub_card=%v", alreadyUp), func(t *testing.T) {
			_, f := conversationReplyRig(t)
			ctx := context.Background()
			st := &workMemStore{}
			now := time.Now().UTC()
			w := proto.WorkState{By: conversationReplyBy, Phase: proto.WorkBlocked, On: proto.WaitUser, TurnAt: now, InteractionID: "legacy-prose", Questions: []proto.Question{{Question: "Shall I proceed?"}}}
			e := db.SessionWork{MachineID: "box", SessionID: "lead", TurnAt: now, UpdatedAt: now, InteractionID: w.InteractionID, Work: w}
			if err := st.PutSessionWork(ctx, e); err != nil {
				t.Fatal(err)
			}
			if alreadyUp {
				f.mu.Lock()
				f.hubCards = []proto.Interaction{workCard("box", stopped("lead", ""), w, e.InteractionID)}
				f.mu.Unlock()
			}
			s := newServiceOn(t, f, st)
			if !s.loadWork(ctx) {
				t.Fatal("load failed")
			}
			assertNoConversationReplyWork(t, s)
			restored := entryOf(t, s, "lead")
			if restored.InteractionID != "" || restored.Work.Phase != "" || restored.WakeAt != nil {
				t.Fatalf("legacy pending state retained: %+v", restored)
			}
			if ix, keep := s.cardBack(s.newWorkView(ctx), e, now); ix != nil || keep {
				t.Fatalf("legacy card can return: %+v %v", ix, keep)
			}
			restarted := newServiceOn(t, f, st)
			if !restarted.loadWork(ctx) {
				t.Fatal("reload failed")
			}
			assertNoConversationReplyWork(t, restarted)
		})
	}
}

func TestConversationReplyExplicitReplacementStillWorks(t *testing.T) {
	s, _ := conversationReplyRig(t)
	ctx := context.Background()
	s.conversationReplySettled(ctx, "box", "lead")
	_, err := s.toolAskUser(ctx, "box", "lead", json.RawMessage(`{"questions":[{"question":"Publish the update?"}],"why_owner":"irreversible","wait":false}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.pendingQuestions()) != 1 {
		t.Fatal("explicit question missing")
	}
	if got := s.conversationReplyReminder("box", "lead", "en"); got != "" {
		t.Fatalf("structured replacement retained reminder: %s", got)
	}
	if len(s.workCards()) != 0 {
		t.Fatal("explicit ask generated inferred work")
	}
}

func TestGoldenConversationReplyReminder(t *testing.T) {
	for _, lang := range []string{"en", "zh-Hans", "ja"} {
		golden(t, "conversation_reply."+lang, prompts.RenderConversationReplyReminder(lang))
	}
}

func TestConversationReplyQuestionRejectsRelaysSummariesAndFragments(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{
			name: "relayed feedback asking another direction to reconfirm",
			text: "- **已转告：** 你的原话原样发给了 Persona 方向，请他们重新确认……还要不要继续。",
		},
		{
			name: "declarative topic summary ending with period",
			text: "自动修复为什么报异常，告警要不要修、要不要把重复的合并成一条。",
		},
		{
			name: "bare markdown list heading without body or options",
			text: "1. **要不要现在就把“清屏 + 新 iOS 包”推下去**：",
		},
		{
			name: "standalone markdown heading",
			text: "## 要不要继续推进",
		},
		{
			name: "standalone bold heading",
			text: "**根上要不要修**",
		},
		{
			name: "self-directed future plan",
			text: "本轮先记录现状，下轮再判断要不要重试。",
		},
		{
			name: "courtesy closer",
			text: "已经处理完成了。如果有其他问题，要不要随时告诉我。",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := conversationReplyQuestion(tc.text); got != "" {
				t.Fatalf("unexpected fallback question %q for non-question text %q", got, tc.text)
			}
		})
	}
}

func TestConversationReplyQuestionKeepsCompleteParagraphAndOptions(t *testing.T) {
	t.Run("numbered heading with body and options keeps full block", func(t *testing.T) {
		reply := strings.Join([]string{
			"整理完当前状态后，有一件事需要你拍板：",
			"",
			"1. **要不要现在就把“清屏 + 新 iOS 包”推下去**：",
			"   - 主干测试已通过，推下去会直接触发新版本分发。",
			"   - 选项 A：现在推；选项 B：明天上午再推。",
		}, "\n")
		got := conversationReplyQuestion(reply)
		if got == "" {
			t.Fatal("expected fallback question for multi-line prompt")
		}
		for _, want := range []string{"清屏 + 新 iOS 包", "主干测试已通过", "选项 A：现在推", "选项 B：明天上午再推"} {
			if !strings.Contains(got, want) {
				t.Fatalf("fallback truncated context, missing %q in %q", want, got)
			}
		}
		if strings.Contains(got, "**") {
			t.Fatalf("expected clean plain text without raw bold markers, got %q", got)
		}
	})

	t.Run("relay notice followed by real question ignores relay and keeps real question block", func(t *testing.T) {
		reply := strings.Join([]string{
			"- **已转告：** 你的原话原样发给了 Persona 方向，请他们重新确认……还要不要继续。",
			"",
			"另外有一个决策需要你确认：",
			"要不要现在就把“清屏 + 新 iOS 包”推下去？",
			"- 现在推：立刻打新包并发布",
			"- 明天再推：先观察主干一晚",
		}, "\n")
		got := conversationReplyQuestion(reply)
		if got == "" {
			t.Fatal("expected fallback question for real question after relay")
		}
		if strings.Contains(got, "已转告") {
			t.Fatalf("fallback mistakenly picked relay line: %q", got)
		}
		for _, want := range []string{"清屏 + 新 iOS 包", "现在推", "明天再推"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
	})

	t.Run("direct question followed by numbered options keeps all options", func(t *testing.T) {
		reply := strings.Join([]string{
			"要不要现在就把“清屏 + 新 iOS 包”推下去？",
			"1. 现在推：立刻构建并分发",
			"2. 明天推：先观察主干一晚",
		}, "\n")
		got := conversationReplyQuestion(reply)
		for _, want := range []string{"清屏 + 新 iOS 包", "1. 现在推", "2. 明天推"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
	})

	t.Run("colon-ended request followed by numbered options keeps full block", func(t *testing.T) {
		reply := strings.Join([]string{
			"目前有两个方案供选择，请你确认：",
			"1. 现在就把“清屏 + 新 iOS 包”推下去",
			"2. 等明天上午窗口再发",
		}, "\n")
		got := conversationReplyQuestion(reply)
		for _, want := range []string{"请你确认", "1. 现在就把", "2. 等明天上午窗口再发"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
	})

	t.Run("direct question with blank line before option list keeps options", func(t *testing.T) {
		reply := strings.Join([]string{
			"要不要现在就把“清屏 + 新 iOS 包”推下去？",
			"",
			"- 现在推：立刻构建并分发",
			"- 明天推：先观察主干一晚",
		}, "\n")
		got := conversationReplyQuestion(reply)
		for _, want := range []string{"清屏 + 新 iOS 包", "现在推", "明天推"} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in %q", want, got)
			}
		}
	})
}

func TestConversationReplyFormalCardInTurnSuppressesReminder(t *testing.T) {
	cases := []struct {
		name  string
		items []proto.Item
	}{
		{
			name: "single underscore MCP ask_user",
			items: []proto.Item{
				{Kind: proto.KindToolUse, ToolName: "mcp_persona_ask_user", ToolUseID: "call1"},
				{Kind: proto.KindToolResult, ToolUseID: "call1", IsError: false},
			},
		},
		{
			name: "scoped single underscore MCP task_review needs_user",
			items: []proto.Item{
				{Kind: proto.KindToolUse, ToolName: "mcp_persona_0c671287_task_review", ToolUseID: "call2", ToolInput: json.RawMessage(`{"verdict":"needs_user"}`)},
				{Kind: proto.KindToolResult, ToolUseID: "call2", IsError: false},
			},
		},
		{
			name: "native AskUserQuestion",
			items: []proto.Item{
				{Kind: proto.KindToolUse, ToolName: "AskUserQuestion", ToolUseID: "call3"},
				{Kind: proto.KindToolResult, ToolUseID: "call3", IsError: false},
			},
		},
		{
			name: "clipped task_review needs_user input",
			items: []proto.Item{
				{Kind: proto.KindToolUse, ToolName: "mcp__persona__task_review", ToolUseID: "call4", ToolInput: json.RawMessage(`{"_clipped":true,"preview":"{\"verdict\":\"needs_user\",\"reason\":\"long..."}`)},
				{Kind: proto.KindToolResult, ToolUseID: "call4", IsError: false},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := conversationReplyRig(t, tc.items...)
			s.conversationReplySettled(context.Background(), "box", "lead")
			if got := s.conversationReplyReminder("box", "lead", "en"); got != "" {
				t.Fatalf("formal tool left a prose reminder: %s", got)
			}
			if cards := s.workCards(); len(cards) != 0 {
				t.Fatalf("formal card %s did not suppress fallback: %+v", tc.name, cards)
			}
		})
	}

	t.Run("manager-recorded ask_user suppresses same-turn prose restatement even without tool items", func(t *testing.T) {
		s, f := conversationReplyRig(t)
		ctx := context.Background()
		_, err := s.toolAskUser(ctx, "box", "lead", json.RawMessage(`{"questions":[{"question":"Push now?"}],"why_owner":"irreversible","wait":false}`))
		if err != nil {
			t.Fatal(err)
		}
		// Simulate the card already being answered/cleared before settle, while the turn's prose restates the question.
		s.questions.mu.Lock()
		clear(s.questions.m)
		s.questions.mu.Unlock()
		f.mu.Lock()
		f.sessions["box"][0].PendingInteractions = 0
		f.mu.Unlock()

		s.conversationReplySettled(ctx, "box", "lead")
		if cards := s.workCards(); len(cards) != 0 {
			t.Fatalf("same-turn ask_user did not suppress fallback: %+v", cards)
		}

		if got := s.conversationReplyReminder("box", "lead", "en"); got != "" {
			t.Fatalf("same-turn formal ask left a reminder: %s", got)
		}
		// A later prose-only turn can receive guidance, but never a fallback card.
		s.UserSpoke(ctx, SessionRef{MachineID: "box", SessionID: "lead"})
		f.mu.Lock()
		f.sessions["box"][0].UpdatedAt = time.Now().UTC().Add(time.Minute)
		f.mu.Unlock()
		s.conversationReplySettled(ctx, "box", "lead")
		if got := s.conversationReplyReminder("box", "lead", "en"); got == "" {
			t.Fatal("later prose-only turn lost optional guidance")
		}
		if cards := s.workCards(); len(cards) != 0 {
			t.Fatalf("later turn created fallback: %+v", cards)
		}
	})

	t.Run("manager-recorded task_review needs_user suppresses same-turn prose restatement", func(t *testing.T) {
		s, f, todo := newSupervisedService(t)
		waitsForReview(t, s, f, todo.ID, "Two options: ship now or tomorrow.")
		ctx := context.Background()
		c := stopped("conv1", "Should we ship the build now?")
		c.Assistant, c.UpdatedAt = true, time.Now().UTC()
		f.mu.Lock()
		replaced := false
		for i := range f.sessions["server"] {
			if f.sessions["server"][i].SessionID == "conv1" {
				f.sessions["server"][i] = c
				replaced = true
				break
			}
		}
		if !replaced {
			f.sessions["server"] = append(f.sessions["server"], c)
		}
		f.mu.Unlock()
		f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) {
			return map[string]any{"items": []proto.Item{
				{Role: "user", Kind: proto.KindText, Text: "Review the task."},
				{Role: "assistant", Kind: proto.KindText, Text: "要不要现在就把“清屏 + 新 iOS 包”推下去？"},
			}}, nil
		})
		if _, err := reviewErr(s, todo.ID, rolloutDecision()); err != nil {
			t.Fatalf("task_review needs_user failed: %v", err)
		}
		s.conversationReplySettled(ctx, "server", "conv1")
		if cards := s.workCards(); len(cards) != 0 {
			t.Fatalf("same-turn task_review needs_user did not suppress fallback: %+v", cards)
		}
		// Repeated settle on the same turn stays suppressed.
		s.conversationReplySettled(ctx, "server", "conv1")
		if cards := s.workCards(); len(cards) != 0 {
			t.Fatalf("repeated settle on same turn produced fallback: %+v", cards)
		}
		if got := s.conversationReplyReminder("server", "conv1", "en"); got != "" {
			t.Fatalf("formal task review left a reminder: %s", got)
		}
		// A later turn without UserSpoke/TurnStarted retires the earlier marker and can receive guidance.
		f.mu.Lock()
		for i := range f.sessions["server"] {
			if f.sessions["server"][i].SessionID == "conv1" {
				f.sessions["server"][i].UpdatedAt = c.UpdatedAt.Add(time.Minute)
			}
		}
		f.mu.Unlock()
		s.conversationReplySettled(ctx, "server", "conv1")
		if got := s.conversationReplyReminder("server", "conv1", "en"); got == "" {
			t.Fatal("prior formal ask suppressed a later turn reminder")
		}
		if cards := s.workCards(); len(cards) != 0 {
			t.Fatalf("later turn created fallback: %+v", cards)
		}
	})
}
