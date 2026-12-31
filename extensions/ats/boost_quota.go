package main

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Boost runs long-term work only on quota that would otherwise be left over. This file holds the rule, as pure
// functions over what the hub's `usage.gateway_accounts` last read. Two things must both hold for every long window
// (a day or longer, usually the weekly one) of every account the work could run on:
//
//	left over whatever happens   even if the owner used every short window up to the long window's reset in full,
//	                             the long window would still not be used up
//	below the line               the long window is used less than the target line for the time that has passed
//
// The first is about the end of the window: quota that nobody can use any more is lost at the reset. The second
// keeps an early lucky week from being spent on Boost while the owner is ahead of their own pace.
//
// The rule fails closed: no accounts, a source that could not be read, numbers that are too old, a window without
// numbers or a cost that is not known yet all mean "do not start".

const (
	// boostLongWindow separates the windows that cap a burst (five hours) from the ones that cap the week.
	boostLongWindow = 24 * time.Hour
	// boostMaxAge is how old a reading may be. The numbers of an account nobody uses are not refreshed by the
	// gateway, so an hour-old reading is ordinary; the rule counts the worst case from the reading, not from now.
	boostMaxAge = 6 * time.Hour
	// boostTail is when Boost may start on a plan with no short window: nothing caps the owner's own use there, so
	// only the last day says anything about what will be left.
	boostTail = 24 * time.Hour
	// boostShortCeiling is how full the current short window may be for a round to start, and boostShortYield when a
	// running round gives way to the owner.
	boostShortCeiling = 0.60
	boostShortYield   = 0.90
	// boostCostKnown is how much short-window use must have been watched before the cost learned from it counts.
	boostCostKnown = 0.30
	// resetSlack is how far two readings of one window's reset may differ and still be the same window.
	resetSlack = 10 * time.Minute
)

// QuotaWindow is one time window of an account, with its length worked out from its kind.
type QuotaWindow struct {
	Kind     string        `json:"kind"`
	Model    string        `json:"model,omitempty"` // the model it is for; "" is the whole account
	Length   time.Duration `json:"length"`
	Used     float64       `json:"used"`
	Known    bool          `json:"known"` // false: the gateway gave no number
	ResetsAt time.Time     `json:"resets_at"`
}

// QuotaReading is what was last read of one account that can take work now.
type QuotaReading struct {
	Key       string        `json:"key"` // source/account: an opaque id, never shown
	Provider  string        `json:"provider"`
	Stale     bool          `json:"stale,omitempty"`
	CheckedAt time.Time     `json:"checked_at"`
	Windows   []QuotaWindow `json:"windows"`
}

// QuotaSnapshot is every usable account of the last answer. Trouble is set when a source could not be read: there may
// then be accounts nobody knows of.
type QuotaSnapshot struct {
	Readings []QuotaReading `json:"readings,omitempty"`
	Trouble  bool           `json:"trouble,omitempty"`
	At       time.Time      `json:"at"`
}

// ReadQuota keeps, of a gateway answer, the accounts work can run on now and their time windows.
func ReadQuota(ga GenericGatewayAccounts, now time.Time) QuotaSnapshot {
	snap := QuotaSnapshot{At: now.UTC()}
	for _, s := range ga.Sources {
		if strings.TrimSpace(s.Error) != "" {
			snap.Trouble = true
		}
	}
	for _, acc := range ga.Accounts {
		status := strings.ToLower(strings.TrimSpace(acc.Status))
		if (acc.Schedulable != nil && !*acc.Schedulable) || !slices.Contains([]string{"", "active", "ok", "healthy"}, status) ||
			(acc.CooldownUntil != nil && acc.CooldownUntil.After(now)) {
			continue
		}
		r := QuotaReading{Key: acc.Source + "/" + acc.AccountID, Provider: strings.ToLower(strings.TrimSpace(acc.Provider)), Stale: acc.Stale}
		if acc.CheckedAt != nil {
			r.CheckedAt = acc.CheckedAt.UTC()
		}
		for _, w := range acc.Windows {
			length, model, ok := windowLength(w.Kind)
			if !ok {
				continue // credits and the like: not a time window
			}
			out := QuotaWindow{Kind: w.Kind, Model: cmpOr(strings.TrimSpace(w.ScopedModel), model), Length: length}
			if w.ResetsAt != nil {
				out.ResetsAt = w.ResetsAt.UTC()
			}
			if w.Exhausted || w.UsedRatio != nil || (w.Limit != nil && *w.Limit > 0 && (w.Remaining != nil || w.Used != nil)) {
				out.Known, out.Used = true, 1-windowRemainingPct(w)/100
			}
			r.Windows = append(r.Windows, out)
		}
		snap.Readings = append(snap.Readings, r)
	}
	return snap
}

