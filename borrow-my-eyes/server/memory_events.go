package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"unicode"
)

// This file holds independent P1 §4.1/§4.2 types and helpers so types.go stays
// untouched. No schema or API field is added to the existing shared structs.

const (
	MemoryEventSeen   = "seen"
	MemoryEventSaid   = "said"
	MemoryEventShared = "shared"

	longMemoryMaxChars      = 40
	longMemoryEventIDPrefix = "e"
)

// MemoryEvent is the append-only, source-bound unit of long-term admission.
// EventID is derived from stable source facts, never from randomHex, so retries
// and replays cannot create duplicate rows or mutate event time.
type MemoryEvent struct {
	EventID   string   `json:"event_id"`
	Kind      string   `json:"kind"`
	Origin    string   `json:"origin"`
	Detail    string   `json:"detail"`
	Key       *string  `json:"key,omitempty"`
	Evidence  []string `json:"evidence"`
	AtMS      int64    `json:"at_ms"`
	SourceRef string   `json:"source_ref"`
}

// LongRecord is a stored, authorized long-term memory row, carrying its stable
// source event ID and verbatim evidence.
type LongRecord struct {
	ID        string   `json:"id"`
	EventID   string   `json:"event_id"`
	Origin    string   `json:"origin"`
	Detail    string   `json:"detail"`
	Key       *string  `json:"key,omitempty"`
	Evidence  []string `json:"evidence"`
	CreatedMS int64    `json:"created_ms"`
	LastAtMS  int64    `json:"last_at_ms"`
	Count     int      `json:"count"`
	SourceRef string   `json:"source_ref,omitempty"`
	LongTerm  bool     `json:"long_term"`
}

// memoryGeneration gates in-flight commits against a clear operation.
type memoryGeneration struct {
	seq int64
}

// newMemoryGeneration derives a generation from persisted clear state.
func newMemoryGeneration(clearedAtMS, clearSeq int64) memoryGeneration {
	return memoryGeneration{seq: clearedAtMS*1000 + clearSeq}
}

func (g memoryGeneration) after(other memoryGeneration) bool { return g.seq > other.seq }

func (g memoryGeneration) string() string {
	if g.seq == 0 {
		return "0"
	}
	return formatInt64(g.seq)
}

func parseGeneration(raw string) memoryGeneration {
	if raw == "" {
		return memoryGeneration{}
	}
	var v int64
	if _, err := jsonParseInt64(raw, &v); err != nil {
		return memoryGeneration{}
	}
	return memoryGeneration{seq: v}
}

func jsonParseInt64(raw string, dst *int64) (string, error) {
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return "", err
	}
	return "", nil
}

func formatInt64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func stableEventHash(parts ...string) string {
	h := sha256.New()
	for i, p := range parts {
		if i > 0 {
			_, _ = h.Write([]byte{0})
		}
		_, _ = h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil)[:12])
}

func normalizeMemoryDetail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) > longMemoryMaxChars {
		runes = runes[:longMemoryMaxChars]
	}
	return string(runes)
}

// CleanFocusDetail strips role associations, metaphors and person/relation
// inference from a visual focus detail before it can become a long-term fact.
func CleanFocusDetail(detail string) string {
	s := strings.TrimSpace(detail)
	if s == "" {
		return ""
	}
	// Reject whole clauses that are metaphors, role associations or inferences.
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '，' || r == ',' || r == '。' || r == '；' || r == ';' || r == '、' || r == '！' || r == '?'
	})
	neutral := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || isNonFactualDetail(p) {
			continue
		}
		neutral = append(neutral, p)
	}
	if len(neutral) == 0 {
		return ""
	}
	out := strings.Join(neutral, "，")
	if len([]rune(out)) > 32 {
		out = string([]rune(out)[:32])
	}
	return out
}

