package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

const (
	APIVersion        = 1
	MaxImageBytes     = 1048576 // 1 MiB
	MaxRequestBytes   = 1310720 // 1.25 MiB
	MaxImageDimension = 960
	MaxTextRunes      = 160
	MaxMemories       = 10
	MaxLongMemories   = 32
	MaxTurns          = 6
	MaxIdempotence    = 10
	MaxSessions       = 8
	SessionIdle       = 30 * time.Minute
	AutoCooldown      = 12 * time.Second
	SpeakCooldown     = 10 * time.Second
	WishTTL           = 90 * time.Second
	WishImageTurns    = 2
	DismissSuppress   = 60 * time.Second
	AutoPerMinute     = 4
	TotalPerMinute    = 20
	TotalCallsPerGame = 160
	AutoManualReserve = 4
	UpstreamTimeout   = 8 * time.Second
	MinSeenConfidence = 0.75
)

const (
	WalkProfileEco       = "eco"
	WalkProfileNormal    = "normal"
	WalkProfileSensitive = "sensitive"
	WalkDefaultProfile   = WalkProfileEco
	WalkFirstDelayMS     = 3000
	WalkWindowMS         = 60000
	WalkMaxProfileLen    = 32
)

// LimitReason is a stable machine-readable cause for 429 responses.
type LimitReason string

const (
	LimitReasonWindow        LimitReason = "window"
	LimitReasonUpstream      LimitReason = "upstream"
	LimitReasonManualReserve LimitReason = "manual_reserve"
	LimitReasonExhausted     LimitReason = "exhausted"
)

// WalkProfile defines one server-enforced auto-frame perception profile.
type WalkProfile struct {
	ID            string `json:"id"`
	CheckMS       int    `json:"check_ms"`
	MinUploadMS   int    `json:"min_upload_ms"`
	AutoPerMinute int    `json:"auto_per_minute"`
}

var walkProfiles = []WalkProfile{
	{ID: WalkProfileEco, CheckMS: 8000, MinUploadMS: 12000, AutoPerMinute: 4},
	{ID: WalkProfileNormal, CheckMS: 3000, MinUploadMS: 6000, AutoPerMinute: 10},
	{ID: WalkProfileSensitive, CheckMS: 1000, MinUploadMS: 4000, AutoPerMinute: 15},
}

func WalkProfiles() []WalkProfile {
	out := make([]WalkProfile, len(walkProfiles))
	copy(out, walkProfiles)
	return out
}

func WalkProfileByID(id string) (WalkProfile, bool) {
	for _, p := range walkProfiles {
		if p.ID == id {
			return p, true
		}
	}
	return WalkProfile{}, false
}

func validWalkProfile(id string) (WalkProfile, bool) {
	p, ok := WalkProfileByID(id)
	if !ok || p.CheckMS <= 0 || p.MinUploadMS <= 0 || p.AutoPerMinute <= 0 ||
		p.CheckMS > int(WalkWindowMS) || p.MinUploadMS > int(WalkWindowMS) || p.AutoPerMinute > TotalPerMinute {
		return WalkProfile{}, false
	}
	return p, true
}

func walkConfig() map[string]any {
	return map[string]any{
		"default_profile": WalkDefaultProfile,
		"first_delay_ms":  WalkFirstDelayMS,
		"manual_reserve":  AutoManualReserve,
		"profiles":        WalkProfiles(),
	}
}

const (
	ModeDemo = "demo"
	ModeLive = "live"

	KindManual = "manual"
	KindAuto   = "auto"
	KindText   = "text"
	KindSample = "sample"

	StatusActive = "active"
	StatusEnded  = "ended"

	ActionSpeak  = "speak"
	ActionSilent = "silent"

	OriginSeen   = "seen"
	OriginSaid   = "said"
	OriginShared = "shared"
)

// Clock is injectable for deterministic tests.
type Clock func() time.Time

func RealClock() time.Time { return time.Now() }

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("crypto/rand unavailable: %v", err))
	}
	return hex.EncodeToString(b)
}

// Decision is the single structured candidate produced by a Provider.
type Decision struct {
	Initiative string  `json:"initiative,omitempty"`
	SourceID   string  `json:"source_id,omitempty"`
	Action     string  `json:"action"`
	Reason     string  `json:"reason"`
	Line       *string `json:"line"`
	Focus      *Focus  `json:"focus"`
	Quote      *string `json:"quote"`
	RecallID   *string `json:"recall_id"`
	Wish       *string `json:"wish"`
	Proactive  bool    `json:"-"`
}