var windowLengthPattern = regexp.MustCompile(`^(\d{1,4})(m|h|d|w)$`)

// windowLength reads a window's length out of the kind a gateway gives it: "five_hour" and "5h", "weekly", "monthly",
// "weekly_fable". The words left over name the model the window is for. ok is false for what is not a time window.
func windowLength(kind string) (length time.Duration, rest string, ok bool) {
	words := strings.FieldsFunc(strings.ToLower(kind), func(r rune) bool { return strings.ContainsRune("_- .:", r) })
	var left []string
	for i := 0; i < len(words); i++ {
		n := time.Duration(0)
		switch w := words[i]; {
		case length != 0:
		case (w == "five" || w == "seven") && i+1 < len(words) && strings.HasPrefix(words[i+1], map[string]string{"five": "hour", "seven": "day"}[w]):
			n = map[string]time.Duration{"five": 5 * time.Hour, "seven": 7 * 24 * time.Hour}[w]
			i++
		case w == "hourly" || w == "hour":
			n = time.Hour
		case w == "daily" || w == "day":
			n = 24 * time.Hour
		case w == "weekly" || w == "week":
			n = 7 * 24 * time.Hour
		case w == "monthly" || w == "month":
			n = 30 * 24 * time.Hour
		default:
			if m := windowLengthPattern.FindStringSubmatch(w); m != nil {
				count, _ := strconv.Atoi(m[1])
				n = time.Duration(count) * map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
			}
		}
		if n > 0 {
			length = n
			continue
		}
		if i < len(words) {
			left = append(left, words[i])
		}
	}
	return length, strings.Join(left, "_"), length > 0
}

// shortWindow is the account's shortest window under a day, or nil on a plan without one.
func (r QuotaReading) shortWindow() *QuotaWindow {
	var out *QuotaWindow
	for i, w := range r.Windows {
		if w.Model == "" && w.Length < boostLongWindow && (out == nil || w.Length < out.Length) {
			out = &r.Windows[i]
		}
	}
	return out
}

// longWindows are the windows of a day or longer that work with model counts against. With no model known, a window
// of any one model may apply.
func (r QuotaReading) longWindows(model string) []QuotaWindow {
	model = strings.ToLower(strings.TrimSpace(model))
	var out []QuotaWindow
	for _, w := range r.Windows {
		if w.Length < boostLongWindow {
			continue
		}
		scope := strings.ToLower(w.Model)
		if scope == "" || model == "" || strings.Contains(model, scope) || strings.Contains(scope, model) ||
			classifyModelTier(scope) == classifyModelTier(model) {
			out = append(out, w)
		}
	}
	return out
}

// WindowCost is what one short window used in full takes of a long window, learned from readings: the gateway gives
// the two percentages and never how they relate. It adds up how much both moved between readings of the same windows.
type WindowCost struct {
	Short       float64   `json:"short"`
	Long        float64   `json:"long"`
	Samples     int       `json:"samples"`
	LastShort   float64   `json:"last_short"`
	LastLong    float64   `json:"last_long"`
	ShortResets time.Time `json:"short_resets"`
	LongResets  time.Time `json:"long_resets"`
	At          time.Time `json:"at"`
}

func sameReset(a, b time.Time) bool { return a.Sub(b).Abs() <= resetSlack }

func (c *WindowCost) learn(short, long QuotaWindow, at time.Time) {
	if !short.Known || !long.Known || !at.After(c.At) {
		return
	}
	ds, dl := short.Used-c.LastShort, long.Used-c.LastLong
	if !c.At.IsZero() && sameReset(short.ResetsAt, c.ShortResets) && sameReset(long.ResetsAt, c.LongResets) && ds > 0 && dl >= 0 {
		c.Short, c.Long, c.Samples = c.Short+ds, c.Long+dl, c.Samples+1
		if c.Short > 4 { // about four full windows: let what plans and models cost now outweigh what they did
			c.Short, c.Long = c.Short/2, c.Long/2
		}
	}
	c.LastShort, c.LastLong, c.ShortResets, c.LongResets, c.At = short.Used, long.Used, short.ResetsAt, long.ResetsAt, at
}

