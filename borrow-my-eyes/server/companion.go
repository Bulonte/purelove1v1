package server

import (
	"strings"
	"time"
)

const (
	companionQuiet   = "quiet"
	companionNatural = "natural"
	naturalIdle      = 90 * time.Second
	naturalCooldown  = 10 * time.Minute
)

type companionState struct {
	run, selected                  string
	usedRuns                       map[string]bool
	quietRequested                 bool
	lastUserMS, lastProactiveMS    int64
	proactiveCount, responsesSince int
	candidates                     map[string]int
	rejected                       int
}

func (c *companionState) bind(run, mode string) bool {
	if run == "" || (mode != companionQuiet && mode != companionNatural) {
		return false
	}
	if c.selected != "" && run == c.run {
		return mode == c.selected
	}
	if c.usedRuns[run] {
		return false
	}
	if c.usedRuns == nil {
		c.usedRuns = make(map[string]bool)
	}
	c.quietRequested = false
	c.usedRuns[run] = true
	c.run, c.selected = run, mode
	return true
}

func (s *Session) companionGate(pc *PromptContext) string {
	c := &s.companion
	pc.CompanionMode = companionQuiet
	if pc.Kind != KindAuto {
		return "not_auto"
	}
	if c.selected != companionNatural || c.quietRequested || s.Quiet {
		return "quiet"
	}
	pc.CompanionMode = companionNatural
	if s.Status != StatusActive || !pc.SpeakGateOK {
		return "global_cooldown"
	}
	if pc.HasPendingWish || pc.ReplyTo != "" || pc.UserText != "" {
		return "pending_wish"
	}
	last := maxInt64(s.CreatedMS, maxInt64(s.LastSpokenMS, c.lastUserMS))
	if pc.NowMS-last < naturalIdle.Milliseconds() {
		return "idle"
	}
	if c.proactiveCount > 0 && pc.NowMS-c.lastProactiveMS < naturalCooldown.Milliseconds() {
		return "global_cooldown"
	}
	if c.proactiveCount >= 2 || (c.proactiveCount > 0 && c.responsesSince < 9) {
		return "mode_quota"
	}
	if len(pc.Image) == 0 {
		return "no_source"
	}
	if pc.MemoryConsent {
		for _, m := range pc.Memories {
			if m.LongTerm && m.ID != "" && len(m.Evidence) > 0 && m.Detail != "" {
				pc.ProactiveMemoryID = m.ID
				break
			}
		}
	}
	pc.ProactiveAllowed = true
	return "allowed"
}

func (c *companionState) record(in *TurnRequest, v *Validated, now int64) {
	if in.Kind == KindText || in.Kind == KindManual {
		c.lastUserMS = now
		switch strings.Trim(in.Text, " ，,。！!～~\n\t") {
		case "安静点", "安静一点", "先别说", "先别说话", "请安静点", "请先别说":
			c.quietRequested = true
		}
	}
	if v.ProactiveRejected {
		c.rejected++
	}
	if v.Decision.Action == ActionSpeak && v.Decision.Line != nil && !v.Proactive {
		c.responsesSince++
	}
	if v.Decision.Action == ActionSpeak && v.Decision.Line != nil && v.Proactive {
		c.proactiveCount++
		c.lastProactiveMS = now
		c.responsesSince = 0
	}
}

func validInitiative(d *Decision, ctx ValidationContext) bool {
	if !ctx.ProactiveAllowed || ctx.CompanionMode != companionNatural || !ctx.SpeakGateOK || ctx.HasPendingWish || !ctx.HasImage || ctx.UserText != "" || d.Wish != nil || d.Line == nil {
		return false
	}
	line := *d.Line
	if strings.Contains(line, d.SourceID) || containsDisallowedRequest(line) || !validRuneRange(strings.TrimSpace(line), 1, 48) || strings.ContainsAny(line, "?？") || strings.Contains(line, "吗") {
		return false
	}
	switch d.Initiative {
	case "continue":
		return d.SourceID == "current_scene" && d.Reason == "new_detail" && ctx.NewDetail && d.Focus != nil && d.Focus.Confidence >= MinSeenConfidence && d.RecallID == nil
	case "recall":
		return d.SourceID != "" && d.SourceID == ctx.ProactiveMemoryID && deref(d.RecallID) == d.SourceID && ctx.AllowedRecall[d.SourceID] && (d.Reason == "return" || (d.Reason == "new_detail" && ctx.NewDetail))
	}
	return false
}
