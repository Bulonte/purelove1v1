package server

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

func formatBeijingTime(ms int64) string {
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		loc = time.FixedZone("CST", 8*60*60)
	}
	return time.UnixMilli(ms).In(loc).Format("2006-01-02 15:04:05 中国标准时间")
}

// ClockNow returns current time using the session's injectable clock.
func (s *Session) ClockNow() time.Time {
	if s.clock != nil {
		return s.clock()
	}
	return RealClock()
}

func (s *Session) nowMS() int64 { return s.ClockNow().UnixMilli() }

// BudgetDecision is the outcome of a single budget check under the session lock.
type BudgetDecision struct {
	Allowed   bool
	Remaining int
	Reason    LimitReason
	RetryMS   int64
	Exhausted bool
}

func ceilRetrySeconds(ms int64) int {
	if ms <= 0 {
		return 0
	}
	return int((ms + 999) / 1000)
}

// windowSlotWaitMS returns the remaining wait until an n-item rolling window
// with capacity k (n >= k) admits one more call.
func windowSlotWaitMS(times []int64, atMS, k int64) int64 {
	n := int64(0)
	recent := make([]int64, 0, len(times))
	for _, t := range times {
		if t > atMS-WalkWindowMS {
			recent = append(recent, t)
			n++
		}
	}
	if n < k {
		return 0
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i] < recent[j] })
	// Zero-based index n-k: for n==k this is the earliest item; when downgrading
	// from a faster profile (n>k) it is the item whose expiry frees a slot.
	expiry := recent[n-k] + WalkWindowMS
	if expiry <= atMS {
		return 0
	}
	return expiry - atMS
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// CheckBudget enforces the per-profile, per-minute and per-game caps.
// Failures are counted too. The returned wait is the longest of the minimum
// upload interval, the auto rolling window and the total rolling window.
func (s *Session) CheckBudget(kind, profileID string, atMS int64) BudgetDecision {
	remaining := TotalCallsPerGame - s.TotalCalls
	if remaining <= 0 {
		return BudgetDecision{Remaining: 0, Reason: LimitReasonExhausted, Exhausted: true}
	}
	totalWait := windowSlotWaitMS(s.CallTimes, atMS, TotalPerMinute)
	if kind != KindAuto {
		if totalWait > 0 {
			return BudgetDecision{Remaining: remaining, Reason: LimitReasonWindow, RetryMS: totalWait}
		}
		return BudgetDecision{Allowed: true, Remaining: remaining}
	}
	if remaining <= AutoManualReserve {
		return BudgetDecision{Remaining: remaining, Reason: LimitReasonManualReserve}
	}
	profile, ok := validWalkProfile(profileID)
	if !ok {
		profile, _ = validWalkProfile(WalkDefaultProfile)
	}
	autoWait := windowSlotWaitMS(s.AutoTimes, atMS, int64(profile.AutoPerMinute))
	intervalWait := int64(0)
	if s.LastAutoMS > 0 {
		intervalWait = int64(profile.MinUploadMS) - (atMS - s.LastAutoMS)
		if intervalWait < 0 {
			intervalWait = 0
		}
	}
	wait := maxInt64(intervalWait, maxInt64(autoWait, totalWait))
	if wait > 0 {
		return BudgetDecision{Remaining: remaining, Reason: LimitReasonWindow, RetryMS: wait}
	}
	return BudgetDecision{Allowed: true, Remaining: remaining}
}

// ReserveCall records an upstream attempt (including failures).
func (s *Session) ReserveCall(kind string, atMS int64) {
	s.TotalCalls++
	s.CallTimes = append(s.CallTimes, atMS)
	cutoff := atMS - WalkWindowMS
	kept := s.CallTimes[:0]
	for _, t := range s.CallTimes {
		if t > cutoff {
			kept = append(kept, t)
		}
	}
	s.CallTimes = kept
	if kind == KindAuto {
		s.LastAutoMS = atMS
		s.AutoTimes = append(s.AutoTimes, atMS)
		keptAuto := s.AutoTimes[:0]
		for _, t := range s.AutoTimes {
			if t > cutoff {
				keptAuto = append(keptAuto, t)
			}
		}
		s.AutoTimes = keptAuto
	}
}

// ShouldStopAutoForReserve reports whether auto collection must stop to keep
// the manual reserve usable (remaining 1..4), but not stop all sending.
func (s *Session) ShouldStopAutoForReserve() bool {
	remaining := TotalCallsPerGame - s.TotalCalls
	return remaining > 0 && remaining <= AutoManualReserve
}