// rate is the share of the long window one full short window takes. Gateways round to whole percents, so one point is
// added: the cost is taken too high rather than too low.
func (c *WindowCost) rate() (float64, bool) {
	if c == nil || c.Short < boostCostKnown {
		return 0, false
	}
	return (c.Long + 0.01) / c.Short, true
}

// CostBook is the learned costs by account and long window.
type CostBook map[string]*WindowCost

func costKey(r QuotaReading, w QuotaWindow) string { return r.Key + "|" + w.Kind + "|" + w.Model }

// Learn takes one more snapshot into the book.
func (b CostBook) Learn(snap QuotaSnapshot) {
	for _, r := range snap.Readings {
		short := r.shortWindow()
		if short == nil || r.Stale || r.CheckedAt.IsZero() {
			continue
		}
		for _, w := range r.Windows {
			if w.Length < boostLongWindow {
				continue
			}
			key := costKey(r, w)
			if b[key] == nil {
				b[key] = &WindowCost{}
			}
			b[key].learn(*short, w, r.CheckedAt)
		}
	}
}

// costOf is the cost to count for a long window. A window of one model moves less than the account's short window when
// other models are used too, so its own ratio can be too low: the higher of the two is taken.
func (b CostBook) costOf(r QuotaReading, w QuotaWindow, fallback float64) (float64, bool) {
	rate, ok := b[costKey(r, w)].rate()
	if w.Model != "" {
		for _, acc := range r.Windows {
			if acc.Model == "" && acc.Length == w.Length {
				if v, known := b[costKey(r, acc)].rate(); known && (!ok || v > rate) {
					rate, ok = v, true
				}
			}
		}
	}
	if fallback > 0 { // the owner's own number wins over what was learned
		return fallback, true
	}
	return rate, ok
}

// BoostPolicy is the owner's numbers for the rule, as shares.
type BoostPolicy struct {
	Line   float64 // the target use of a long window at its reset
	Margin float64 // what must be left over beyond the worst case
	Cost   float64 // what a full short window takes of the long one; 0 learns it
}

// Why Boost may or may not start.
const (
	BoostOpen        = "open"
	BoostNoQuota     = "no_quota"     // no account of this engine is read
	BoostTrouble     = "source_error" // a source could not be read
	BoostStale       = "stale"        // the numbers are too old, or a window started over since
	BoostUnreadable  = "unreadable"   // a window without a number or a reset time
	BoostNoLong      = "no_long"      // no window of a day or longer
	BoostLearning    = "learning"     // the cost of a short window is not known yet
	BoostAboveLine   = "above_line"   // used as much as the line, or more
	BoostNothingLeft = "nothing_left" // the owner could still use it all
	BoostTooEarly    = "too_early"    // no short window, and the reset is over a day away
	BoostShortBusy   = "short_busy"   // the current short window is over the ceiling
	boostCodeUnread  = "not_read_yet" // nothing was read since the program started
)

// BoostWindow is the rule's arithmetic for one long window, for the page and the API.
type BoostWindow struct {
	Account   int       `json:"account"` // 1, 2…: accounts are numbered, never named
	Kind      string    `json:"kind"`
	Model     string    `json:"model,omitempty"`
	Used      float64   `json:"used"`
	Line      float64   `json:"line"`
	Worst     float64   `json:"worst"` // use at the reset if every short window were used in full; may be over 1
	Cost      float64   `json:"cost,omitempty"`
	CostKnown bool      `json:"cost_known"`
	Windows   float64   `json:"windows"` // short windows left, the current one by its unused part
	StartsAt  time.Time `json:"starts_at"`
	ResetsAt  time.Time `json:"resets_at"`
	Code      string    `json:"code"`
	key       string
}

// BoostVerdict is whether a round may start now, and whether a running one has to give way.
type BoostVerdict struct {
	Open      bool          `json:"open"`
	Code      string        `json:"code"`
	Yield     bool          `json:"yield,omitempty"`
	ShortBusy bool          `json:"short_busy,omitempty"`
	CheckedAt time.Time     `json:"checked_at"` // the oldest reading the verdict rests on
	Windows   []BoostWindow `json:"windows,omitempty"`
}

// providerOf is the gateway's provider for an engine.
func providerOf(agentType string) string {
	if agentType == "agy" {
		return "antigravity"
	}
	return effectiveAgentType(agentType)
}

