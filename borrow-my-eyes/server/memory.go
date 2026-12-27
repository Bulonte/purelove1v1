package server

import (
	"sort"
	"strings"
	"time"
)

// Memory source rules (§5):
//   - seen: only visible focus with confidence >= 0.75; at most one per key per turn;
//     repeated sightings only probe, never assert a specific object identity.
//   - said: only verbatim contiguous substring of user text; never model-invented.
//   - shared: user explicitly replied to a pending request (reply_to) and has
//     either verbatim user text or visible evidence in this turn.
type TurnInput struct {
	TurnID      string
	Kind        string
	AtMS        int64
	UserText    string
	ReplyTo     string
	HasImage    bool
	Focus       *Focus
	Validated   *Validated
	ActualLine  string
	Pending     *PendingWish
	SampleID    string
	Image       []byte
	Profile     string
	Memories    []Memory
	LongRecords []LongRecord
}

// ApplyMemory updates memories for a committed turn. Returns the recall ID used
// by the line (which must be in the prompt whitelist) or nil.
func ApplyMemory(memories []Memory, in TurnInput) ([]Memory, *string) {
	out := append([]Memory(nil), memories...)
	at := in.AtMS
	focus := in.Focus
	if in.Validated != nil && in.Validated.Focus != nil {
		focus = in.Validated.Focus
	}
	if focus != nil {
		if key, ok := NormalizeKey(focus.Key); ok {
			copied := *focus
			copied.Key = key
			focus = &copied
		}
	}

	// seen: confidence gate + normalized key, at most one per key per turn.
	// Long-term entries are event-sourced separately; short-term sightings of
	// the same category only probe and retain the earliest detail.
	if focus != nil && focus.Confidence >= MinSeenConfidence {
		key := focus.Key
		seen := false
		for i := range out {
			m := &out[i]
			if m.Origin == OriginSeen && m.Key != nil && *m.Key == key {
				if !m.LongTerm {
					m.LastAtMS = at
					m.Count++
				}
				seen = true
				break
			}
		}
		if !seen && in.Kind != KindAuto && strings.TrimSpace(focus.Detail) != "" {
			out = append(out, Memory{
				ID:        stableMemoryEventID(in.TurnID, OriginSeen, key),
				Origin:    OriginSeen,
				Detail:    strings.TrimSpace(focus.Detail),
				Key:       &key,
				Evidence:  []string{in.TurnID},
				LastAtMS:  at,
				Count:     1,
				Line:      in.ActualLine,
				CreatedMS: at,
			})
		}
	}

	// said: exact verbatim substring of this turn's user text only. Short-term
	// window keeps verbatim user phrases; long-term promotion requires explicit
	// preference evidence (§4.2).
	if in.Kind == KindText && in.ReplyTo == "" && strings.TrimSpace(in.UserText) != "" {
		detail := strings.TrimSpace(in.UserText)
		if runeLen(detail) > 40 {
			runes := []rune(detail)
			detail = string(runes[:40])
		}
		out = append(out, Memory{
			ID:        stableMemoryEventID(in.TurnID, OriginSaid, detail),
			Origin:    OriginSaid,
			Detail:    detail,
			Evidence:  []string{in.TurnID},
			LastAtMS:  at,
			Count:     1,
			Line:      in.ActualLine,
			CreatedMS: at,
		})
	}

	// shared: explicit reply_to a pending wish, with user's words or visible evidence.
	if in.ReplyTo != "" && in.Pending != nil && in.Pending.TurnID == in.ReplyTo &&
		(strings.TrimSpace(in.UserText) != "" || focus != nil) {
		detail := strings.TrimSpace(in.UserText)
		if detail == "" && focus != nil {
			detail = focus.Detail
		}
		if runeLen(detail) > 40 {
			detail = string([]rune(detail)[:40])
		}
		evidence := []string{in.Pending.TurnID, in.TurnID}
		out = append(out, Memory{
			ID:        stableMemoryEventID(in.TurnID, OriginShared, detail),
			Origin:    OriginShared,
			Detail:    detail,
			Evidence:  evidence,
			LastAtMS:  at,
			Count:     1,
			Line:      in.ActualLine,
			CreatedMS: at,
		})
	}

	out = pruneMemories(out, in.TurnID)
	if in.Validated != nil {
		return out, in.Validated.RecallID
	}
	return out, nil
}

