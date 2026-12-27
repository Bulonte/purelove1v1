package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

var (
	errBadRequest    = errors.New("bad request")
	errUnauthorized  = errors.New("unauthorized")
	errBusy          = errors.New("busy")
	errConflict      = errors.New("version_conflict")
	errEnded         = errors.New("ended")
	errRateLimited   = errors.New("rate_limited")
	errModelFailure  = errors.New("model_failure")
	errModelTimeout  = errors.New("model_timeout")
	errPayloadTooBig = errors.New("payload_too_large")
	errBadMediaType  = errors.New("unsupported_media_type")
)

// Manager owns all in-memory sessions.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*Session
	byToken  map[string]*Session
	cfg      Config
	provider Provider
	clock    Clock
}

func NewManager(cfg Config, provider Provider) *Manager {
	clock := cfg.Clock
	if clock == nil {
		clock = RealClock
	}
	cfg.Clock = clock
	return &Manager{
		sessions: make(map[string]*Session),
		byToken:  make(map[string]*Session),
		cfg:      cfg,
		provider: provider,
		clock:    clock,
	}
}

func (m *Manager) nowMS() int64 { return m.clock().UnixMilli() }

func (m *Manager) ClearUserMemories(name string) error {
	if m.cfg.Archive == nil {
		return errors.New("archive disabled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	locked := make([]*Session, 0)
	for _, session := range m.sessions {
		if session.UserName == name {
			session.mu.Lock()
			locked = append(locked, session)
		}
	}
	defer func() {
		for _, session := range locked {
			session.mu.Unlock()
		}
	}()
	gen, err := m.cfg.Archive.ClearLongMemoriesWithGeneration(name, m.nowMS())
	if err != nil {
		return err
	}
	for _, session := range locked {
		session.LongMemories = nil
		session.MemoryGeneration = gen
		session.MemoryConsent = false
	}
	return nil
}

func normalizeTimeZone(zone string) string {
	if zone == "" {
		return "Asia/Shanghai"
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return "Asia/Shanghai"
	}
	return zone
}

func (m *Manager) expireSessionsLocked(atMS int64) {
	for id, s := range m.sessions {
		s.mu.Lock()
		idle := atMS-s.LastActiveMS > int64(SessionIdle/time.Millisecond)
		s.mu.Unlock()
		if idle {
			if s.Inflight != nil && s.Inflight.Cancel != nil {
				s.Inflight.Cancel()
			}
			delete(m.sessions, id)
			delete(m.byToken, s.Token)
		}
	}
}

// CreateSession starts a conversation under an unverified archive name.
func (m *Manager) CreateSession(w http.ResponseWriter, r *http.Request, requestID string) {
	var body struct {
		UserName      string `json:"username"`
		Password      string `json:"password"`
		TimeZone      string `json:"time_zone"`
		MemoryConsent bool   `json:"memory_consent"`
		Consent       bool   `json:"consent"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || !body.Consent {
		writeAPIError(w, requestID, errBadRequest, "需要 consent:true 与有效 JSON", false, 0, LimitReason(""))
		return
	}
	name, err := normalizeUserName(body.UserName)
	if err != nil {
		writeAPIError(w, requestID, errBadRequest, err.Error(), false, 0, LimitReason(""))
		return
	}
	isAdmin := strings.EqualFold(name, "yeah14")
	if isAdmin && (m.cfg.AdminPassword == "" || subtle.ConstantTimeCompare([]byte(body.Password), []byte(m.cfg.AdminPassword)) != 1) {
		writeAPIError(w, requestID, errUnauthorized, "管理员用户名或密码无效", false, 0, LimitReason(""))
		return
	}
	if body.Password != "" && !isAdmin {
		writeAPIError(w, requestID, errBadRequest, "普通用户名不需要密码", false, 0, LimitReason(""))
		return
	}
	at := m.nowMS()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expireSessionsLocked(at)

	if len(m.sessions) >= MaxSessions {
		writeAPIError(w, requestID, errRateLimited, "活跃会话已满", true, 30, LimitReason(""))
		return
	}
	archiveID := int64(0)
	var longMemories []Memory
	var memoryGen memoryGeneration
	var previousActivity int64
	if m.cfg.Archive != nil {
		previousActivity, err = m.cfg.Archive.latestActivity(name)
		if err != nil {
			writeAPIError(w, requestID, errModelFailure, "无法读取上次连接时间", true, 0, LimitReason(""))
			return
		}
		if body.MemoryConsent {
			var records []LongRecord
			records, memoryGen, err = m.cfg.Archive.loadLongRecords(name, at)
			longMemories = longToMemories(records)
			if err != nil {
				writeAPIError(w, requestID, errModelFailure, "无法读取用户记忆", true, 0, LimitReason(""))
				return
			}
		}
		archiveID, err = m.cfg.Archive.createConversation(name, at)
		if err != nil {
			writeAPIError(w, requestID, errModelFailure, "无法创建会话归档", true, 0, LimitReason(""))
			return
		}
	}
	s := &Session{
		ID:               "s" + randomHex(8),
		UserName:         name,
		ArchiveID:        archiveID,
		TimeZone:         normalizeTimeZone(body.TimeZone),
		MemoryConsent:    body.MemoryConsent,
		IsAdmin:          isAdmin,
		LongMemories:     longMemories,
		MemoryGeneration: memoryGen,
		Token:            randomHex(24),
		Mode:             m.cfg.Mode,
		Version:          0,
		Status:           StatusActive,
		CreatedMS:        at,
		LastActiveMS:     at,
		PreviousActiveMS: previousActivity,
		Idempotence:      make(map[string]TurnResult),
		clock:            m.clock,
	}
	m.sessions[s.ID] = s
	m.byToken[s.Token] = s
	writeJSON(w, http.StatusCreated, map[string]any{
		"session_id":           s.ID,
		"server_now_ms":        at,
		"time_zone":            s.TimeZone,
		"first_connected_ms":   s.CreatedMS,
		"previous_activity_ms": s.PreviousActiveMS,
		"long_memory_count":    len(longMemories),
		"session_token":        s.Token,
		"username":             s.UserName,
		"is_admin":             s.IsAdmin,
		"conversation_id":      s.ArchiveID,
		"version":              0,
		"mode":                 s.Mode,
		"request_id":           requestID,
	})
}

type SessionTurnView struct {
	Text string  `json:"text"`
	Line *string `json:"line"`
	AtMS int64   `json:"at_ms"`
}
type SessionSnapshot struct {
	V              int               `json:"v"`
	RequestID      string            `json:"request_id"`
	Version        int               `json:"version"`
	RemainingCalls int               `json:"remaining_calls"`
	Status         string            `json:"status"`
	Turns          []SessionTurnView `json:"turns"`
	PendingWish    *PendingWish      `json:"pending_wish"`
	Recap          []RecapItem       `json:"recap"`
	ServerNowMS    int64             `json:"server_now_ms"`
	TimeZone       string            `json:"time_zone"`
}

func snapshot(s *Session, id string) SessionSnapshot {
	turns := make([]SessionTurnView, 0, len(s.Turns))
	for _, t := range s.Turns {
		turns = append(turns, SessionTurnView{Text: t.Text, Line: t.Line, AtMS: t.AtMS})
	}
	recap := s.Recap
	if recap == nil {
		recap = []RecapItem{}
	}
	return SessionSnapshot{V: APIVersion, RequestID: id, Version: s.Version, RemainingCalls: max(0, TotalCallsPerGame-s.TotalCalls), Status: s.Status, Turns: turns, PendingWish: cloneWish(s.PendingWish), Recap: recap, ServerNowMS: s.nowMS(), TimeZone: s.TimeZone}
}
func (m *Manager) GetSession(w http.ResponseWriter, r *http.Request, id string) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, id, errUnauthorized, "会话凭证无效或已过期", false, 0, LimitReason(""))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.LastActiveMS = m.nowMS()
	writeJSON(w, 200, snapshot(s, id))
}
func (m *Manager) EndSession(w http.ResponseWriter, r *http.Request, id string) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, id, errUnauthorized, "会话凭证无效或已过期", false, 0, LimitReason(""))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Status != StatusEnded {
		if m.cfg.Archive != nil && s.ArchiveID != 0 {
			if err := m.cfg.Archive.endConversation(s.UserName, s.ArchiveID, m.nowMS()); err != nil {
				writeAPIError(w, id, errModelFailure, "归档结束状态写入失败", true, 0, LimitReason(""))
				return
			}
		}
		if s.Inflight != nil && s.Inflight.Cancel != nil {
			s.Inflight.Cancel()
			s.Inflight = nil
		}
		s.Status = StatusEnded
		s.companion = companionState{}
		s.PendingWish = nil
		s.Version++
		s.Recap = BuildRecap(s.Memories)
		if len(s.Recap) == 0 {
			s.Recap = []RecapItem{{Detail: "今天先到这儿"}}
		}
	}
	writeJSON(w, 200, snapshot(s, id))
}

func isLoopback(r *http.Request) bool {
	host := r.Host
	if host == "" {
		return true
	}
	if len(host) > 0 && host[0] == '[' {
		for i := 1; i < len(host); i++ {
			if host[i] == ']' {
				return host[1:i] == "::1"
			}
		}
		return false
	}
	for i := 0; i < len(host); i++ {
		if host[i] == ':' {
			host = host[:i]
			break
		}
	}
	return host == "127.0.0.1" || host == "localhost"
}

func (m *Manager) authenticate(r *http.Request) (*Session, bool) {
	auth := r.Header.Get("Authorization")
	if len(auth) < 8 || auth[:7] != "Bearer " {
		return nil, false
	}
	token := auth[7:]
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.byToken[token]
	if s == nil {
		return nil, false
	}
	s.mu.Lock()
	status := s.Status
	last := s.LastActiveMS
	s.mu.Unlock()
	if (status != StatusActive && r.URL.Path != "/api/session" && r.URL.Path != "/api/session/end") || m.nowMS()-last > int64(SessionIdle/time.Millisecond) {
		delete(m.byToken, token)
		delete(m.sessions, s.ID)
		return nil, false
	}
	return s, true
}

// DismissWish handles POST /api/session/dismiss.
func (m *Manager) DismissWish(w http.ResponseWriter, r *http.Request, requestID string) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, requestID, errUnauthorized, "会话凭证无效或已过期", false, 0, LimitReason(""))
		return
	}
	var body struct {
		Version int `json:"version"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeAPIError(w, requestID, errBadRequest, "无效 JSON", false, 0, LimitReason(""))
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Status != StatusActive {
		writeAPIError(w, requestID, errEnded, "会话已结束", false, 0, LimitReason(""))
		return
	}
	if body.Version != s.Version {
		writeAPIError(w, requestID, errConflict, "版本冲突", false, 0, LimitReason(""))
		return
	}
	s.Version++
	s.DismissWish(m.nowMS())
	s.LastActiveMS = m.nowMS()
	writeJSON(w, http.StatusOK, map[string]any{
		"v":            APIVersion,
		"request_id":   requestID,
		"version":      s.Version,
		"pending_wish": (*PendingWish)(nil),
	})
}

// DeleteSession handles DELETE /api/session.
func (m *Manager) DeleteSession(w http.ResponseWriter, r *http.Request, requestID string) {
	s, ok := m.authenticate(r)
	if !ok {
		writeAPIError(w, requestID, errUnauthorized, "会话凭证无效或已过期", false, 0, LimitReason(""))
		return
	}
	s.mu.Lock()
	if s.Inflight != nil && s.Inflight.Cancel != nil {
		s.Inflight.Cancel()
		s.Inflight = nil
	}
	s.mu.Unlock()
	if m.cfg.Archive != nil && s.ArchiveID != 0 {
		if err := m.cfg.Archive.deleteConversation(s.UserName, s.ArchiveID); err != nil {
			writeAPIError(w, requestID, errModelFailure, "归档删除失败", true, 0, LimitReason(""))
			return
		}
	}
	s.mu.Lock()
	s.Status = StatusEnded
	s.companion = companionState{}
	s.mu.Unlock()
	m.mu.Lock()
	delete(m.sessions, s.ID)
	delete(m.byToken, s.Token)
	m.mu.Unlock()
	w.Header().Set("X-Request-Id", requestID)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeAPIError(w http.ResponseWriter, requestID string, err error, message string, retryable bool, retryAfter int, reason LimitReason) {
	status := http.StatusBadRequest
	code := "bad_request"
	switch {
	case errors.Is(err, errUnauthorized):
		status, code = http.StatusUnauthorized, "unauthorized"
	case errors.Is(err, errBusy):
		status, code = http.StatusConflict, "busy"
	case errors.Is(err, errConflict):
		status, code = http.StatusConflict, "version_conflict"
	case errors.Is(err, errEnded):
		status, code = http.StatusConflict, "ended"
	case errors.Is(err, errPayloadTooBig):
		status, code = http.StatusRequestEntityTooLarge, "payload_too_large"
	case errors.Is(err, errBadMediaType):
		status, code = http.StatusUnsupportedMediaType, "unsupported_media_type"
	case errors.Is(err, errRateLimited):
		status, code = http.StatusTooManyRequests, "rate_limited"
	case errors.Is(err, errModelFailure):
		status, code = http.StatusBadGateway, "model_failure"
	case errors.Is(err, errModelTimeout):
		status, code = http.StatusGatewayTimeout, "model_timeout"
	}
	if message == "" {
		message = code
	}
	if status == http.StatusTooManyRequests && retryAfter <= 0 {
		retryAfter = 60
	}
	w.Header().Set("Cache-Control", "no-store")
	if retryAfter > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
	}
	writeJSON(w, status, APIError{
		RequestID: requestID, Code: code, Message: message, Retryable: retryable,
		RetryAfter: retryAfter, LimitReason: reason,
	})
}

func writeAPIErrorWithWait(w http.ResponseWriter, requestID string, err error, message string, retryable bool, reason LimitReason, waitMS int64) {
	status := http.StatusTooManyRequests
	if !errors.Is(err, errRateLimited) {
		status = http.StatusBadRequest
	}
	retryAfter := ceilRetrySeconds(waitMS)
	if status == http.StatusTooManyRequests && retryAfter <= 0 {
		retryAfter = 60
	}
	w.Header().Set("Cache-Control", "no-store")
	if retryAfter > 0 {
		w.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
	}
	writeJSON(w, status, APIError{
		RequestID: requestID, Code: "rate_limited", Message: message,
		Retryable: retryable, RetryAfter: retryAfter, LimitReason: reason,
	})
}

func requestIDFromHeader(r *http.Request) (string, bool) {
	id := r.Header.Get("X-Request-Id")
	if !isValidRequestID(id) {
		return "", false
	}
	return id, true
}

func randomToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
