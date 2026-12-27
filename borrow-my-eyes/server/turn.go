package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type TurnRequest struct {
	Kind                        string
	Version                     int
	Text                        string
	ReplyTo                     string
	SampleID                    string
	WalkProfile                 string
	CompanionMode, CompanionRun string
	Image                       []byte
	TurnID                      string
	AtMS                        int64
	Pending                     *PendingWish
}

func parseTurnRequest(w http.ResponseWriter, r *http.Request, mode string) (*TurnRequest, error) {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "multipart/form-data" {
		return nil, errBadMediaType
	}
	r.Body = http.MaxBytesReader(w, r.Body, MaxRequestBytes)
	mr, err := r.MultipartReader()
	if err != nil {
		return nil, errBadMediaType
	}
	in := &TurnRequest{}
	vs := ""
	profileCount := 0
	for {
		p, e := mr.NextPart()
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			var mbe *http.MaxBytesError
			if errors.As(e, &mbe) {
				return nil, errPayloadTooBig
			}
			return nil, errBadRequest
		}
		switch p.FormName() {
		case "kind":
			in.Kind, err = readSmallText(p, 32)
		case "version":
			vs, err = readSmallText(p, 32)
		case "text":
			in.Text, err = readSmallText(p, MaxTextRunes*4+16)
		case "reply_to":
			in.ReplyTo, err = readSmallText(p, 64)
		case "sample_id":
			in.SampleID, err = readSmallText(p, 32)
		case "companion_mode":
			if in.CompanionMode != "" {
				return nil, errBadRequest
			}
			in.CompanionMode, err = readSmallText(p, 16)
			if in.CompanionMode != companionQuiet && in.CompanionMode != companionNatural {
				return nil, errBadRequest
			}
		case "companion_run":
			if in.CompanionRun != "" {
				return nil, errBadRequest
			}
			in.CompanionRun, err = readSmallText(p, 32)
			if !isValidRequestID(in.CompanionRun) {
				return nil, errBadRequest
			}
		case "walk_profile":
			profileCount++
			in.WalkProfile, err = readSmallText(p, WalkMaxProfileLen)
		case "image":
			in.Image, err = io.ReadAll(io.LimitReader(p, MaxImageBytes+1))
			if len(in.Image) > MaxImageBytes {
				err = errPayloadTooBig
			}
		default:
			_, _ = io.Copy(io.Discard, io.LimitReader(p, 4096))
		}
		_ = p.Close()
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return nil, errPayloadTooBig
			}
			return nil, err
		}
	}
	in.Version, err = strconv.Atoi(strings.TrimSpace(vs))
	if err != nil || in.Version < 0 || runeLen(in.Text) > MaxTextRunes {
		return nil, errBadRequest
	}
	if in.Kind != KindAuto && (in.CompanionMode != "" || in.CompanionRun != "") {
		return nil, errBadRequest
	}
	if in.Kind == KindAuto && (in.CompanionMode == "") != (in.CompanionRun == "") {
		return nil, errBadRequest
	}
	if in.Kind == KindAuto && in.CompanionMode == "" {
		in.CompanionMode = companionQuiet
	}
	in.Text = strings.TrimSpace(in.Text)
	in.ReplyTo = strings.TrimSpace(in.ReplyTo)
	in.SampleID = strings.TrimSpace(in.SampleID)
	if profileCount > 1 || in.WalkProfile != "" {
		if profileCount > 1 {
			return nil, errBadRequest
		}
		if _, ok := validWalkProfile(in.WalkProfile); !ok {
			return nil, errBadRequest
		}
		if in.Kind != KindAuto {
			return nil, errBadRequest
		}
	} else {
		in.WalkProfile = WalkDefaultProfile
	}
	switch in.Kind {
	case KindManual, KindAuto:
		if len(in.Image) == 0 {
			return nil, errBadRequest
		}
		in.Image, err = DecodeJPEG(in.Image)
		if err != nil {
			if errors.Is(err, errImageTooLarge) {
				return nil, errPayloadTooBig
			}
			return nil, errBadMediaType
		}
	case KindText:
		if in.Text == "" || len(in.Image) > 0 || in.SampleID != "" {
			return nil, errBadRequest
		}
	case KindSample:
		if mode != ModeDemo || len(in.Image) > 0 {
			return nil, errBadRequest
		}
		switch in.SampleID {
		case "cup", "desk", "turned":
		default:
			return nil, errBadRequest
		}
	default:
		return nil, errBadRequest
	}
	return in, nil
}

func readSmallText(p *multipart.Part, max int64) (string, error) {
	b, e := io.ReadAll(io.LimitReader(p, max+1))
	if e != nil {
		return "", e
	}
	if int64(len(b)) > max {
		return "", errPayloadTooBig
	}
	return string(b), nil
}