// pruneMemories caps memory count and drops memories whose evidence no longer
// exists among recent turns (§5: evidence eliminated -> dependent memory removed).
func pruneMemories(memories []Memory, currentTurnID string) []Memory {
	validTurns := make(map[string]bool)
	// Evidence from the committed turn and all recently retained turns is valid.
	// Caller passes currentTurnID; the full recent turn set is applied by
	// PruneMemoriesForTurns after the turn slice has been updated.
	validTurns[currentTurnID] = true
	_ = validTurns
	if len(memories) <= MaxMemories {
		return memories
	}
	// Prefer recent shared > said > repeated > seen, then newest.
	sort.SliceStable(memories, func(i, j int) bool {
		pi, pj := memoryPriority(memories[i]), memoryPriority(memories[j])
		if pi != pj {
			return pi > pj
		}
		return memories[i].LastAtMS > memories[j].LastAtMS
	})
	return memories[:MaxMemories]
}

func memoryPriority(m Memory) int {
	switch m.Origin {
	case OriginShared:
		return 4
	case OriginSaid:
		return 3
	default:
		return 1 + min(m.Count, 2)
	}
}

// PruneMemoriesForTurns removes memories with unsupported evidence once old
// turns roll out of the retained 6-turn window, keeping a bounded short excerpt
// for shared/said memories with explicit provenance.
func PruneMemoriesForTurns(memories []Memory, turns []Turn) []Memory {
	valid := make(map[string]bool, len(turns))
	for _, t := range turns {
		valid[t.ID] = true
	}
	out := make([]Memory, 0, len(memories))
	for _, m := range memories {
		if len(m.Evidence) == 0 {
			continue
		}
		supported := false
		for _, e := range m.Evidence {
			if valid[e] {
				supported = true
				break
			}
		}
		if supported || (m.Origin == OriginShared && runeLen(m.Detail) <= 40) {
			out = append(out, m)
		}
	}
	if len(out) > MaxMemories {
		sort.SliceStable(out, func(i, j int) bool {
			pi, pj := memoryPriority(out[i]), memoryPriority(out[j])
			if pi != pj {
				return pi > pj
			}
			return out[i].LastAtMS > out[j].LastAtMS
		})
		out = out[:MaxMemories]
	}
	return out
}

// MergeLongMemories applies §4.1/§4.2 admission and stable event IDs to the
// recent window and long-term state, keeping IDs consistent across both.
// Pure legacy fixtures (synthetic IDs/details without an admissible event) keep
// backwards-compatible merge behavior; real turns use BuildMemoryEvents +
// CommitMemoryEvents for incremental transactional writes.
func MergeLongMemories(old, recent []Memory) []Memory {
	return mergeLongMemories(old, recent, longMemoryLimit(""))
}

func firstString(values []string, fallback string) string {
	if len(values) > 0 && values[0] != "" {
		return values[0]
	}
	return fallback
}

func stableMemoryEventID(turnID, origin, detail string) string {
	return "m" + stableEventHash(turnID, origin, detail)
}

func stableLegacyMemoryID(m Memory) string {
	return "m" + stableEventHash(m.Origin, deref(m.Key), m.Detail)
}

func mergeLongMemories(old, recent []Memory, limit int) []Memory {
	out := append([]Memory(nil), old...)
	for i := range recent {
		if recent[i].ID == "" {
			recent[i].ID = stableLegacyMemoryID(recent[i])
		}
	}
	for ci := range recent {
		candidate := recent[ci]
		if candidate.Origin != OriginSaid && candidate.Origin != OriginShared && candidate.Origin != OriginSeen {
			continue
		}
		if candidate.Detail == "" {
			continue
		}
		in := TurnInput{
			TurnID:    firstString(candidate.Evidence, "recent-"+candidate.ID),
			Kind:      KindText,
			AtMS:      candidate.LastAtMS,
			UserText:  candidate.Detail,
			Validated: &Validated{},
		}
		switch candidate.Origin {
		case OriginSeen:
			if candidate.Key == nil {
				continue
			}
			in.Kind = KindManual
			in.UserText = ""
			in.Validated.Focus = &Focus{Key: *candidate.Key, Detail: candidate.Detail, Confidence: MinSeenConfidence}
		case OriginSaid, OriginShared:
			if candidate.Origin == OriginShared && len(candidate.Evidence) > 0 {
				in.ReplyTo = candidate.Evidence[0]
				in.Pending = &PendingWish{TurnID: in.ReplyTo}
			}
		}
		evts := BuildMemoryEvents(in, recent, out, nil, candidate.LastAtMS)
		event := MemoryEvent{}
		clean := CleanFocusDetail(candidate.Detail)
		if candidate.Origin != OriginSeen {
			clean = strings.TrimSpace(candidate.Detail)
		}
		for _, e := range evts {
			if e.Origin == candidate.Origin && strings.EqualFold(e.Detail, clean) {
				event = e
				break
			}
		}
		found := false
		for i := range out {
			m := &out[i]
			if event.EventID != "" && m.ID == event.EventID {
				m.LastAtMS = candidate.LastAtMS
				m.Count++
				recent[ci].ID = m.ID
				found = true
				break
			}
			if candidate.Origin == OriginSeen && m.Origin == OriginSeen && m.Key != nil && candidate.Key != nil && *m.Key == *candidate.Key {
				m.LastAtMS = candidate.LastAtMS
				m.Count++
				recent[ci].ID = m.ID
				found = true
				break
			}
			if candidate.Origin != OriginSeen && m.Origin == candidate.Origin && strings.EqualFold(m.Detail, candidate.Detail) {
				m.LastAtMS = candidate.LastAtMS
				m.Count++
				recent[ci].ID = m.ID
				found = true
				break
			}
		}
		if found {
			recent[ci].LongTerm = true
			continue
		}
		if event.EventID != "" && isAdmissibleEvent(event) {
			candidate.ID = event.EventID
			candidate.Detail = event.Detail
			candidate.Evidence = append([]string(nil), event.Evidence...)
		} else {
			candidate.ID = stableLegacyMemoryID(candidate)
			candidate.Evidence = nil
		}
		candidate.LongTerm = true
		candidate.Line = ""
		candidate.CreatedMS = candidate.LastAtMS
		recent[ci].ID = candidate.ID
		recent[ci].LongTerm = true
		out = append(out, candidate)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastAtMS > out[j].LastAtMS })
	if limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// SelectMemories picks at most 3 memories for the prompt: relevant replies,