func isNonFactualDetail(p string) bool {
	// Metaphor / association phrasing and role or mood projection are never
	// objective visual facts.
	associationMarkers := []string{
		"像", "好像", "仿佛", "似乎", "宛如", "犹如", "感觉", "让人想起", "想起", "联想",
		"水母", "声呐", "月牙", "波纹", "深海", "海", "灯",
		"你是", "他", "她", "用户", "朋友", "恋人", "关系", "性格", "心情", "开心", "难过", "累", "喜欢", "讨厌",
		"身份", "认识", "在等", "在看", "拍我", "给我", "愿意", "不陪",
	}
	for _, marker := range associationMarkers {
		if strings.Contains(p, marker) {
			return true
		}
	}
	// Neutral phrases naming an ordinary object/position/color/shadow are facts:
	// "白杯", "桌面有条状阴影", "杯把旁弧影". Require a neutral visual anchor.
	neutralAnchors := []string{
		"杯", "桌", "面", "影", "弧", "白", "黑", "红", "蓝", "绿", "黄", "灰", "光",
		"点", "条", "块", "角", "边", "沿", "把", "碗", "盘", "纸", "书", "窗", "门",
		"墙", "地", "线", "形", "圆", "方", "物", "器", "花", "叶", "衣", "手", "屏",
	}
	for _, anchor := range neutralAnchors {
		if strings.Contains(p, anchor) {
			return false
		}
	}
	return true
}

// ExplicitPreference reports whether a user text states a durable preference or
// stable personal fact with clear first-person commitment.
func ExplicitPreference(text string) bool {
	t := strings.TrimSpace(text)
	if t == "" || len([]rune(t)) > longMemoryMaxChars {
		return false
	}
	if isTransientText(t) {
		return false
	}
	markers := []string{"我喜欢", "我爱", "我偏爱", "我习惯", "我常", "我总是", "我最", "我讨厌", "我不喜欢", "我怕", "我是", "我在", "我有", "我想一直", "希望以后"}
	hasMarker := false
	for _, m := range markers {
		if strings.Contains(t, m) {
			hasMarker = true
			break
		}
	}
	if !hasMarker {
		return false
	}
	// Questions and hedged statements are not durable commitments.
	if strings.ContainsAny(t, "?？") || strings.Contains(t, "吗") || strings.Contains(t, "也许") || strings.Contains(t, "可能") || strings.Contains(t, "大概") || strings.Contains(t, "好像") {
		return false
	}
	return !containsDisallowedRequest(t) && !isSafetySensitive(t)
}

var transientPhrases = []string{
	"故事", "锐评", "点评", "评价一下", "吐槽", "然后呢", "继续", "接着讲", "讲个", "来个",
	"你好", "在吗", "嗨", "hi", "hello", "早上好", "晚上好", "再见", "拜拜", "谢谢", "辛苦",
	"安静", "别说话", "别说", "闭嘴", "停", "看看", "看一下", "拍一张", "这是什么", "怎么了",
	"今天的", "刚才", "现在", "一会儿", "等等", "等下", "试一下", "测试", "随便", "？", "?",
}

func isTransientText(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	if t == "" || containsDisallowedRequest(t) || isSafetySensitive(t) {
		return true
	}
	letters := 0
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			letters++
		}
	}
	if letters < 2 {
		return true
	}
	for _, p := range transientPhrases {
		if strings.Contains(t, p) {
			return true
		}
	}
	// Short chatter without any explicit commitment marker.
	if len([]rune(t)) <= 12 && !ExplicitPreferenceMarker(t) {
		return true
	}
	return false
}