// CheckAutoSpeakGate applies cooldown + quiet + dismissed-wish suppression.
func (s *Session) CheckAutoSpeakGate(kind string, atMS int64) bool {
	if kind != KindAuto {
		return true
	}
	if s.Quiet {
		return false
	}
	if s.LastSpokenMS > 0 && atMS-s.LastSpokenMS < int64(SpeakCooldown/time.Millisecond) {
		return false
	}
	if s.SuppressWishUntil > atMS {
		return false
	}
	return true
}

// UpdatePendingWish expires a wish after 90s or two successful subsequent image turns.
func (s *Session) UpdatePendingWish(atMS int64, imageCommitted bool) *PendingWish {
	w := s.PendingWish
	if w == nil {
		return nil
	}
	expired := atMS >= w.ExpiresAtMS
	if imageCommitted {
		w.ImageTurns++
		if w.ImageTurns >= WishImageTurns {
			expired = true
		}
	}
	if expired {
		s.PendingWish = nil
		return nil
	}
	return cloneWish(s.PendingWish)
}

func cloneWish(w *PendingWish) *PendingWish {
	if w == nil {
		return nil
	}
	c := *w
	return &c
}

// DismissWish clears the only pending wish and suppresses new asks for 60s.
func (s *Session) DismissWish(nowMS int64) {
	s.PendingWish = nil
	s.SuppressWishUntil = nowMS + int64(DismissSuppress/time.Millisecond)
}

// PromptContext is the bounded context sent to a Provider (§5).
type PromptContext struct {
	CompanionMode, ProactiveReason, ProactiveMemoryID string
	Task                                              string
	Profile                                           string
	LongRecords                                       []LongRecord
	Expressions                                       []string
	Scenes                                            []Turn
	ContextChars                                      int
	ContextBudget                                     int
	StoryTokens                                       int
	LastTask                                          string
	LastStoryTurnID                                   string
	ProactiveAllowed                                  bool
	Kind                                              string
	NowMS                                             int64
	TimeZone                                          string
	MemoryConsent                                     bool
	FirstSeenMS                                       int64
	LastSeenMS                                        int64
	CanAsk                                            bool
	PendingWish                                       *PendingWish
	History                                           []Turn
	Memories                                          []Memory
	UserText                                          string
	ReplyTo                                           string
	Image                                             []byte
	RecallIDs                                         []string
	NewDetail                                         bool
	SpeakGateOK                                       bool
	Quiet                                             bool
	UnclearCount                                      int
	UnclearSpeakOK                                    bool
	HasPendingWish                                    bool
}

func classifyTask(text, replyTo, priorTask string) string {
	t := strings.TrimSpace(text)
	if t == "" {
		return "normal"
	}
	if strings.Contains(t, "故事") {
		if strings.Contains(t, "继续") || strings.Contains(t, "然后呢") || strings.Contains(t, "接着") {
			return "continue_story"
		}
		return "story"
	}
	if strings.Contains(t, "锐评") || strings.Contains(t, "点评") || strings.Contains(t, "评价一下") || strings.Contains(t, "吐槽") {
		return "critique"
	}
	if priorTask == "story" || priorTask == "continue_story" {
		if strings.Contains(t, "继续") || strings.Contains(t, "然后呢") || strings.Contains(t, "接着") {
			return "continue_story"
		}
	}
	_ = replyTo
	return "normal"
}

func nullableID(v *string) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf("%q", *v)
}

// Keep prompt context independent of the raw evidence expiry window.
func (s *Session) rememberTurn(t Turn, task string) {
	if len(t.Keys) > 0 && t.Focus != nil {
		if detail := CleanFocusDetail(*t.Focus); detail != "" {
			kept := s.scenes[:0]
			for _, scene := range s.scenes {
				if deref(scene.Focus) != detail {
					kept = append(kept, scene)
				}
			}
			s.scenes = append(kept, Turn{ID: t.ID, AtMS: t.AtMS, Focus: &detail})
			s.scenes = s.scenes[max(0, len(s.scenes)-3):]
		}
	}
	if t.Line == nil {
		return
	}
	if t.Kind != KindAuto {
		s.lastTask, s.storyTurn = task, ""
		if task == "story" || task == "continue_story" {
			s.storyTurn = t.ID
		}
	}
	s.dialogue = append(s.dialogue, t)
	if len(s.dialogue) > 6 {
		drop := 0
		if s.dialogue[0].ID == s.storyTurn {
			drop = 1
		}
		s.dialogue = append(s.dialogue[:drop], s.dialogue[drop+1:]...)
	}
}