// user's own words, recently repeated focus, then recency (§5).
func SelectMemories(memories []Memory, keys []string, line *string) []Memory {
	return selectMemoriesAt(memories, keys, line, time.Now().UnixMilli())
}

func selectMemoriesAt(memories []Memory, keys []string, line *string, nowMS int64) []Memory {
	if len(memories) == 0 {
		return nil
	}
	keySet := make(map[string]bool, len(keys))
	for _, k := range keys {
		if nk, ok := NormalizeKey(k); ok {
			keySet[nk] = true
		}
	}
	lineText := ""
	if line != nil {
		lineText = strings.ToLower(*line)
	}
	seenID := make(map[string]bool)
	seenContent := make(map[string]bool)
	unique := make([]Memory, 0, len(memories))
	for _, m := range memories {
		if m.ID == "" || m.Detail == "" {
			continue
		}
		if seenID[m.ID] {
			continue
		}
		fingerprint := m.Origin + "|" + strings.ToLower(strings.TrimSpace(m.Detail))
		if seenContent[fingerprint] {
			continue
		}
		seenID[m.ID] = true
		seenContent[fingerprint] = true
		unique = append(unique, m)
	}
	sort.SliceStable(unique, func(i, j int) bool {
		return memoryScore(unique[i], keySet, lineText, nowMS) > memoryScore(unique[j], keySet, lineText, nowMS)
	})
	if len(unique) > 3 {
		unique = unique[:3]
	}
	return unique
}

func memoryScore(m Memory, keySet map[string]bool, lineText string, nowMS int64) float64 {
	score := 0.0
	switch m.Origin {
	case OriginShared:
		score += 6
	case OriginSaid:
		score += 4
	case OriginSeen:
		score += 2 + float64(min(m.Count, 3))
	}
	if m.Key != nil && keySet[*m.Key] {
		score += 5
	}
	if lineText != "" && strings.Contains(lineText, strings.ToLower(m.Detail)) {
		score += 3
	}
	age := float64(nowMS-m.LastAtMS) / 60000.0
	if age < 0 {
		age = 0
	}
	return score - age*0.1
}

// BuildRecap chooses the most recent shared > said > seen items (max two),
// together with the actual line sent at the time. No fabricated summary.
func BuildRecap(memories []Memory) []RecapItem {
	candidates := make([]Memory, 0, len(memories))
	for _, m := range memories {
		if m.Detail == "" || m.Line == "" {
			continue
		}
		candidates = append(candidates, m)
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		pi, pj := memoryPriority(candidates[i]), memoryPriority(candidates[j])
		if pi != pj {
			return pi > pj
		}
		return candidates[i].CreatedMS > candidates[j].CreatedMS
	})
	if len(candidates) > 2 {
		candidates = candidates[:2]
	}
	items := make([]RecapItem, 0, len(candidates))
	for _, m := range candidates {
		items = append(items, RecapItem{Detail: m.Detail, Line: m.Line})
	}
	return items
}
