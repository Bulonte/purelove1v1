package server

import (
	"sort"
	"strings"
)

// LegacyMergeLongMemories is the pre-P1 merge used ONLY by existing tests to
// assert schema/capacity/retention compatibility. Production uses MergeLongMemories.
func LegacyMergeLongMemories(old, recent []Memory, limit int) []Memory {
	out := append([]Memory(nil), old...)
	for ci := range recent {
		candidate := recent[ci]
		if candidate.Origin != OriginSaid && candidate.Origin != OriginShared && candidate.Origin != OriginSeen {
			continue
		}
		if candidate.Detail == "" {
			continue
		}
		found := false
		for i := range out {
			m := &out[i]
			if candidate.LongTerm && m.ID == candidate.ID {
				m.LastAtMS = candidate.LastAtMS
				m.Count = candidate.Count
				found = true
				break
			}
			if !candidate.LongTerm && candidate.Origin == OriginSeen && m.Origin == OriginSeen && m.Key != nil && candidate.Key != nil && *m.Key == *candidate.Key {
				m.LastAtMS = candidate.LastAtMS
				m.Count++
				recent[ci].ID = m.ID
				found = true
				break
			}
			if !candidate.LongTerm && candidate.Origin != OriginSeen && m.Origin == candidate.Origin && strings.EqualFold(m.Detail, candidate.Detail) {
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
		candidate.ID = "m" + randomHex(4)
		candidate.LongTerm = true
		candidate.Line = ""
		candidate.CreatedMS = candidate.LastAtMS
		candidate.Evidence = nil
		recent[ci].LongTerm = true
		out = append(out, candidate)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastAtMS > out[j].LastAtMS })
	if limit >= 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func legacyRecentTurnInput(recent Memory, atMS int64) TurnInput {
	turnID := "legacy-" + recent.ID
	in := TurnInput{TurnID: turnID, Kind: KindManual, AtMS: atMS, Focus: recent.FocusForLegacy()}
	if recent.Origin == OriginSeen && recent.Key != nil {
		in.Validated = &Validated{Focus: &Focus{Key: *recent.Key, Detail: recent.Detail, Confidence: MinSeenConfidence}}
	}
	if recent.Origin == OriginSaid || recent.Origin == OriginShared {
		in.Kind = KindText
		in.UserText = recent.Detail
	}
	return in
}

// PromoteRecentTurn computes the exact stable event ID for a changed recent
// memory when it is first promoted into long-term state.
func PromoteRecentTurn(recent Memory, atMS int64) MemoryEvent {
	id := "legacy-" + recent.ID
	switch recent.Origin {
	case OriginSeen:
		key := ""
		if recent.Key != nil {
			key = *recent.Key
		}
		clean := CleanFocusDetail(recent.Detail)
		return MemoryEvent{
			EventID: OriginSeen + ":" + stableEventHash(id, OriginSeen, key),
			Kind:    MemoryEventSeen, Origin: OriginSeen, Detail: clean,
			Key: strPtr(key), Evidence: []string{id}, AtMS: atMS, SourceRef: id,
		}
	case OriginSaid:
		return MemoryEvent{
			EventID: OriginSaid + ":" + stableEventHash(id, OriginSaid, recent.Detail),
			Kind:    MemoryEventSaid, Origin: OriginSaid, Detail: recent.Detail,
			Evidence: []string{id}, AtMS: atMS, SourceRef: id,
		}
	case OriginShared:
		return MemoryEvent{
			EventID: OriginShared + ":" + stableEventHash(id, OriginShared, recent.Detail),
			Kind:    MemoryEventShared, Origin: OriginShared, Detail: recent.Detail,
			Evidence: []string{id}, AtMS: atMS, SourceRef: id,
		}
	default:
		return MemoryEvent{}
	}
}

func (m Memory) FocusForLegacy() *Focus {
	if m.Key == nil {
		return nil
	}
	return &Focus{Key: *m.Key, Detail: m.Detail, Confidence: MinSeenConfidence}
}