func (s *Session) BuildPromptContext(in TurnInput, atMS int64) PromptContext {
	history := append([]Turn(nil), s.dialogue...)
	scenes := append([]Turn(nil), s.scenes...)
	lastTask, lastStoryTurn := s.lastTask, s.storyTurn
	task := classifyTask(in.UserText, in.ReplyTo, lastTask)
	if task == "continue_story" && lastStoryTurn == "" {
		task = "normal"
	}
	expressions := make([]string, 0, 5)
	for _, t := range history[max(0, len(history)-5):] {
		line := []rune(deref(t.Line))
		if len(line) > 48 {
			line = append(line[:24:24], line[len(line)-24:]...)
		}
		expressions = append(expressions, string(line))
	}
	for _, t := range s.dialogue {
		if t.ID == in.ReplyTo && t.ID != "" && t.Line != nil {
			found := false
			for _, prev := range history {
				if prev.ID == t.ID {
					found = true
				}
			}
			if !found {
				history = append([]Turn{t}, history[max(0, len(history)-5):]...)
			}
		}
	}
	keys := make([]string, 0, 2)
	if in.Focus != nil {
		keys = append(keys, in.Focus.Key)
	}
	if in.Validated != nil && in.Validated.Focus != nil {
		keys = append(keys, in.Validated.Focus.Key)
	}
	line := (*string)(nil)
	if in.Validated != nil && in.Validated.Decision != nil {
		line = in.Validated.Decision.Line
	}
	allMemories := append([]Memory(nil), s.Memories...)
	if s.MemoryConsent {
		allMemories = append(allMemories, s.LongMemories...)
	}
	memories := selectMemoriesAt(allMemories, keys, line, atMS)
	recallIDs := make([]string, 0, len(memories))
	for _, m := range memories {
		recallIDs = append(recallIDs, m.ID)
	}
	pc := PromptContext{
		Task: task, Profile: in.Profile, Expressions: expressions, Scenes: scenes, LastTask: lastTask, LastStoryTurnID: lastStoryTurn,
		StoryTokens:    768,
		ContextBudget:  12000,
		Kind:           in.Kind,
		NowMS:          atMS,
		TimeZone:       s.TimeZone,
		MemoryConsent:  s.MemoryConsent,
		FirstSeenMS:    s.CreatedMS,
		LastSeenMS:     s.PreviousActiveMS,
		CanAsk:         in.Kind == KindManual || in.Kind == KindAuto || in.Kind == KindSample,
		PendingWish:    cloneWish(s.PendingWish),
		History:        history,
		Memories:       memories,
		UserText:       in.UserText,
		ReplyTo:        in.ReplyTo,
		RecallIDs:      recallIDs,
		SpeakGateOK:    s.CheckAutoSpeakGate(in.Kind, atMS),
		Quiet:          s.Quiet,
		UnclearCount:   s.UnclearAutoCount,
		UnclearSpeakOK: atMS-s.LastUnclearSpeakMS >= int64(time.Minute/time.Millisecond),
		HasPendingWish: s.PendingWish != nil,
		Image:          in.Image,
	}
	if s.PendingWish != nil || s.SuppressWishUntil > atMS {
		pc.CanAsk = false
	}
	if pc.Kind == KindText {
		pc.CanAsk = false
	}
	pc.ProactiveReason = s.companionGate(&pc)
	return pc
}

