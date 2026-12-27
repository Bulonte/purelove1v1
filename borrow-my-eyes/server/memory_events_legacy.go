package server

import "strings"

// Legacy-clean helper for §4.1/§4.2 merge tests: derives stable event IDs from
// recent memory content without mutating recent state or depending on concurrent
// edits to memory.go.
func legacyPromotionEvents(recent []Memory, limit int) ([]LongRecord, []Memory) {
	existing := make([]LongRecord, 0)
	events := make([]MemoryEvent, 0, len(recent))
	for _, m := range recent {
		if m.LongTerm {
			continue
		}
		if m.Detail == "" || (m.Origin != OriginSeen && m.Origin != OriginSaid && m.Origin != OriginShared) {
			continue
		}
		if m.Origin == OriginSeen {
			if m.Key == nil || CleanFocusDetail(m.Detail) == "" {
				continue
			}
		} else if m.Origin == OriginSaid && !ExplicitPreference(m.Detail) {
			continue
		} else if isTransientText(m.Detail) {
			continue
		}
		ref := m.ID
		if ref == "" {
			ref = stableLegacyMemoryID(m)
		}
		if m.Origin == OriginSaid && len(m.Evidence) > 0 {
			ref = m.Evidence[0]
		}
		if m.Origin == OriginSaid {
			ref = strings.TrimSpace(m.Detail)
		}
		eventID := m.Origin + ":" + stableEventHash(ref, m.Origin, deref(m.Key), strings.TrimSpace(m.Detail))
		e := MemoryEvent{
			EventID: eventID, Kind: m.Origin, Origin: m.Origin, Detail: m.Detail,
			Key: m.Key, Evidence: append([]string(nil), m.Evidence...),
			AtMS: m.LastAtMS, SourceRef: ref,
		}
		if m.Origin == OriginSeen {
			e.Detail = CleanFocusDetail(m.Detail)
		}
		events = append(events, e)
	}
	admitted := AdmitEvents(existing, events, limit, 0)
	promotedRecent := append([]Memory(nil), recent...)
	for i := range promotedRecent {
		if promotedRecent[i].LongTerm {
			continue
		}
		for _, r := range admitted {
			if r.Origin == promotedRecent[i].Origin && strings.EqualFold(r.Detail, promotedRecent[i].Detail) &&
				(r.Origin != OriginSeen || deref(r.Key) == deref(promotedRecent[i].Key)) {
				promotedRecent[i].ID = r.ID
				promotedRecent[i].LongTerm = true
				promotedRecent[i].Evidence = append([]string(nil), r.Evidence...)
				break
			}
		}
	}
	return admitted, promotedRecent
}
