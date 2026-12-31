package main

import (
	"math"
	"testing"
	"time"
)

func fp(v float64) *float64 { return &v }

func at(d time.Duration) *time.Time {
	t := testStart.Add(d)
	return &t
}

const day = 24 * time.Hour

// weekAccount is an account with a five-hour and a weekly window, read at testStart+read.
func weekAccount(id string, short, week float64, shortResets, weekResets, read time.Duration) GenericGatewayAccount {
	return GenericGatewayAccount{Source: "relay", AccountID: id, Provider: "claude", Status: "active", CheckedAt: at(read), Windows: []GenericGatewayWindow{
		{Kind: "five_hour", UsedRatio: fp(short), ResetsAt: at(shortResets)},
		{Kind: "weekly", UsedRatio: fp(week), ResetsAt: at(weekResets)},
	}}
}

func snapshotOf(accounts ...GenericGatewayAccount) QuotaSnapshot {
	return ReadQuota(GenericGatewayAccounts{Sources: []GenericGatewaySource{{ID: "relay"}}, Accounts: accounts}, testStart)
}

func TestWindowLength(t *testing.T) {
	for kind, want := range map[string]struct {
		length time.Duration
		model  string
	}{
		"five_hour": {5 * time.Hour, ""}, "5h": {5 * time.Hour, ""}, "seven_day": {7 * day, ""}, "weekly": {7 * day, ""}, "7d": {7 * day, ""},
		"weekly_fable": {7 * day, "fable"}, "seven_day_opus": {7 * day, "opus"}, "monthly": {30 * day, ""}, "daily": {day, ""}, "300m": {5 * time.Hour, ""}, "1w": {7 * day, ""},
	} {
		if got, model, ok := windowLength(kind); !ok || got != want.length || model != want.model {
			t.Errorf("windowLength(%q) = %v %q %v, want %v %q", kind, got, model, ok, want.length, want.model)
		}
	}
	for _, kind := range []string{"", "credits", "extra_usage", "opus"} {
		if got, _, ok := windowLength(kind); ok {
			t.Errorf("windowLength(%q) = %v, want no time window", kind, got)
		}
	}
}

func TestBoostRule(t *testing.T) {
	// One full short window takes a tenth of the week; the line ends at 90%, and 10% has to be left over.
	policy := BoostPolicy{Line: 0.9, Margin: 0.1, Cost: 0.1}
	learn := BoostPolicy{Line: 0.9, Margin: 0.1}
	off := false
	cases := []struct {
		name  string
		snap  QuotaSnapshot
		p     BoostPolicy
		agent string
		code  string
	}{
		// 20 hours to the reset, 2 of them in a short window that is 20% used: 0.8 + ceil(18/5) = 4.8 windows.
		{"left over and below the line", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0)), policy, AgentClaude, BoostOpen},
		{"the owner could still use it all", snapshotOf(weekAccount("a", 0.2, 0.45, 2*time.Hour, 20*time.Hour, 0)), policy, AgentClaude, BoostNothingLeft},
		{"early in the week nothing is sure to be left", snapshotOf(weekAccount("a", 0, 0.01, 5*time.Hour, 6*day, 0)), policy, AgentClaude, BoostNothingLeft},
		// A short window that takes almost nothing leaves plenty, but the owner is ahead of the line.
		{"above the line", snapshotOf(weekAccount("a", 0.2, 0.5, 2*time.Hour, 4*day, 0)), BoostPolicy{Line: 0.9, Margin: 0.1, Cost: 0.01}, AgentClaude, BoostAboveLine},
		{"no price of a short window yet", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0)), learn, AgentClaude, BoostLearning},
		{"the current short window is busy", snapshotOf(weekAccount("a", 0.65, 0.3, 2*time.Hour, 20*time.Hour, 0)), policy, AgentClaude, BoostShortBusy},
		{"read too long ago", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, -7*time.Hour)), policy, AgentClaude, BoostStale},
		{"the week started over since", snapshotOf(weekAccount("a", 0.2, 0.3, -2*time.Hour, -time.Hour, -3*time.Hour)), policy, AgentClaude, BoostStale},
		{"another engine's account", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0)), policy, AgentCodex, BoostNoQuota},
		{"no account", snapshotOf(), policy, AgentClaude, BoostNoQuota},
		{"nothing read yet", QuotaSnapshot{}, policy, AgentClaude, boostCodeUnread},
		{"one of two accounts has nothing to spare", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0), weekAccount("b", 0.2, 0.7, 2*time.Hour, 20*time.Hour, 0)), policy, AgentClaude, BoostNothingLeft},
		{"a source that failed", ReadQuota(GenericGatewayAccounts{Sources: []GenericGatewaySource{{ID: "relay"}, {ID: "other", Error: "pending"}},
			Accounts: []GenericGatewayAccount{weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0)}}, testStart), policy, AgentClaude, BoostTrouble},
		{"an account that takes no work is left out", snapshotOf(weekAccount("a", 0.2, 0.3, 2*time.Hour, 20*time.Hour, 0),
			GenericGatewayAccount{Source: "relay", AccountID: "b", Provider: "claude", Status: "active", Schedulable: &off, Stale: true}), policy, AgentClaude, BoostOpen},
		{"only a short window", snapshotOf(GenericGatewayAccount{Provider: "claude", CheckedAt: at(0), Windows: []GenericGatewayWindow{{Kind: "5h", UsedRatio: fp(0), ResetsAt: at(time.Hour)}}}), policy, AgentClaude, BoostNoLong},
		{"a week without a number", snapshotOf(GenericGatewayAccount{Provider: "claude", CheckedAt: at(0), Windows: []GenericGatewayWindow{{Kind: "weekly", ResetsAt: at(20 * time.Hour)}}}), policy, AgentClaude, BoostUnreadable},
		{"no short window, days to go", snapshotOf(GenericGatewayAccount{Provider: "claude", CheckedAt: at(0), Windows: []GenericGatewayWindow{{Kind: "weekly", UsedRatio: fp(0.1), ResetsAt: at(3 * day)}}}), policy, AgentClaude, BoostTooEarly},
		{"no short window, the last day", snapshotOf(GenericGatewayAccount{Provider: "claude", CheckedAt: at(0), Windows: []GenericGatewayWindow{{Kind: "weekly", UsedRatio: fp(0.4), ResetsAt: at(20 * time.Hour)}}}), policy, AgentClaude, BoostOpen},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := EvaluateBoost(c.snap, CostBook{}, c.p, c.agent, "", testStart)
			if v.Code != c.code || v.Open != (c.code == BoostOpen) {
				t.Fatalf("got %+v, want %s", v, c.code)
			}
		})
	}
}