type Focus struct {
	Key        string  `json:"key"`
	Detail     string  `json:"detail"`
	Confidence float64 `json:"confidence"`
}

type Turn struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	AtMS      int64    `json:"at_ms"`
	Source    string   `json:"source"`
	Text      string   `json:"text"`
	SampleID  string   `json:"sample_id,omitempty"`
	Focus     *string  `json:"focus"`
	Keys      []string `json:"keys"`
	Line      *string  `json:"line"`
	RecallID  *string  `json:"recall_id"`
	Proactive bool     `json:"-"`
}

type Memory struct {
	ID        string   `json:"id"`
	Origin    string   `json:"origin"`
	Detail    string   `json:"detail"`
	Key       *string  `json:"key"`
	Evidence  []string `json:"evidence"`
	LastAtMS  int64    `json:"last_at_ms"`
	Count     int      `json:"count"`
	Line      string   `json:"-"` // actual line when this memory was created, used for recap
	CreatedMS int64    `json:"-"`
	LongTerm  bool     `json:"long_term,omitempty"`
}

type PendingWish struct {
	TurnID      string `json:"turn_id"`
	Text        string `json:"text"`
	ExpiresAtMS int64  `json:"expires_at_ms"`
	CreatedMS   int64  `json:"-"`
	ImageTurns  int    `json:"-"`
}

type RecapItem struct {
	Detail string `json:"detail"`
	Line   string `json:"line"`
}

type DialogEntry struct {
	Speaker string `json:"speaker"`
	Text    string `json:"text"`
	AtMS    int64  `json:"at_ms"`
}

type TurnResult struct {
	V              int          `json:"v"`
	RequestID      string       `json:"request_id"`
	Version        int          `json:"version"`
	TurnID         string       `json:"turn_id"`
	Source         string       `json:"source"`
	Action         string       `json:"action"`
	AtMS           int64        `json:"at_ms"`
	Line           *string      `json:"line"`
	RecallID       *string      `json:"recall_id"`
	PendingWish    *PendingWish `json:"pending_wish"`
	RemainingCalls int          `json:"remaining_calls"`
	LimitReason    LimitReason  `json:"limit_reason,omitempty"`
	AutoPaused     bool         `json:"auto_paused,omitempty"`
	PayloadHash    string       `json:"-"`
}

type APIError struct {
	RequestID   string      `json:"request_id"`
	Code        string      `json:"code"`
	Message     string      `json:"message"`
	Retryable   bool        `json:"retryable"`
	RetryAfter  int         `json:"retry_after,omitempty"`
	LimitReason LimitReason `json:"limit_reason,omitempty"`
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

func strPtr(s string) *string { return &s }

// Config holds launcher/server configuration.
type Config struct {
	TopicsEnabled         bool
	TopicProactiveEnabled bool
	Mode                  string
	Addr                  string
	LAN                   bool
	LANHTTP               bool
	TLSCert               string
	TLSKey                string
	ChatURL               string
	Model                 string
	APIKey                string
	EnableThinking        *bool
	Temperature           float64
	MaxTokens             int
	StoryMaxTokens        int
	UpstreamTimeout       time.Duration
	AdminPassword         string
	StaticDir             string
	UserDataDir           string
	Clock                 Clock
	Archive               *ArchiveStore
}

// Session is a single in-memory conversation, guarded by mu.
type Session struct {
	companion          companionState
	mu                 sync.Mutex
	archiveMu          sync.Mutex
	ID                 string
	UserName           string
	ArchiveID          int64
	TimeZone           string
	MemoryConsent      bool
	IsAdmin            bool
	LongMemories       []Memory
	MemoryGeneration   memoryGeneration
	Token              string
	Mode               string
	Version            int
	Status             string
	CreatedMS          int64
	LastActiveMS       int64
	PreviousActiveMS   int64
	LastSpokenMS       int64
	LastAutoMS         int64
	PendingWish        *PendingWish
	Memories           []Memory
	Turns              []Turn
	dialogue           []Turn
	scenes             []Turn
	lastTask           string
	storyTurn          string
	Idempotence        map[string]TurnResult
	IDOrder            []string
	CallTimes          []int64
	AutoTimes          []int64
	TotalCalls         int
	Inflight           *Inflight
	Quiet              bool
	UnclearAutoCount   int
	LastUnclearSpeakMS int64
	SuppressWishUntil  int64
	Recap              []RecapItem
	clock              Clock
}

type Inflight struct {
	ID      string
	Hash    string
	Cancel  func()
	Kind    string
	Version int
}