func payloadHash(in *TurnRequest) string {
	h := sha256.New()
	_, _ = h.Write([]byte(in.Kind + "|" + strconv.Itoa(in.Version) + "|" + in.Text + "|" + in.ReplyTo + "|" + in.SampleID + "|" + in.WalkProfile + "|" + in.CompanionMode + "|" + in.CompanionRun + "|"))
	_, _ = h.Write(in.Image)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

// HandleTurn implements §6 concurrency contract.
func (m *Manager) HandleTurn(w http.ResponseWriter, r *http.Request, id string) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, id, errUnauthorized, "会话凭证无效或已过期", false, 0, "")
		return
	}
	in, err := parseTurnRequest(w, r, s.Mode)
	if err != nil {
		statusMsg := "请求字段无效"
		switch {
		case errors.Is(err, errPayloadTooBig):
			statusMsg = "内容超限"
		case errors.Is(err, errBadMediaType):
			statusMsg = "仅接受 JPEG 图片"
		}
		writeAPIError(w, id, err, statusMsg, false, 0, "")
		return
	}
	hash := payloadHash(in)
	at := m.nowMS()

	// Phase 1: under session lock check idempotence, status, version, budget;
	// reserve the single in-flight slot and take an immutable snapshot.
	s.mu.Lock()
	if s.Status != StatusActive {
		s.mu.Unlock()
		writeAPIError(w, id, errEnded, "会话已结束", false, 0, "")
		return
	}
	if old, exists := s.Idempotence[id]; exists {
		s.mu.Unlock()
		if old.PayloadHash != hash {
			writeAPIError(w, id, errConflict, "幂等 ID 载荷冲突", false, 0, "")
		} else {
			writeJSON(w, http.StatusOK, old)
		}
		return
	}
	if s.Inflight != nil {
		s.mu.Unlock()
		writeAPIError(w, id, errBusy, "上一轮仍在处理", true, 1, "")
		return
	}
	if in.Version != s.Version {
		s.mu.Unlock()
		writeAPIError(w, id, errConflict, "版本冲突，请重新读取会话", false, 0, "")
		return
	}
	budget := s.CheckBudget(in.Kind, in.WalkProfile, at)
	if !budget.Allowed {
		s.mu.Unlock()
		switch budget.Reason {
		case LimitReasonExhausted:
			writeAPIError(w, id, errRateLimited, "本局调用预算已用尽", false, 0, LimitReasonExhausted)
		case LimitReasonManualReserve:
			writeAPIErrorWithWait(w, id, errRateLimited, "同行已暂停，剩余次数留给你手动分享", true, budget.Reason, budget.RetryMS)
		default:
			writeAPIErrorWithWait(w, id, errRateLimited, "发送过于频繁", true, budget.Reason, budget.RetryMS)
		}
		return
	}
	if in.Kind == KindAuto && in.CompanionRun != "" && !s.companion.bind(in.CompanionRun, in.CompanionMode) {
		s.mu.Unlock()
		writeAPIError(w, id, errConflict, "同行档位已固定，请停止后重新开启", false, 0, "")
		return
	}
	turnID := "t" + randomHex(6)
	in.TurnID = turnID
	in.AtMS = at
	in.Pending = cloneWish(s.PendingWish)
	pc := s.BuildPromptContext(TurnInput{
		TurnID: turnID, Kind: in.Kind, AtMS: at, UserText: in.Text,
		ReplyTo: in.ReplyTo, HasImage: len(in.Image) > 0,
		SampleID: in.SampleID, Image: in.Image, Profile: in.WalkProfile,
	}, at)
	allowRecall := make(map[string]bool, len(pc.RecallIDs))
	for _, mid := range pc.RecallIDs {
		allowRecall[mid] = true
	}
	if in.Kind == KindAuto {
		if s.companion.candidates == nil {
			s.companion.candidates = make(map[string]int)
		}
		s.companion.candidates[pc.ProactiveReason]++
	}
	s.ReserveCall(in.Kind, at)
	s.LastActiveMS = at
	ctx, cancel := context.WithTimeout(r.Context(), UpstreamTimeout)
	s.Inflight = &Inflight{ID: id, Hash: hash, Cancel: cancel, Kind: in.Kind, Version: in.Version}
	memories := append(append([]Memory(nil), s.Memories...), s.LongMemories...)
	pending := cloneWish(s.PendingWish)
	s.mu.Unlock()
	defer cancel()

	// Phase 2: call provider without holding the session lock.
	decision, err := m.provider.Decide(ctx, pc, TurnInput{
		TurnID: turnID, Kind: in.Kind, AtMS: at, UserText: in.Text,
		ReplyTo: in.ReplyTo, HasImage: len(in.Image) > 0,
		SampleID: in.SampleID, Image: in.Image,
	})
	if err != nil {
		s.mu.Lock()
		if s.Inflight != nil && s.Inflight.ID == id {
			s.Inflight = nil
		}
		s.mu.Unlock()
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			writeAPIError(w, id, errModelTimeout, "这一眼没传好：上游超时", true, 0, "")
			return
		}
		var se *upstreamStatusError
		if errors.As(err, &se) && se.status == http.StatusTooManyRequests {
			writeAPIError(w, id, errRateLimited, "上游限流", true, 5, LimitReasonUpstream)
			return
		}
		writeAPIError(w, id, errModelFailure, "这一眼没传好", true, 0, "")
		return
	}

	vc := ValidationContext{
		CompanionMode: pc.CompanionMode, ProactiveAllowed: pc.ProactiveAllowed, ProactiveMemoryID: pc.ProactiveMemoryID,
		Kind: in.Kind, Task: pc.Task, UserText: pc.UserText, Expressions: pc.Expressions,
		HasImage: len(in.Image) > 0, HasSample: in.Kind == KindSample,
		AllowedRecall: allowRecall, CanAsk: pc.CanAsk, UnclearCount: pc.UnclearCount, UnclearSpeakOK: pc.UnclearSpeakOK,
		HasPendingWish: pending != nil, SpeakGateOK: pc.SpeakGateOK,
		NewDetail: determineNewDetail(memories, decision.Focus, pending),
	}
	valid, err := ValidateDecisionForContext(decision, vc)
	if err != nil {
		s.mu.Lock()
		if s.Inflight != nil && s.Inflight.ID == id {
			s.Inflight = nil
		}
		s.mu.Unlock()
		writeAPIError(w, id, errModelFailure, "模型返回无效内容", true, 0, "")
		return
	}

	// Phase 3: re-lock; commit only if active, version and ID still match, and context is alive.
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Status != StatusActive || s.Version != in.Version ||
		s.Inflight == nil || s.Inflight.ID != id || s.Inflight.Hash != hash ||
		ctx.Err() != nil || r.Context().Err() != nil {
		if s.Inflight != nil && s.Inflight.ID == id {
			s.Inflight = nil
		}
		writeAPIError(w, id, errConflict, "会话状态已变化，未提交", false, 0, "")
		return
	}
	if m.cfg.Archive != nil && s.ArchiveID != 0 {
		archived := Turn{
			ID: turnID, Kind: in.Kind, AtMS: at, Source: s.Mode, Text: in.Text, SampleID: in.SampleID,
			Focus: optionalFocusDetail(valid.Focus), Line: valid.Decision.Line,
		}
		if err := m.cfg.Archive.saveTurn(s, archived, in.Image); err != nil {
			s.Inflight = nil
			writeAPIError(w, id, errModelFailure, "会话归档失败，本轮未提交", true, 0, "")
			return
		}
	}
	s.LastActiveMS = m.nowMS()
	valid.Decision.Proactive = valid.Proactive
	s.companion.record(in, valid, s.LastActiveMS)
	line := valid.Decision.Line
	if valid.Decision.Action == ActionSpeak && line != nil {
		s.LastSpokenMS = m.nowMS()
	}
	if valid.Focus != nil {
		if k, ok := NormalizeKey(valid.Focus.Key); ok {
			valid.Focus.Key = k
		}
	}
	if in.Kind == KindAuto {
		if valid.Focus != nil && valid.Focus.Confidence >= MinSeenConfidence {
			s.UnclearAutoCount = 0
		} else {
			s.UnclearAutoCount++
			if valid.Decision.Action == ActionSpeak && valid.Decision.Reason == "unclear" {
				s.LastUnclearSpeakMS = m.nowMS()
			}
		}
	} else if in.Kind == KindManual || in.Kind == KindSample {
		s.UnclearAutoCount = 0
	}
	s.Memories, _ = ApplyMemory(s.Memories, TurnInput{
		TurnID: turnID, Kind: in.Kind, AtMS: at, UserText: in.Text,
		ReplyTo: in.ReplyTo, HasImage: len(in.Image) > 0,
		Focus: valid.Focus, Validated: valid, ActualLine: deref(line),
		Pending: pending, SampleID: in.SampleID,
	})
	if m.cfg.Archive != nil && s.MemoryConsent {
		beforeLongMemories := append([]Memory(nil), s.LongMemories...)
		beforeRecentMemories := append([]Memory(nil), s.Memories...)
		beforeLongFlags := make([]bool, len(s.Memories))
		for i := range s.Memories {
			beforeLongFlags[i] = s.Memories[i].LongTerm
		}
		events := BuildMemoryEvents(TurnInput{
			TurnID: turnID, Kind: in.Kind, AtMS: at, UserText: in.Text,
			ReplyTo: in.ReplyTo, HasImage: len(in.Image) > 0,
			Focus: valid.Focus, Validated: valid, ActualLine: deref(line),
			Pending: pending, SampleID: in.SampleID,
		}, s.Memories, s.LongMemories, nil, at)
		s.archiveMu.Lock()
		records, gen, err := m.cfg.Archive.loadLongRecords(s.UserName, at)
		if err == nil && gen.after(s.MemoryGeneration) {
			err = errStaleGeneration
		}
		if err == nil {
			records, gen, err = m.cfg.Archive.CommitMemoryEvents(s.UserName, s.MemoryGeneration, events, at)
		}
		s.archiveMu.Unlock()
		if err == nil {
			s.LongMemories = longToMemories(records)
			s.MemoryGeneration = gen
			// Sync stable long-term IDs and evidence back into the short-term window.
			for i := range s.Memories {
				for _, r := range records {
					evidence := s.Memories[i].Evidence
					if s.Memories[i].Origin == r.Origin && len(evidence) > 0 && evidence[len(evidence)-1] == r.SourceRef {
						s.Memories[i].Detail = r.Detail
						s.Memories[i].ID = r.ID
						s.Memories[i].LongTerm = true
						s.Memories[i].Evidence = append([]string(nil), r.Evidence...)
						break
					}
				}
			}
		} else {
			s.LongMemories = beforeLongMemories
			s.Memories = beforeRecentMemories
			for i := range s.Memories {
				s.Memories[i].LongTerm = beforeLongFlags[i]
			}
			if errors.Is(err, errStaleGeneration) {
				s.MemoryConsent = false
				writeAPIError(w, id, errConflict, "长期记忆已清除，请重新开启记忆授权后重试", false, 0, "")
				return
			}
			s.Inflight = nil
			writeAPIError(w, id, errModelFailure, "长期记忆保存失败，本轮未提交", true, 0, "")
			return
		}
	}
	keys := []string{}
	if valid.Focus != nil && valid.Focus.Confidence >= MinSeenConfidence {
		keys = append(keys, valid.Focus.Key)
	}
	s.Turns = append(s.Turns, Turn{
		ID: turnID, Kind: in.Kind, AtMS: at, Source: s.Mode,
		Text: in.Text, Focus: optionalFocusDetail(valid.Focus),
		Keys: keys, Line: line, RecallID: valid.RecallID, Proactive: valid.Proactive,
	})
	s.rememberTurn(s.Turns[len(s.Turns)-1], pc.Task)
	if len(s.Turns) > MaxTurns {
		s.Turns = s.Turns[len(s.Turns)-MaxTurns:]
	}
	s.Memories = PruneMemoriesForTurns(s.Memories, s.Turns)
	s.Inflight = nil
	s.Version++
	imageTurn := in.Kind == KindManual || in.Kind == KindAuto || in.Kind == KindSample
	s.PendingWish = s.UpdatePendingWish(m.nowMS(), imageTurn)
	if valid.Wish != nil && s.PendingWish == nil {
		s.PendingWish = &PendingWish{
			TurnID: turnID, Text: *valid.Wish,
			ExpiresAtMS: m.nowMS() + int64(WishTTL/time.Millisecond),
			CreatedMS:   m.nowMS(),
		}
	}
	remaining := TotalCallsPerGame - s.TotalCalls
	if budget.Reason == LimitReasonExhausted {
		remaining = 0
	}
	res := TurnResult{
		V: APIVersion, RequestID: id, Version: s.Version, TurnID: turnID, AtMS: at,
		Source: s.Mode, Action: valid.Decision.Action, Line: line,
		RecallID: valid.RecallID, PendingWish: cloneWish(s.PendingWish),
		RemainingCalls: remaining, PayloadHash: hash,
	}
	if in.Kind == KindAuto && s.ShouldStopAutoForReserve() {
		res.AutoPaused = true
		res.LimitReason = LimitReasonManualReserve
	}
	s.Idempotence[id] = res
	s.IDOrder = append(s.IDOrder, id)
	if len(s.IDOrder) > MaxIdempotence {
		delete(s.Idempotence, s.IDOrder[0])
		s.IDOrder = s.IDOrder[1:]
	}
	writeJSON(w, http.StatusOK, res)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func optionalFocusDetail(f *Focus) *string {
	if f == nil {
		return nil
	}
	return strPtr(f.Detail)
}

// determineNewDetail compares provider focus against committed memory:
// a new key or a different detail for a known key marks new visual information.
func determineNewDetail(memories []Memory, focus *Focus, pending *PendingWish) bool {
	if focus == nil {
		return false
	}
	if pending != nil {
		return true
	}
	for _, m := range memories {
		if m.Origin == OriginSeen && m.Key != nil && *m.Key == focus.Key {
			return m.Detail != focus.Detail
		}
	}
	return true
}

func (m *Manager) sessionByToken(token string) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byToken[token]
}