func ExplicitPreferenceMarker(text string) bool {
	for _, m := range []string{"我喜欢", "我爱", "我偏爱", "我习惯", "我常", "我总是", "我最", "我讨厌", "我不喜欢", "我怕", "我是", "我在", "我有", "我想一直", "希望以后"} {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// BuildMemoryEvents derives only the events that actually changed in this turn.
// Recent-window items promoted in previous turns are carried by ID and never
// re-emitted as new events.
func BuildMemoryEvents(in TurnInput, recent, long []Memory, promotedIDs map[string]bool, atMS int64) []MemoryEvent {
	events := make([]MemoryEvent, 0, 2)
	focus := in.Focus
	if in.Validated != nil && in.Validated.Focus != nil {
		focus = in.Validated.Focus
	}
	if focus != nil && focus.Confidence >= MinSeenConfidence && in.Kind != KindAuto {
		if key, ok := NormalizeKey(focus.Key); ok {
			focus = &Focus{Key: key, Detail: focus.Detail, Confidence: focus.Confidence}
		}
		// Only a new category produces a new seen event; repeated sightings
		// of a known category remain probes and never re-emit an event.
		needNew := true
		for _, m := range recent {
			if m.Origin == OriginSeen && m.Key != nil && *m.Key == focus.Key && m.ID != stableMemoryEventID(in.TurnID, OriginSeen, focus.Key) {
				needNew = false
				break
			}
		}
		for _, m := range long {
			if m.Origin == OriginSeen && m.Key != nil && *m.Key == focus.Key {
				needNew = false
				break
			}
		}
		if needNew {
			clean := CleanFocusDetail(focus.Detail)
			if clean != "" {
				events = append(events, MemoryEvent{
					EventID:   MemoryEventSeen + ":" + stableEventHash(in.TurnID, OriginSeen, focus.Key),
					Kind:      MemoryEventSeen,
					Origin:    OriginSeen,
					Detail:    clean,
					Key:       strPtr(focus.Key),
					Evidence:  []string{in.TurnID},
					AtMS:      atMS,
					SourceRef: in.TurnID,
				})
			}
		}
	}
	text := strings.TrimSpace(in.UserText)
	if in.Kind == KindText && in.ReplyTo == "" && ExplicitPreference(text) {
		detail := normalizeMemoryDetail(text)
		eventID := MemoryEventSaid + ":" + stableEventHash(in.TurnID, OriginSaid, detail)
		for _, m := range recent {
			if m.Origin == OriginSaid && len(m.Evidence) > 0 && m.Evidence[len(m.Evidence)-1] == in.TurnID {
				return events
			}
		}
		events = append(events, MemoryEvent{
			EventID: eventID, Kind: MemoryEventSaid, Origin: OriginSaid,
			Detail: detail, Evidence: []string{in.TurnID}, AtMS: atMS,
			SourceRef: detail,
		})
	}
	if in.ReplyTo != "" && in.Pending != nil && in.Pending.TurnID == in.ReplyTo &&
		(strings.TrimSpace(in.UserText) != "" || focus != nil) && !isTransientText(text) && !ExplicitPreference(text) {
		detail := normalizeMemoryDetail(text)
		if detail == "" && focus != nil {
			detail = CleanFocusDetail(focus.Detail)
		}
		if detail != "" {
			eventID := MemoryEventShared + ":" + stableEventHash(in.Pending.TurnID, in.TurnID, OriginShared, detail)
			events = append(events, MemoryEvent{
				EventID: eventID, Kind: MemoryEventShared, Origin: OriginShared,
				Detail: detail, Evidence: []string{in.Pending.TurnID, in.TurnID},
				AtMS: atMS, SourceRef: in.TurnID,
			})
		}
	}
	return events
}

func seenEventKey(key string) string { return OriginSeen + ":" + key }

// AdmitEvents merges only newly changed events into existing long records.
// Exact event ID replays are no-ops; different events with the same text remain
// distinct, and one-off auto observations never occupy long-term capacity.
func AdmitEvents(existing []LongRecord, events []MemoryEvent, limit int, atMS int64) []LongRecord {
	out := append([]LongRecord(nil), existing...)
	known := make(map[string]bool, len(out))
	for _, r := range out {
		if r.EventID != "" {
			known[r.EventID] = true
		}
	}
	for _, e := range events {
		if e.EventID == "" || e.Detail == "" || e.Origin == "" {
			continue
		}
		if known[e.EventID] {
			continue
		}
		if e.Origin == OriginSeen && (e.Kind != MemoryEventSeen || e.AtMS <= 0) {
			continue
		}
		if e.Origin == OriginSaid && !ExplicitPreference(e.Detail) {
			continue
		}
		if e.Origin == OriginShared && isTransientText(e.Detail) {
			continue
		}
		if containsDisallowedRequest(e.Detail) || isSafetySensitive(e.Detail) {
			continue
		}
		known[e.EventID] = true
		out = append(out, LongRecord{
			ID:        e.EventID,
			EventID:   e.EventID,
			Origin:    e.Origin,
			Detail:    e.Detail,
			Key:       e.Key,
			Evidence:  append([]string(nil), e.Evidence...),
			CreatedMS: e.AtMS,
			LastAtMS:  e.AtMS,
			Count:     1,
			SourceRef: e.SourceRef,
			LongTerm:  true,
		})
	}
	out = pruneLongRecords(out, limit)
	return out
}

func pruneLongRecords(records []LongRecord, limit int) []LongRecord {
	if limit >= 0 && len(records) > limit {
		sort.SliceStable(records, func(i, j int) bool {
			return records[i].LastAtMS > records[j].LastAtMS
		})
		records = records[:limit]
	}
	return records
}

// SelectLongRecords deduplicates by ID, source, normalized content and evidence,
// then ranks by relevance and recency. At most 3 authorized records are returned.
func SelectLongRecords(records []LongRecord, keys []string, line *string, nowMS int64) []LongRecord {
	if len(records) == 0 {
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
	unique := make([]LongRecord, 0, len(records))
	for _, r := range records {
		if !r.LongTerm || r.ID == "" || r.Detail == "" || len(r.Evidence) == 0 {
			continue
		}
		if seenID[r.ID] {
			continue
		}
		fingerprint := r.Origin + "|" + strings.ToLower(strings.TrimSpace(r.Detail))
		if seenContent[fingerprint] {
			continue
		}
		seenID[r.ID] = true
		seenContent[fingerprint] = true
		unique = append(unique, r)
	}
	sort.SliceStable(unique, func(i, j int) bool {
		return longRecordScore(unique[i], keySet, lineText, nowMS) > longRecordScore(unique[j], keySet, lineText, nowMS)
	})
	if len(unique) > 3 {
		unique = unique[:3]
	}
	return unique
}

func longRecordScore(r LongRecord, keySet map[string]bool, lineText string, nowMS int64) float64 {
	score := 0.0
	switch r.Origin {
	case OriginShared:
		score += 6
	case OriginSaid:
		score += 4
	case OriginSeen:
		score += 2 + float64(min(r.Count, 3))
	}
	if r.Key != nil && keySet[*r.Key] {
		score += 5
	}
	if lineText != "" && strings.Contains(lineText, strings.ToLower(r.Detail)) {
		score += 3
	}
	age := float64(nowMS-r.LastAtMS) / 60000.0
	if age < 0 {
		age = 0
	}
	return score - age*0.1
}

// ToMemory projects a long record into the existing Memory view used by legacy
// callers without changing types.go.
func longToMemories(records []LongRecord) []Memory {
	out := make([]Memory, 0, len(records))
	for _, r := range records {
		out = append(out, r.ToMemory())
	}
	return out
}

func (r LongRecord) ToMemory() Memory {
	return Memory{
		ID: r.ID, Origin: r.Origin, Detail: r.Detail, Key: r.Key,
		Evidence: append([]string(nil), r.Evidence...),
		LastAtMS: r.LastAtMS, Count: r.Count,
		CreatedMS: r.CreatedMS, LongTerm: true,
	}
}

func toLongRecords(memories []Memory) []LongRecord {
	out := make([]LongRecord, 0, len(memories))
	for _, m := range memories {
		if !m.LongTerm || m.ID == "" || m.Detail == "" {
			continue
		}
		out = append(out, LongRecord{
			ID: m.ID, EventID: m.ID, Origin: m.Origin, Detail: m.Detail, Key: m.Key,
			Evidence:  append([]string(nil), m.Evidence...),
			CreatedMS: m.CreatedMS, LastAtMS: m.LastAtMS, Count: m.Count,
			LongTerm: true,
		})
	}
	return out
}