func TestBoostRuleCountsFromTheReading(t *testing.T) {
	p := BoostPolicy{Line: 0.9, Margin: 0.1, Cost: 0.1}
	acc := weekAccount("a", 0.5, 0.3, 3*time.Hour, 23*time.Hour, 0)
	v := EvaluateBoost(snapshotOf(acc), CostBook{}, p, AgentClaude, "", testStart)
	// Half of this one, then 20 hours hold four.
	if w := v.Windows[0]; math.Abs(w.Windows-4.5) > 1e-9 || math.Abs(w.Worst-0.75) > 1e-9 {
		t.Fatalf("windows %v worst %v", w.Windows, w.Worst)
	}
	// Five hours later nothing was read again: the owner may have used all of it meanwhile, so no less is counted.
	later := EvaluateBoost(snapshotOf(acc), CostBook{}, p, AgentClaude, "", testStart.Add(5*time.Hour))
	if later.Windows[0].Worst != v.Windows[0].Worst {
		t.Fatalf("worst case moved from %v to %v without a reading", v.Windows[0].Worst, later.Windows[0].Worst)
	}
}

func TestBoostYieldsWhenTheShortWindowIsNearlyFull(t *testing.T) {
	p := BoostPolicy{Line: 0.9, Margin: 0.1, Cost: 0.1}
	for used, want := range map[float64]bool{0.7: false, 0.9: true} {
		if v := EvaluateBoost(snapshotOf(weekAccount("a", used, 0.1, 2*time.Hour, 20*time.Hour, 0)), CostBook{}, p, AgentClaude, "", testStart); v.Yield != want || v.Open {
			t.Errorf("at %v: yield %v open %v", used, v.Yield, v.Open)
		}
	}
}

func TestCostIsLearnedFromHowBothWindowsMove(t *testing.T) {
	book := CostBook{}
	step := func(i int, short, week float64) {
		acc := weekAccount("a", short, week, 4*time.Hour, 3*day, time.Duration(i)*10*time.Minute)
		book.Learn(snapshotOf(acc))
	}
	step(0, 0.10, 0.20)
	step(1, 0.30, 0.22)
	r := snapshotOf(weekAccount("a", 0, 0, 4*time.Hour, 3*day, 0)).Readings[0]
	if _, ok := book.costOf(r, r.Windows[1], 0); ok {
		t.Fatal("a fifth of a window is not enough to go by")
	}
	step(2, 0.60, 0.25)
	got, ok := book.costOf(r, r.Windows[1], 0)
	if !ok || math.Abs(got-0.12) > 1e-9 { // 5 points of the week, and one for rounding, over half a window
		t.Fatalf("cost %v %v, want 0.12", got, ok)
	}
	// The same reading again, and a short window that started over, teach nothing.
	step(2, 0.60, 0.25)
	next := weekAccount("a", 0.05, 0.25, 9*time.Hour, 3*day, 5*time.Hour)
	book.Learn(snapshotOf(next))
	if again, _ := book.costOf(r, r.Windows[1], 0); again != got {
		t.Fatalf("cost moved to %v", again)
	}
	if own, _ := book.costOf(r, r.Windows[1], 0.3); own != 0.3 {
		t.Fatalf("the owner's number gave way to %v", own)
	}
}

func TestSamplesKeepOneWindowAndOneAnHour(t *testing.T) {
	var list []UsageSample
	reset := testStart.Add(3 * day)
	for i := range 13 { // two hours, every ten minutes
		list = addSample(list, UsageSample{At: testStart.Add(time.Duration(i) * 10 * time.Minute), Used: float64(i) / 100, ResetsAt: reset})
	}
	if len(list) != 3 || list[2].Used != 0.12 || list[1].Used != 0.11 {
		t.Fatalf("samples: %+v", list)
	}
	list = addSample(list, UsageSample{At: reset.Add(time.Hour), Used: 0.01, ResetsAt: reset.Add(7 * day)})
	if len(list) != 1 {
		t.Fatalf("the last week is still there: %+v", list)
	}
}