// EvaluateBoost applies the rule for work of agentType with model. A gateway picks the account itself, so every
// usable account has to pass; the first that does not gives the code.
func EvaluateBoost(snap QuotaSnapshot, costs CostBook, p BoostPolicy, agentType, model string, now time.Time) BoostVerdict {
	v := BoostVerdict{}
	fail := func(code string) {
		if v.Code == "" {
			v.Code = code
		}
	}
	if snap.At.IsZero() {
		return BoostVerdict{Code: boostCodeUnread}
	}
	if snap.Trouble {
		fail(BoostTrouble)
	}
	n := 0
	for _, r := range snap.Readings {
		if r.Provider != providerOf(agentType) {
			continue
		}
		n++
		if v.CheckedAt.IsZero() || r.CheckedAt.Before(v.CheckedAt) {
			v.CheckedAt = r.CheckedAt
		}
		if r.Stale || r.CheckedAt.IsZero() || now.Sub(r.CheckedAt) > boostMaxAge {
			fail(BoostStale)
		}
		short := r.shortWindow()
		if short != nil && short.ResetsAt.After(now) && short.Known {
			if short.Used >= boostShortYield {
				v.Yield = true
			}
			if short.Used >= boostShortCeiling {
				v.ShortBusy = true
				fail(BoostShortBusy)
			}
		}
		longs := r.longWindows(model)
		if len(longs) == 0 {
			fail(BoostNoLong)
		}
		for _, w := range longs {
			bw := evaluateWindow(r, short, w, costs, p, now)
			bw.Account = n
			if bw.Code != BoostOpen {
				fail(bw.Code)
			}
			v.Windows = append(v.Windows, bw)
		}
	}
	if n == 0 {
		fail(BoostNoQuota)
	}
	if v.Code == "" {
		v.Code, v.Open = BoostOpen, true
	}
	return v
}

// evaluateWindow is the rule for one long window, counted from the moment it was read: whatever happened since is part
// of the worst case.
func evaluateWindow(r QuotaReading, short *QuotaWindow, w QuotaWindow, costs CostBook, p BoostPolicy, now time.Time) BoostWindow {
	out := BoostWindow{Kind: w.Kind, Model: w.Model, Used: w.Used, ResetsAt: w.ResetsAt, StartsAt: w.ResetsAt.Add(-w.Length), Code: BoostOpen, key: costKey(r, w)}
	if !w.Known || w.ResetsAt.IsZero() || (short != nil && !short.Known) {
		out.Code = BoostUnreadable
		return out
	}
	if !w.ResetsAt.After(now) {
		out.Code = BoostStale
		return out
	}
	left := w.ResetsAt.Sub(r.CheckedAt)
	elapsed := clampRatio(1 - left.Seconds()/w.Length.Seconds())
	out.Line = p.Line * elapsed

	if short == nil {
		out.Worst = w.Used
		if elapsed > 0 {
			out.Worst = w.Used / elapsed // at the pace so far
		}
		switch {
		case w.ResetsAt.Sub(now) > boostTail:
			out.Code = BoostTooEarly
		case w.Used >= out.Line:
			out.Code = BoostAboveLine
		case out.Worst+2*p.Margin > 1:
			out.Code = BoostNothingLeft
		}
		return out
	}

	used, first := short.Used, short.ResetsAt.Sub(r.CheckedAt)
	if first <= 0 { // no window was running: a new one can start at once
		used, first = 0, short.Length
	}
	out.Windows = 1 - used
	if rest := left - first; rest > 0 {
		// The last one may start just before the reset and still be used in full.
		out.Windows += math.Ceil(rest.Seconds() / short.Length.Seconds())
	}
	out.Cost, out.CostKnown = costs.costOf(r, w, p.Cost)
	out.Worst = w.Used + out.Cost*out.Windows
	switch {
	case w.Used >= out.Line:
		out.Code = BoostAboveLine
	case !out.CostKnown:
		out.Code = BoostLearning
	case out.Worst+p.Margin > 1:
		out.Code = BoostNothingLeft
	}
	return out
}

// UsageSample is one reading of a long window, kept for the chart.
type UsageSample struct {
	At       time.Time `json:"at"`
	Used     float64   `json:"used"`
	ResetsAt time.Time `json:"resets_at"`
}

const usageSampleEvery = time.Hour

// addSample keeps at most one sample an hour, and only of the window that is running.
func addSample(list []UsageSample, s UsageSample) []UsageSample {
	list = slices.DeleteFunc(list, func(o UsageSample) bool { return !sameReset(o.ResetsAt, s.ResetsAt) })
	if n := len(list); n > 0 && s.At.Sub(list[n-1].At) < usageSampleEvery {
		if s.At.After(list[n-1].At) && s.Used > list[n-1].Used {
			list[n-1].Used = s.Used
		}
		return list
	}
	return append(list, s)
}
