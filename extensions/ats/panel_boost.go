package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// The home page's other two tabs: the long-term directions with the Boost switch, and the quota's pace, which shows
// the rule of boost_quota.go with the numbers it goes by.

const (
	tabQueue      = "queue"
	tabDirections = "directions"
	tabPace       = "pace"
)

func cleanTab(s string) string {
	switch s {
	case tabDirections, tabPace:
		return s
	}
	return ""
}

func homeTabs(tab string) *wire.Tabs {
	return &wire.Tabs{Name: "tab", Value: cmpOr(tab, tabQueue), Action: wire.Action{ID: "tab"}, Items: []wire.Tab{
		{Value: tabQueue, Title: "手上的事"}, {Value: tabDirections, Title: "长期方向"}, {Value: tabPace, Title: "用量节奏"},
	}}
}

func pct(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

// windowWords names a quota window.
func windowWords(kind, model string) string {
	length, _, ok := windowLength(kind)
	name := kind
	switch hours := int(length.Hours()); {
	case !ok:
	case hours == 7*24:
		name = "周额度"
	case hours == 30*24:
		name = "月额度"
	case hours >= 24:
		name = fmt.Sprintf("%d 天额度", hours/24)
	default:
		name = fmt.Sprintf("%d 小时额度", hours)
	}
	if model != "" {
		name += "（" + model + "）"
	}
	return name
}

// boostCardRow is Boost's line on the Overview card, once there is a direction to speak of.
func boostCardRow(book *BoostBook, cfg ExtConfig, now time.Time) (wire.Component, bool) {
	if book == nil || !setUp(cfg) {
		return wire.Component{}, false
	}
	dirs := book.Directions()
	if len(dirs) == 0 {
		return wire.Component{}, false
	}
	running, stopped := 0, 0
	for _, d := range dirs {
		switch {
		case d.current() != nil:
			running++
		case d.State != DirectionActive && d.StopReason != StopByOwner:
			stopped++
		}
	}
	text := boostWhy(book.pickRound(cfg, now), cfg)
	switch {
	case running > 0:
		text = "正在用富余额度推进一个长期方向。"
	case !book.Enabled():
		text = "关着，长期方向先不推进。"
	}
	if stopped > 0 {
		text = fmt.Sprintf("%d 个长期方向停下了，等你看看。", stopped)
	}
	return wire.Component{Type: wire.ComponentText, Key: "card-boost", Style: wire.TextStyleSecondary, Text: "Boost：" + text}, true
}

func boostWindowTitle(v BoostVerdict, w BoostWindow) string {
	name := windowWords(w.Kind, w.Model)
	if n := len(v.Windows); n > 0 && v.Windows[n-1].Account > 1 {
		name = fmt.Sprintf("账号 %d 的%s", w.Account, name)
	}
	return name
}

// boostWhy says in a sentence why a round may or may not start now.
func boostWhy(pick boostPick, cfg ExtConfig) string {
	switch pick.code {
	case BoostOpen:
		return "额度有富余，电脑一空出来就推进下一轮。"
	case pickNoDirection:
		return "还没有在推进的长期方向。"
	case pickResting:
		return "刚推进过，按跟进强度先歇一会儿。"
	case pickDayFull:
		return fmt.Sprintf("24 小时里已经做了 %d 轮，到上限了。", cfg.boostRoundsPerDay())
	case boostCodeUnread:
		return "还没读到额度，过一两分钟再看。"
	case pickSourceOffline:
		return "这会儿读不到待办里的方向，先不开始新的一轮。"
	case pickSourceDenied:
		return "ATS 还没有读待办和方向的权限。到「" + settingsPath + "」里允许它。"
	case pickNoStep:
		return "跟进的方向下面，现在没有可以开始的事。"
	case BoostNoQuota:
		return "读不到这个 Agent 的额度，所以不会开始。要在 Persona 里接上额度账号才行。"
	case BoostTrouble:
		return "有个额度来源没读成功，数字不全，先不动。"
	case BoostStale:
		return "额度数字太旧了，等读到新的再说。"
	case BoostUnreadable:
		return "额度里有个窗口没给出数字，没法判断，先不动。"
	case BoostNoLong:
		return "这个账号没有按天或按周的额度，说不上会不会剩，先不动。"
	case BoostLearning:
		return "还在学「一个短窗口用满占周额度多少」。平时用一阵就学会了，也可以在设置里直接填。"
	case BoostAboveLine:
		return "你用得不比消耗线少，额度留给你自己。"
	case BoostNothingLeft:
		return "剩下的短窗口全用满的话，长额度可能刚好用完，不算富余。"
	case BoostTooEarly:
		return "这个套餐没有短窗口，要到重置前一天才看得出会不会剩。"
	case BoostShortBusy:
		return "当前的短窗口已经用掉不少，先留给你。"
	}
	return "现在不动。"
}

func followUpWords(s string) string {
	switch s {
	case FollowLight:
		return "轻跟进"
	case FollowClose:
		return "紧跟进"
	}
	return "标准跟进"
}

func roundWords(r Round) string {
	switch r.Result {
	case RoundRunning:
		return "在做"
	case RoundProgress:
		return "有进展"
	case RoundDry:
		return "没新东西"
	case RoundYielded:
		return "让位停下"
	case RoundCanceled:
		return "你取消了"
	}
	return "没做成：" + pageFailureWords(r.Reason, "")
}

func stopWords(reason string) string {
	switch reason {
	case StopByOwner:
		return "你让它停的。"
	case StopRounds:
		return "说好的轮数用完了，想接着做就点「再给这么多轮」。"
	case StopDry:
		return fmt.Sprintf("连着 %d 轮没有新进展，先停下。换个目标或检查方法再继续。", dryRoundsToStop)
	case StopFailures:
		return fmt.Sprintf("连着 %d 轮没做成，先停下。", failuresToStop)
	case StopDone:
		return "它说没有值得再做一轮的事了，等你看看。"
	case StopNeedsYou:
		return "有一轮要等你同意或回答，没等到，先停下。"
	case StopSource:
		return "它在待办那边已经结束或删掉了，这里也停下。"
	case StopPermanent:
		return "模型、登录或项目文件夹有问题，再试也一样，要先改好。"
	}
	return ""
}

func directionPush(d *Direction) *wire.Push {
	return &wire.Push{State: ext.EncodeState(taskPage{Direction: d.ID}), Title: firstLinePreview(d.Title, 40)}
}

func directionRow(d *Direction, now time.Time, loc *time.Location) wire.Component {
	meta := []string{fmt.Sprintf("做了 %d / %d 轮", d.RoundsUsed, d.MaxRounds), followUpWords(d.FollowUp), "项目 " + repoName(d.Repo)}
	row := wire.Component{Type: wire.ComponentRow, Key: "dir-" + d.ID, Icon: wire.NavIconTrendUp, IconColor: wire.ColorIndigo,
		Title: truncateRunes(d.Title, 200), Action: &wire.Action{ID: "open-direction:" + d.ID, Push: directionPush(d)}}
	switch {
	case d.current() != nil:
		row.Badge = &wire.Badge{Text: "在推进", Tone: wire.TonePositive}
	case d.State != DirectionActive:
		row.Icon, row.IconColor = wire.NavIconPause, wire.ColorGray
		row.Badge = &wire.Badge{Text: "停着", Tone: wire.ToneCaution}
	default:
		row.Badge = &wire.Badge{Text: "等富余", Tone: wire.ToneNeutral}
		if at := d.nextAt(); at.After(now) {
			meta = append(meta, at.In(loc).Format("01-02 15:04")+" 以后再推进")
		}
	}
	row.Subtitle = strings.Join(meta, " · ")
	return row
}

// boostGauges draws each long window: how much is used, and where the line is.
func boostGauges(v BoostVerdict) []wire.Component {
	var out []wire.Component
	for i, w := range v.Windows {
		if i == 4 {
			break
		}
		if w.Code == BoostUnreadable || w.Code == BoostStale {
			continue
		}
		used := clampRatio(w.Used)
		tone, how := wire.TonePositive, "比线少 "+pct(w.Line-w.Used)
		if w.Used >= w.Line {
			tone, how = wire.ToneCaution, "到线了"
		}
		detail := fmt.Sprintf("消耗线现在在 %s，%s", pct(w.Line), how)
		if w.CostKnown {
			detail += "；全用满会到 " + pct(w.Worst)
		}
		out = append(out, wire.Component{Type: wire.ComponentProgress, Key: fmt.Sprintf("boost-window-%d", i),
			Label: boostWindowTitle(v, w) + "用了 " + pct(w.Used), Detail: detail, Ratio: &used, Tone: tone})
	}
	return out
}

func buildDirectionsView(book *BoostBook, cfg ExtConfig, now time.Time, tz string) *wire.View {
	loc := viewLocation(tz)
	view := &wire.View{Title: extName, RefreshAfter: 30, Tabs: homeTabs(tabDirections), State: ext.EncodeState(taskPage{Tab: tabDirections})}
	on, pick, dirs := book.Enabled(), book.pickRound(cfg, now), book.Directions()

	why := "关着。打开后，只在额度注定用不完、你又用得比计划少的时候，才推进下面的方向。"
	icon, color := wire.NavIconPause, wire.ColorGray
	if on {
		why, icon, color = boostWhy(pick, cfg), wire.NavIconBolt, wire.ColorAmber
		if pick.code == BoostOpen {
			color = wire.ColorGreen
		}
	}
	boost := []wire.Component{
		{Type: wire.ComponentRow, Key: "boost-switch", Icon: icon, IconColor: color, Title: "Boost：用富余额度推进", Subtitle: "关掉会让正在推进的一轮马上停下，改动会留在分支上",
			Control: &wire.RowControl{Kind: "switch", Name: "boost", On: on, Action: wire.Action{ID: "boost"}}},
		{Type: wire.ComponentText, Key: "boost-why", Text: why},
	}
	view.Sections = append(view.Sections, wire.Section{Title: "Boost", Icon: wire.NavIconBolt, IconColor: wire.ColorAmber, Items: append(boost, boostGauges(pick.verdict)...)})

	var rows []wire.Component
	for _, d := range dirs {
		rows = append(rows, directionRow(d, now, loc))
	}
	if len(rows) == 0 {
		rows = []wire.Component{{Type: wire.ComponentEmpty, Key: "directions-empty", Title: "还没有在跟进的方向",
			Detail: "从你在 Persona 里的方向挑一个，适合那种没有尽头、但每一步都能检查的，比如补测试、清理重复代码。下面没有的话，先跟助手说「建一个方向」。",
			Icon:   wire.NavIconTrendUp, IconColor: wire.ColorIndigo}}
	}
	view.Sections = append(view.Sections, wire.Section{Title: "在跟进的长期方向", Icon: wire.NavIconTrendUp, IconColor: wire.ColorIndigo, Items: rows,
		Footer: "每一轮都是一件普通的事：有自己的项目副本，做完要过检查，不会上传。没过检查的不会成为下一轮的起点。"})
	if sec, ok := followableSection(book, now); ok {
		view.Sections = append(view.Sections, sec)
	}
	return view
}

// kindWords names a node's level.
func kindWords(kind string) string {
	switch kind {
	case NodeGroup:
		return "一组方向"
	case NodeStage:
		return "阶段"
	case NodeItem:
		return "事项"
	}
	return "方向"
}

func followRef(source, node string) string { return source + "/" + node }

func followPush(ref, title string) *wire.Push {
	return &wire.Push{State: ext.EncodeState(taskPage{Tab: tabDirections, Follow: ref}), Title: firstLinePreview(title, 40)}
}

// followableSection offers what the owner keeps in Persona and ATS does not follow. Nothing is followed by itself.
func followableSection(book *BoostBook, now time.Time) (wire.Section, bool) {
	sec := wire.Section{Title: "可以选来跟进的", Icon: wire.NavIconList, IconColor: wire.ColorTeal,
		Footer: "这些是你在 Persona 里的方向。Linear 的项目在 Linear 扩展里绑到方向以后，也会出现在这里。选了才会跟进。"}
	tree := book.Tree(SourcePersona)
	switch {
	case tree == nil:
		return sec, false
	case tree.Denied, !tree.fresh(now):
		code := pickSourceOffline
		if tree.Denied {
			code = pickSourceDenied
		}
		sec.Items = []wire.Component{{Type: wire.ComponentText, Key: "source-state", Style: wire.TextStyleSecondary, Text: boostWhy(boostPick{code: code}, ExtConfig{})}}
		return sec, true
	}
	for _, n := range followable(tree, book.Bound(SourcePersona)) {
		if n.FollowedBy != "" || len(sec.Items) >= 50 {
			continue
		}
		ref := followRef(SourcePersona, n.ID)
		sec.Items = append(sec.Items, wire.Component{Type: wire.ComponentRow, Key: fmt.Sprintf("follow-%d", len(sec.Items)), Icon: wire.NavIconPlus, IconColor: wire.ColorTeal,
			Title: cmpOr(n.Title, "（没有名字）"), Subtitle: fmt.Sprintf("%s · 还有 %d 件没做完的事", kindWords(n.Kind), n.Steps), Action: &wire.Action{ID: "open-follow:" + ref, Push: followPush(ref, n.Title)}})
	}
	return sec, len(sec.Items) > 0
}

// buildFollowView asks how to follow a node: the four things a binding holds, with the usual answers filled in. values is
// what the owner entered before, when something in it was not right.
func buildFollowView(book *BoostBook, cfg ExtConfig, ref string, values map[string]string, problem string) *wire.View {
	view := &wire.View{Title: "跟进它", State: ext.EncodeState(taskPage{Tab: tabDirections, Follow: ref})}
	source, id, _ := strings.Cut(ref, "/")
	var node SourceNode
	ok := false
	tree := book.Tree(source)
	if tree != nil {
		node, ok = tree.Nodes[id]
	}
	if !ok {
		view.Sections = []wire.Section{{Items: []wire.Component{{Type: wire.ComponentEmpty, Key: "follow-missing", Title: "找不到它了", Detail: "回到「长期方向」刷新一下再选。", Icon: wire.NavIconSearch, IconColor: wire.ColorGray}}}}
		return view
	}
	view.Title = firstLinePreview(cmpOr(node.Title, "跟进它"), 40)
	value := func(name, usual string) string {
		if v, ok := values[name]; ok {
			return v
		}
		return usual
	}
	choice := func(name, label, usual string, choices ...wire.Choice) wire.Component {
		return wire.Component{Type: wire.ComponentField, Key: "follow-" + name, Kind: wire.FieldKindChoice, Name: name, Label: label, Value: value(name, usual), Choices: choices}
	}
	text := func(name, label, usual, placeholder string) wire.Component {
		return wire.Component{Type: wire.ComponentField, Key: "follow-" + name, Kind: wire.FieldKindText, Name: name, Label: label, Value: truncateRunes(value(name, usual), 1000), Placeholder: placeholder}
	}

	has := map[string]bool{}
	for nid, n := range tree.Nodes {
		if n.Kind != node.Kind && n.open() && slices.Contains(tree.above(nid), id) {
			has[n.Kind] = true
		}
	}
	steps := []wire.Choice{{Value: "whole", Title: "整个方向，它自己挑最值得做的"}}
	usual := "whole"
	for _, kind := range []string{NodeDirection, NodeStage, NodeItem} {
		if has[kind] {
			steps = append(steps, wire.Choice{Value: kind, Title: "一个" + kindWords(kind) + "，按先后顺序"})
			usual = kind // the smallest level there is
		}
	}
	strengths := []wire.Choice{{Value: FollowLight, Title: "轻：一天最多 1 轮"}, {Value: FollowStandard, Title: "标准：一天最多 2 轮"}, {Value: FollowClose, Title: "紧：一天最多 4 轮"}}
	rounds := []wire.Choice{{Value: "5", Title: "5 轮"}, {Value: "10", Title: "10 轮"}, {Value: "20", Title: "20 轮"}, {Value: "50", Title: "50 轮"}}
	strength, budget := FollowStandard, "10"
	bound := book.Bound(source)
	if slices.ContainsFunc(tree.above(id), func(up string) bool { return bound[up] != "" }) {
		strengths = append([]wire.Choice{{Value: "inherit", Title: "跟上一层一样"}}, strengths...)
		rounds = append([]wire.Choice{{Value: "inherit", Title: "跟上一层一样"}}, rounds...)
		strength, budget = "inherit", "inherit"
	}
	repo := ""
	if len(cfg.Repos) > 0 {
		repo = cfg.Repos[0]
	}
	items := []wire.Component{}
	if problem != "" {
		items = append(items, wire.Component{Type: wire.ComponentText, Key: "follow-problem", Tone: wire.ToneDanger, Text: problem})
	}
	items = append(items,
		text("goal", "目标", node.Title, "做到什么样算好"),
		text("repo", "项目文件夹", repo, "/path/to/project"),
		text("acceptance", "检查用的命令（不填就只看不改文件）", "", "go test ./..."),
		choice("step", "每一轮推进什么", usual, steps...),
		choice("scope", "哪些事算数", "ready", wire.Choice{Value: "ready", Title: "能开始的和开了头的"}, wire.Choice{Value: "active", Title: "只算开了头的"}, wire.Choice{Value: "all", Title: "先放着的也算"}),
		choice("follow_up", "跟得多紧", strength, strengths...),
		choice("max_rounds", "最多做几轮", budget, rounds...),
		wire.Component{Type: wire.ComponentButton, Key: "follow", Title: "开始跟进", Action: &wire.Action{ID: "follow:" + ref}},
	)
	view.Sections = []wire.Section{{Title: "怎么跟进", Icon: wire.NavIconTrendUp, IconColor: wire.ColorIndigo, Items: items,
		Footer: "以后每一轮不再问你。只在 Boost 打开、额度注定用不完的时候推进，随时可以停。别人能往这个方向里加事的话，加进来的也会被它拿去做。"}}
	return view
}

// follow makes a direction of what the owner filled in on that page: the button is their word for it.
func (a *atsApp) follow(ctx context.Context, q *Queue, book *BoostBook, ref string, r *ext.UIRequest, now time.Time) *wire.ActionResult {
	a.readSources(ctx, book, now)
	source, node, _ := strings.Cut(ref, "/")
	v := r.Values
	req := directionRequest{Ref: "HEAD", Goal: v["goal"], Repo: v["repo"], Acceptance: strings.TrimSpace(v["acceptance"]), Follow: &Binding{Source: source, Node: node}}
	if req.Acceptance != "" {
		req.PermissionProfile = PermissionDefault
	}
	if v["step"] != "whole" {
		req.Follow.Step = v["step"]
	}
	req.Follow.Statuses = map[string][]string{"active": {NodeActive}, "all": {NodeBacklog, NodeReady, NodeActive}}[v["scope"]]
	if s := v["follow_up"]; s != "inherit" {
		req.FollowUp = s
	}
	if n, err := strconv.Atoi(v["max_rounds"]); err == nil {
		req.MaxRounds = n
	}
	d, err := a.newDirection(req)
	if err == nil {
		_, err = book.Add(d)
	}
	if err != nil {
		return &wire.ActionResult{View: buildFollowView(book, a.config(), ref, v, followProblem(err)), Toast: "还没开始跟进，看看上面的提示。"}
	}
	a.poke()
	a.syncUI()
	toast := "开始跟进了，额度有富余时推进。"
	if !book.Enabled() {
		toast = "选好了。打开 Boost 才会开始推进。"
	}
	r.State = ext.EncodeState(taskPage{Tab: tabDirections})
	return &wire.ActionResult{View: a.boostView(ctx, q, r, now), Toast: toast}
}

func followProblem(err error) string {
	var api *apiError
	if errors.As(err, &api) {
		switch api.Code {
		case "repo_not_allowed", "repos_not_configured", "invalid_repo":
			return "这个项目文件夹不在允许的范围里。写全路径，或者到「" + settingsPath + "」里加上。"
		case "invalid_acceptance":
			return "检查用的命令太长或者有特殊字符，换一条。"
		case "source_offline":
			return boostWhy(boostPick{code: pickSourceOffline}, ExtConfig{})
		case "source_denied":
			return boostWhy(boostPick{code: pickSourceDenied}, ExtConfig{})
		case "unknown_node":
			return "它在待办那边已经结束或删掉了。"
		}
	}
	switch {
	case errors.Is(err, errAlreadyFollowed):
		return "它已经在跟进了。"
	case errors.Is(err, errTooManyDirections):
		return fmt.Sprintf("最多同时跟进 %d 个方向，先删掉一个。", maxDirections)
	}
	return "有一项没填对，检查一下再试。"
}

func buildDirectionView(book *BoostBook, id string, now time.Time, tz string) *wire.View {
	loc := viewLocation(tz)
	state := ext.EncodeState(taskPage{Direction: id})
	d, err := book.Direction(id)
	if err != nil {
		return &wire.View{Title: "长期方向", State: state, Sections: []wire.Section{{Items: []wire.Component{
			{Type: wire.ComponentEmpty, Key: "direction-missing", Title: "找不到这个方向", Detail: "它可能已经被删掉了。", Icon: wire.NavIconSearch, IconColor: wire.ColorGray},
		}}}}
	}
	view := &wire.View{Title: firstLinePreview(d.Title, 40), State: state, RefreshAfter: 30}
	clock := func(at time.Time) string { return at.In(loc).Format("01-02 15:04") }
	button := func(key, title, role, confirm string) wire.Component {
		return wire.Component{Type: wire.ComponentButton, Key: key, Title: title, Role: role, Action: &wire.Action{ID: key + ":" + d.ID, Confirm: confirm}}
	}

	badge := wire.Badge{Text: "等富余额度", Tone: wire.ToneNeutral}
	stand := "额度有富余时推进下一轮。"
	switch at := d.nextAt(); {
	case d.current() != nil:
		badge, stand = wire.Badge{Text: "在推进", Tone: wire.TonePositive}, "正在做这一轮，点下面的记录能看它在做什么。"
	case d.State != DirectionActive:
		badge, stand = wire.Badge{Text: "停着", Tone: wire.ToneCaution}, stopWords(d.StopReason)
	case at.After(now):
		stand = "最早 " + clock(at) + " 推进下一轮，到时候额度也要有富余。"
	}
	ratio := float64(min(d.RoundsUsed, d.MaxRounds)) / float64(max(d.MaxRounds, 1))
	head := []wire.Component{
		{Type: wire.ComponentHeader, Key: "direction", Title: truncateRunes(d.Title, 200), Badges: []wire.Badge{badge, {Text: followUpWords(d.FollowUp), Tone: wire.ToneNeutral}}},
		{Type: wire.ComponentText, Key: "standing", Text: stand},
		{Type: wire.ComponentProgress, Key: "rounds", Label: fmt.Sprintf("做了 %d 轮，说好最多 %d 轮", d.RoundsUsed, d.MaxRounds), Ratio: &ratio},
	}
	switch {
	case d.State == DirectionActive:
		head = append(head, button("direction-pause", "先停下", "", "先停下「"+firstLinePreview(d.Title, 30)+"」？正在做的一轮会马上停。"))
	case d.RoundsUsed >= d.MaxRounds:
		head = append(head, button("direction-resume", "再给这么多轮", "", fmt.Sprintf("再让它推进最多 %d 轮？每轮都没人在旁边看着。", roundsGrant(d))))
	default:
		head = append(head, button("direction-resume", "接着推进", "", ""))
	}
	head = append(head, button("direction-remove", "删掉这个方向", wire.ButtonRoleDestructive, "删掉「"+firstLinePreview(d.Title, 30)+"」？做过的改动和分支都还在。"))
	view.Sections = append(view.Sections, wire.Section{Title: "现在怎么样", Icon: wire.NavIconTrendUp, IconColor: wire.ColorIndigo, Items: head})

	if cells := roundCells(d); len(cells) > 0 {
		var rows []wire.Component
		for i := len(d.Rounds) - 1; i >= 0 && len(rows) < 20; i-- {
			r := d.Rounds[i]
			sub := clock(r.Started) + " 开始"
			if s := oneLine(r.Summary, 160); s != "" {
				sub += " · " + s
			}
			title := fmt.Sprintf("第 %d 轮", r.No)
			if r.StepTitle != "" {
				title += " · " + truncateRunes(r.StepTitle, 120)
			}
			if r.Kind == RoundRepair {
				title += "（修整）"
			}
			rows = append(rows, wire.Component{Type: wire.ComponentRow, Key: fmt.Sprintf("round-%d", r.No), Title: title, Subtitle: sub,
				Badge: &wire.Badge{Text: roundWords(r), Tone: roundTone(r)}, Action: &wire.Action{ID: "open:" + r.TaskID, Push: taskPush(r.TaskID, title)}})
		}
		view.Sections = append(view.Sections, wire.Section{Title: "一轮一轮", Icon: wire.NavIconClock, IconColor: wire.ColorAmber,
			Items: append([]wire.Component{{Type: wire.ComponentCellStrip, Key: "round-strip", Cells: cells}}, rows...)})
	}

	goal := []wire.Component{{Type: wire.ComponentText, Key: "goal", Text: truncateRunes(d.Goal, detailTextMost)}}
	if d.Acceptance != "" {
		goal = append(goal, wire.Component{Type: wire.ComponentText, Key: "check-how", Style: wire.TextStyleSecondary, Text: "每一轮做完都要过这条检查："},
			wire.Component{Type: wire.ComponentCode, Key: "check", Language: "sh", Text: truncateRunes(d.Acceptance, detailTextMost)})
	}
	if d.Note != "" {
		goal = append(goal, wire.Component{Type: wire.ComponentText, Key: "note", Text: "上一轮觉得接下来该做：" + d.Note})
	}
	facts := [][]string{{"项目", truncateRunes(d.Repo, 500)}, {"会不会改文件", permissionWords(d.Permission)}}
	if b := d.Binding; b != nil {
		from, step := "Persona 里的方向", "整个方向"
		if tree := book.Tree(b.Source); tree != nil && tree.Nodes[b.Node].Title != "" {
			from += "「" + truncateRunes(tree.Nodes[b.Node].Title, 200) + "」"
		}
		if b.Step != "" {
			step = "一个" + kindWords(b.Step)
		}
		facts = append(facts, []string{"跟进的是", from}, []string{"每一轮推进", step})
	}
	if d.Head != "" {
		facts = append(facts, []string{"下一轮从哪开始", shortSHA(d.Head) + "（最近一次通过检查的提交）"})
	}
	goal = append(goal, wire.Component{Type: wire.ComponentTable, Key: "direction-facts", Columns: []wire.TableColumn{{Title: "项"}, {Title: "内容"}}, Rows: facts})
	view.Sections = append(view.Sections, wire.Section{Title: "目标", Icon: wire.NavIconDoc, IconColor: wire.ColorGray, Items: goal})
	return view
}

// roundsGrant is how many rounds the owner allows by going on after the agreed ones are used: as many again.
func roundsGrant(d *Direction) int { return min(max(d.MaxRounds, 1), defaultMaxRounds) }

func roundTone(r Round) string {
	switch r.Result {
	case RoundRunning, RoundProgress:
		return wire.TonePositive
	case RoundFailed:
		return wire.ToneDanger
	case RoundDry:
		return wire.ToneCaution
	}
	return wire.ToneNeutral
}

// roundCells is the strip of the last rounds, oldest first: at a glance, whether the direction gets anywhere.
func roundCells(d *Direction) []wire.CellItem {
	raw := func(s string) json.RawMessage {
		out, _ := json.Marshal(s)
		return out
	}
	var out []wire.CellItem
	for _, r := range d.Rounds[max(0, len(d.Rounds)-12):] {
		word := map[string]string{RoundRunning: "在做", RoundProgress: "进展", RoundDry: "没新的", RoundFailed: "没成", RoundYielded: "让位", RoundCanceled: "取消"}[r.Result]
		value, tone := raw(word), raw(roundTone(r))
		out = append(out, wire.CellItem{Label: raw(fmt.Sprint(r.No)), Value: &value, Tone: &tone})
	}
	return out
}

func buildPaceView(q *Queue, book *BoostBook, cfg ExtConfig, now time.Time, tz string) *wire.View {
	loc := viewLocation(tz)
	view := &wire.View{Title: extName, RefreshAfter: 60, Tabs: homeTabs(tabPace), State: ext.EncodeState(taskPage{Tab: tabPace})}
	policy := cfg.boostPolicy()
	v := book.Verdict(policy, AgentClaude, cfg.model(TierStandard), now)
	name := "Claude"
	if v.Code == BoostNoQuota {
		if other := book.Verdict(policy, AgentCodex, "", now); other.Code != BoostNoQuota {
			v, name = other, "Codex"
		}
	}
	if len(v.Windows) == 0 {
		view.Sections = []wire.Section{{Items: []wire.Component{{Type: wire.ComponentEmpty, Key: "pace-empty", Title: "还看不到额度",
			Detail: "这里读的是 Persona 里接的额度账号。接好以后，会画出额度用得比计划快还是慢。只在电脑上登录的账号，扩展现在读不到。",
			Icon:   wire.NavIconGauge, IconColor: wire.ColorGray}}}}
		return view
	}
	w := v.Windows[0]
	if chart, ok := paceChart(book.SamplesOf(w), w, policy.Line, now, loc); ok {
		chart.Title = name + " " + boostWindowTitle(v, w)
		view.Sections = append(view.Sections, wire.Section{Title: "用得快还是慢", Icon: wire.NavIconChart, IconColor: wire.ColorBlue, Items: []wire.Component{chart},
			Footer: fmt.Sprintf("消耗线：到重置时正好用到 %s。实际用量在线下面，就是用得比计划少。", pct(policy.Line))})
	}

	check := func(key string, ok bool, title, detail string) wire.Component {
		icon, color := wire.NavIconCheck, wire.ColorGreen
		if !ok {
			icon, color = wire.NavIconMinus, wire.ColorGray
		}
		return wire.Component{Type: wire.ComponentRow, Key: key, Icon: icon, IconColor: color, Title: title, Subtitle: detail}
	}
	fresh, below, surplus, learning := true, true, true, false
	for _, w := range v.Windows {
		fresh = fresh && w.Code != BoostStale && w.Code != BoostUnreadable
		below = below && w.Used < w.Line
		surplus = surplus && w.Code == BoostOpen
		learning = learning || w.Code == BoostLearning
	}
	fresh = fresh && v.Code != BoostStale && v.Code != BoostTrouble
	idle := !v.ShortBusy
	left := fmt.Sprintf("剩下的短窗口大约还有 %.1f 个，全用满会到 %s；至少要剩 %s", w.Windows, pct(w.Worst), pct(policy.Margin))
	if learning {
		left = "还在学一个短窗口用满占长额度多少，学到之前不会开始"
	} else if w.Windows == 0 {
		left = "没有短窗口，按现在的速度算会到 " + pct(w.Worst)
	}
	waiting, _ := q.ordinaryWaiting(now)
	view.Sections = append(view.Sections, wire.Section{Title: "Boost 要同时满足这几条", Icon: wire.NavIconBolt, IconColor: wire.ColorAmber, Items: []wire.Component{
		check("rule-surplus", fresh && surplus, "短窗口全用满，长额度也会剩", left),
		check("rule-line", fresh && below, "实际用得比消耗线少", fmt.Sprintf("用了 %s，线在 %s", pct(w.Used), pct(w.Line))),
		check("rule-fresh", fresh, "额度数字够新、读得全", "最近一次读到："+v.CheckedAt.In(loc).Format("01-02 15:04")),
		check("rule-idle", idle, "当前短窗口还空着", fmt.Sprintf("用到 %s 就不再开始，用到 %s 会给你让位", pct(boostShortCeiling), pct(boostShortYield))),
		check("rule-queue", !waiting, "没有别的事在排队", "你交给它的事总是先做"),
	}})

	rows := make([][]string, 0, len(v.Windows))
	for _, w := range v.Windows {
		cost, worst := "还在学", "—"
		switch {
		case w.CostKnown:
			cost, worst = pct(w.Cost), pct(w.Worst)
		case w.Windows == 0:
			cost, worst = "没有短窗口", pct(w.Worst)
		}
		rows = append(rows, []string{boostWindowTitle(v, w), pct(w.Used), pct(w.Line), cost, worst, w.ResetsAt.In(loc).Format("01-02 15:04")})
		if len(rows) == 20 {
			break
		}
	}
	view.Sections = append(view.Sections, wire.Section{Title: "怎么算的", Icon: wire.NavIconGauge, IconColor: wire.ColorIndigo, Items: []wire.Component{
		{Type: wire.ComponentTable, Key: "pace-table", Columns: []wire.TableColumn{{Title: "额度"}, {Title: "用了", Align: "end"}, {Title: "消耗线", Align: "end"},
			{Title: "一个短窗口占", Align: "end"}, {Title: "全用满后", Align: "end"}, {Title: "重置", Align: "end"}}, Rows: rows},
	}, Footer: "消耗线、余量、每天轮数都在「" + settingsPath + "」里改。"})
	return view
}

// paceChart draws the window from its start to its reset: the line to keep to and what was used so far.
func paceChart(samples []UsageSample, w BoostWindow, line float64, now time.Time, loc *time.Location) (wire.Component, bool) {
	length := w.ResetsAt.Sub(w.StartsAt)
	if length <= 0 || !w.ResetsAt.After(now) {
		return wire.Component{}, false
	}
	const steps = 28 // six hours each in a week
	used := wire.ChartSeries{Name: "实际用量", Color: wire.ColorBlue}
	plan := wire.ChartSeries{Name: "消耗线", Color: wire.ColorGray}
	layout := "01-02 15:04"
	for i := range steps + 1 {
		at := w.StartsAt.Add(length * time.Duration(i) / steps)
		label := at.In(loc).Format(layout)
		target := math.Round(line*float64(i)/steps*1000) / 10
		plan.Points = append(plan.Points, wire.ChartPoint{Label: label, Value: target, Display: fmt.Sprintf("%.0f%%", target)})
		p := wire.ChartPoint{Label: label, Missing: true}
		until := at.Add(length / steps / 2)
		for _, s := range samples {
			if s.At.After(until) || !sameReset(s.ResetsAt, w.ResetsAt) {
				continue
			}
			p = wire.ChartPoint{Label: label, Value: math.Round(s.Used*1000) / 10, Display: pct(s.Used)}
		}
		if at.After(now.Add(length / steps / 2)) {
			p = wire.ChartPoint{Label: label, Missing: true}
		}
		used.Points = append(used.Points, p)
	}
	return wire.Component{Type: wire.ComponentChart, Key: "pace", Kind: "line", Unit: "%", Series: []wire.ChartSeries{used, plan}}, true
}

// boostAction handles the buttons of these tabs; ok is false for an action that is not one.
func (a *atsApp) boostAction(book *BoostBook, kind, target string, values map[string]string) (toast string, ok bool) {
	var err error
	switch kind {
	case "boost":
		on := values["boost"] == "true"
		if err = book.SetEnabled(on); err == nil {
			toast = "Boost 关了，正在推进的一轮会马上停下。"
			if on {
				toast = "Boost 打开了，额度有富余时才会动。"
			}
		}
	case "direction-pause":
		_, err = book.Update(target, func(d *Direction) { d.State, d.StopReason = DirectionPaused, StopByOwner })
		toast = "停下了，做过的改动都在。"
	case "direction-resume":
		_, err = book.Update(target, func(d *Direction) {
			if d.RoundsUsed >= d.MaxRounds {
				d.MaxRounds, d.Inherit = d.RoundsUsed+roundsGrant(d), false
			}
			d.State, d.StopReason, d.Dry, d.Failures = DirectionActive, "", 0, 0
		})
		toast = "接着推进，额度有富余时就开始。"
	case "direction-remove":
		var d *Direction
		if d, err = book.Direction(target); err == nil {
			if r := d.current(); r != nil {
				toast = "它正在做一轮，先点「先停下」，停了再删。"
				return toast, true
			}
			err = book.Remove(target)
		}
		toast = "删掉了，做过的改动和分支都还在。"
	default:
		return "", false
	}
	if err != nil {
		toast = "没办成，刷新一下再试。"
	}
	return toast, true
}

// raceSection lists the agents of a race on the page of each of them.
func raceSection(q *Queue, t *Task) (wire.Section, bool) {
	members := q.RaceMembers(t.RaceID)
	if len(members) < 2 {
		return wire.Section{}, false
	}
	lead := raceLeader(members)
	var rows []wire.Component
	for _, m := range members {
		title := fmt.Sprintf("第 %d 个 Agent", m.RaceNo)
		if m.ID == t.ID {
			title += "（这一页）"
		}
		badge := &wire.Badge{Text: pageOutcomeWords(m.State, m.Verdict, lastErrorClass(m)), Tone: wire.ToneNeutral}
		switch {
		case lead != nil && lead.ID == m.ID && m.State == StateSucceeded:
			badge = &wire.Badge{Text: "用它的结果", Tone: wire.TonePositive}
		case m.SupersededBy != "" && m.State != StateFailed:
			badge = &wire.Badge{Text: "别的先做成了", Tone: wire.ToneNeutral}
		}
		row := wire.Component{Type: wire.ComponentRow, Key: fmt.Sprintf("racer-%d", m.RaceNo), Title: title, Subtitle: raceAngleWords(m.RaceNo), Badge: badge}
		if m.ID != t.ID {
			row.Action = openTask(m)
		}
		rows = append(rows, row)
	}
	return wire.Section{Title: "几个 Agent 各做各的", Icon: wire.NavIconRobot, IconColor: wire.ColorPurple, Items: rows,
		Footer: "它们互相看不见，谁先通过检查就用谁的，不会合并。"}, true
}

func raceAngleWords(no int) string {
	return [mostRacers]string{"从最小的改动入手", "先找到能复现问题的办法", "先怀疑任务里的说法", "先看历史和调用的地方"}[(max(no, 1)-1)%mostRacers]
}