// FormatPrompt builds the serialized text block for the model user message.
func FormatPrompt(pc PromptContext) string {
	var b strings.Builder
	fmt.Fprintf(&b, "schema: strict JSON object\n")
	fmt.Fprintf(&b, "task: %s\n", pc.Task)
	if pc.Task == "continue_story" && pc.LastStoryTurnID != "" {
		fmt.Fprintf(&b, "continue_story_from_turn: %s\n", pc.LastStoryTurnID)
	}
	fmt.Fprintf(&b, "context_budget_chars: %d\n", pc.ContextBudget)
	if len(pc.Scenes) > 0 {
		b.WriteString("recent_visual_scenes (historic observations, not proof of current view):\n")
		for _, scene := range pc.Scenes {
			if scene.Focus != nil {
				fmt.Fprintf(&b, "  - {turn_id:%s, at:%s, observation:%q}\n", scene.ID, formatBeijingTime(scene.AtMS), *scene.Focus)
			}
		}
	}
	if len(pc.Expressions) > 0 {
		b.WriteString("recent_delivered_expression_examples (avoid repeating their phrasing):\n")
		for _, line := range pc.Expressions {
			fmt.Fprintf(&b, "  - %q\n", line)
		}
	}
	fmt.Fprintf(&b, "server_time: %s\n", formatBeijingTime(pc.NowMS))
	if pc.TimeZone != "" {
		fmt.Fprintf(&b, "user_time_zone: %s (presentation context only)\n", pc.TimeZone)
	}
	if pc.FirstSeenMS > 0 {
		fmt.Fprintf(&b, "first_connected: %s\n", formatBeijingTime(pc.FirstSeenMS))
	}
	if pc.LastSeenMS > 0 {
		fmt.Fprintf(&b, "previous_activity: %s\n", formatBeijingTime(pc.LastSeenMS))
	}
	fmt.Fprintf(&b, "kind: %s\n", pc.Kind)
	fmt.Fprintf(&b, "can_ask: %t\n", pc.CanAsk)
	fmt.Fprintf(&b, "companion_mode: %s\nproactive_allowed: %t\n", pc.CompanionMode, pc.ProactiveAllowed)
	if pc.ProactiveAllowed {
		b.WriteString("continue source_id: current_scene (new visible focus only)\n")
		if pc.ProactiveMemoryID != "" {
			fmt.Fprintf(&b, "recall source_id: %q\n", pc.ProactiveMemoryID)
		}
	}
	if pc.Kind == KindAuto {
		fmt.Fprintf(&b, "walk_profile: %s\n", pc.Profile)
		fmt.Fprintf(&b, "auto_speak_allowed: %t\n", pc.SpeakGateOK)
		fmt.Fprintf(&b, "consecutive_unclear_auto_frames: %d\n", pc.UnclearCount)
		fmt.Fprintf(&b, "unclear_grumble_allowed: %t\n", pc.UnclearSpeakOK)
	}
	if pc.PendingWish != nil {
		fmt.Fprintf(&b, "pending_wish: %s (turn_id=%s, expires_at_ms=%d)\n", pc.PendingWish.Text, pc.PendingWish.TurnID, pc.PendingWish.ExpiresAtMS)
	} else {
		fmt.Fprintf(&b, "pending_wish: null\n")
	}
	b.WriteString("history:\n")
	for _, t := range pc.History {
		line := ""
		if t.Line != nil {
			line = *t.Line
		}
		fmt.Fprintf(&b, "  - {id:%s, at:%s, kind:%s, user_text:%q, line:%q, recall_id:%s, assistant_proactive:%t}\n",
			t.ID, formatBeijingTime(t.AtMS), t.Kind, t.Text, line, nullableID(t.RecallID), t.Proactive)
	}
	b.WriteString("memories (only these ids may be cited in recall_id):\n")
	if pc.MemoryConsent {
		for _, m := range pc.Memories {
			key := "null"
			if m.Key != nil {
				key = fmt.Sprintf("%q", *m.Key)
			}
			evidence, _ := json.Marshal(m.Evidence)
			fmt.Fprintf(&b, "  - {id:%s, origin:%s, detail:%q, key:%s, evidence:%s, count:%d, last_at:%s, long_term:%t}\n",
				m.ID, m.Origin, m.Detail, key, evidence, m.Count, formatBeijingTime(m.LastAtMS), m.LongTerm)
		}
	} else {
		b.WriteString("  - none (user declined persistent memory)\n")
	}
	fmt.Fprintf(&b, "current user text: %q\n", pc.UserText)
	if pc.ReplyTo != "" {
		fmt.Fprintf(&b, "reply_to: %s\n", pc.ReplyTo)
	}
	b.WriteString("Output exactly one JSON object: {\"action\":\"speak|silent\",\"reason\":\"new_detail|return|reply|quiet|unclear\",\"line\":string|null,\"focus\":{\"key\":\"[a-z0-9_-]{1,32}\",\"detail\":\"<=32 chars\",\"confidence\":0..1}|null,\"quote\":string|null,\"recall_id\":string|null,\"wish\":string|null,\"initiative\":\"respond|none|continue|recall\",\"source_id\":string|null}. JSON only; no reasoning or markdown.\n")
	b.WriteString("quote must be a verbatim substring of current user text. focus must be null for text-only turns.\n")
	return b.String()
}
