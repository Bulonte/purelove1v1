package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

type walkProvider struct {
	*scriptedProvider
	detail atomic.Int64
}

func (p *walkProvider) Decide(ctx context.Context, _ PromptContext, in TurnInput) (*Decision, error) {
	p.mu.Lock()
	i := p.calls
	p.calls++
	p.mu.Unlock()
	if p.hook != nil {
		p.hook(i, ctx)
	}
	if i < len(p.errs) && p.errs[i] != nil {
		return nil, p.errs[i]
	}
	n := p.detail.Add(1)
	if in.Kind == KindText {
		return &Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr(fmt.Sprintf("陪你%d", n))}, nil
	}
	return &Decision{
		Action: ActionSpeak, Reason: "new_detail",
		Line:  strPtr(fmt.Sprintf("看见光斑%d", n)),
		Focus: &Focus{Key: "light", Detail: fmt.Sprintf("光斑%d", n), Confidence: 0.95},
	}, nil
}

func healthWalk(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.Host = "127.0.0.1:8787"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("health: %d %s", w.Code, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	walk, ok := body["walk"].(map[string]any)
	if !ok {
		t.Fatalf("health missing walk object: %s", w.Body.String())
	}
	return walk
}

func TestHealthWalkConfigAndProfileLookup(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	h := NewHandler(cfg, NewManager(cfg, &scriptedProvider{}))
	walk := healthWalk(t, h)
	if walk["default_profile"] != WalkProfileEco || walk["first_delay_ms"] != float64(3000) || walk["manual_reserve"] != float64(4) {
		t.Fatalf("unexpected walk defaults: %+v", walk)
	}
	raw, err := json.Marshal(walk["profiles"])
	if err != nil {
		t.Fatal(err)
	}
	var profiles []WalkProfile
	if err := json.Unmarshal(raw, &profiles); err != nil {
		t.Fatal(err)
	}
	want := []WalkProfile{
		{ID: "eco", CheckMS: 8000, MinUploadMS: 12000, AutoPerMinute: 4},
		{ID: "normal", CheckMS: 3000, MinUploadMS: 6000, AutoPerMinute: 10},
		{ID: "sensitive", CheckMS: 1000, MinUploadMS: 4000, AutoPerMinute: 15},
	}
	if len(profiles) != len(want) {
		t.Fatalf("profile count: %+v", profiles)
	}
	for i := range want {
		if profiles[i] != want[i] {
			t.Fatalf("profile %d: got %+v want %+v", i, profiles[i], want[i])
		}
		if got, ok := WalkProfileByID(want[i].ID); !ok || got != want[i] {
			t.Fatalf("lookup %s: %+v %t", want[i].ID, got, ok)
		}
	}
	if _, ok := WalkProfileByID("turbo"); ok {
		t.Fatal("unknown profile must not be found")
	}
	// Returned slice is a copy; mutating it cannot corrupt server config.
	profiles[0].MinUploadMS = 1
	if got, _ := WalkProfileByID("eco"); got.MinUploadMS != 12000 {
		t.Fatal("walk profiles must be immutable through WalkProfiles")
	}
}

func TestWalkProfileBudgetBoundariesAndWindow(t *testing.T) {
	cases := []struct {
		id            string
		minUploadMS   int64
		autoPerMinute int
	}{
		{WalkProfileEco, 12000, 4},
		{WalkProfileNormal, 6000, 10},
		{WalkProfileSensitive, 4000, 15},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			s := &Session{}
			if d := s.CheckBudget(KindAuto, tc.id, 1000); !d.Allowed {
				t.Fatalf("first auto must pass: %+v", d)
			}
			s.ReserveCall(KindAuto, 1000)
			before := 1000 + tc.minUploadMS - 1
			if d := s.CheckBudget(KindAuto, tc.id, before); d.Allowed || d.RetryMS != 1 || d.Reason != LimitReasonWindow {
				t.Fatalf("1ms before min interval: %+v", d)
			}
			at := 1000 + tc.minUploadMS
			if d := s.CheckBudget(KindAuto, tc.id, at); !d.Allowed {
				t.Fatalf("exact min interval: %+v", d)
			}

			// Fill auto rolling window with evenly spaced calls, never exceeding min interval.
			s = &Session{}
			for i := 0; i < tc.autoPerMinute; i++ {
				at := int64(1000 + i*int(tc.minUploadMS))
				if d := s.CheckBudget(KindAuto, tc.id, at); !d.Allowed {
					t.Fatalf("window fill %d: %+v", i, d)
				}
				s.ReserveCall(KindAuto, at)
			}
			// At exactly 60s after first call, window (now-60000, now] excludes it.
			expiry := int64(1000 + 60000)
			if d := s.CheckBudget(KindAuto, tc.id, expiry-1); d.Allowed || d.RetryMS != 1 {
				t.Fatalf("just before 60s expiry: %+v", d)
			}
			if d := s.CheckBudget(KindAuto, tc.id, expiry); !d.Allowed {
				t.Fatalf("exact 60s expiry: %+v", d)
			}
		})
	}
}

func TestCheckBudgetTotalWindowAndProfileDowngrade(t *testing.T) {
	// Total rolling window: 20 manual calls in one minute, 21st blocked, frees at +60s.
	s := &Session{}
	base := int64(1000)
	for i := 0; i < TotalPerMinute; i++ {
		at := base + int64(i*1000)
		if d := s.CheckBudget(KindManual, WalkDefaultProfile, at); !d.Allowed {
			t.Fatalf("manual fill %d: %+v", i, d)
		}
		s.ReserveCall(KindManual, at)
	}
	if d := s.CheckBudget(KindManual, WalkDefaultProfile, base+20000); d.Allowed || d.Reason != LimitReasonWindow || d.RetryMS != 40000 {
		t.Fatalf("total window must block until oldest expires: %+v", d)
	}
	if d := s.CheckBudget(KindAuto, WalkProfileSensitive, base+60000); !d.Allowed {
		t.Fatalf("auto must be allowed when total window opens: %+v", d)
	}

	// Downgrade sensitive (15/min) to eco (4/min) with 10 auto calls in the last minute.
	// 10 calls, cap 4 => slot frees when sorted index n-k = 6 (7th call) exits the window.
	s = &Session{}
	for i := 0; i < 10; i++ {
		s.ReserveCall(KindAuto, base+int64(i*3000))
	}
	now := base + 10*3000
	d := s.CheckBudget(KindAuto, WalkProfileEco, now)
	if d.Allowed || d.Reason != LimitReasonWindow {
		t.Fatalf("downgrade must enforce eco cap: %+v", d)
	}
	wantWait := (base + 6*3000 + WalkWindowMS) - now
	if d.RetryMS != wantWait {
		t.Fatalf("downgrade wait: got %d want %d", d.RetryMS, wantWait)
	}
	if d2 := s.CheckBudget(KindAuto, WalkProfileEco, now+wantWait); !d2.Allowed {
		t.Fatalf("downgrade must admit once n-k item expires: %+v", d2)
	}
	// Invalid profile ID must never fall back to a faster profile.
	if d4 := s.CheckBudget(KindAuto, "invalid", now); d4.Allowed {
		t.Fatalf("invalid profile must fall back to slow default: %+v", d4)
	}
}

func TestWalkBudgetRetryAfterAndReasonHTTP(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	prov := &scriptedProvider{decisions: []*Decision{dSpeak("第一句"), dSpeak("第二句")}}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)
	img := sampleJPEG(t, 32, 32)

	at := atomic.LoadInt64(clk)
	w := postTurn(t, h, token, turnFields{kind: KindAuto, version: "0", walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("first normal auto: %d %s", w.Code, w.Body.String())
	}
	atomic.StoreInt64(clk, at+5999)
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: "1", walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429: %d %s", w.Code, w.Body.String())
	}
	e := decodeAPIError(t, w)
	if e.LimitReason != LimitReasonWindow || e.RetryAfter != 1 || w.Header().Get("Retry-After") != "1" {
		t.Fatalf("unexpected 429 metadata: %+v header=%q", e, w.Header().Get("Retry-After"))
	}
	atomic.StoreInt64(clk, at+6000)
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: "1", walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("at min interval: %d %s", w.Code, w.Body.String())
	}
	// Upstream 429 keeps its distinct reason.
	atomic.StoreInt64(clk, at+12000)
	prov2 := &scriptedProvider{errs: []error{&upstreamStatusError{status: 429}}}
	m2 := NewManager(cfg, prov2)
	h2 := NewHandler(cfg, m2)
	tok2 := loginSession(t, h2)
	w = postTurn(t, h2, tok2, turnFields{kind: KindAuto, version: "0", walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != 429 || decodeAPIError(t, w).LimitReason != LimitReasonUpstream || w.Header().Get("Retry-After") != "5" {
		t.Fatalf("upstream 429: %d %s header=%q", w.Code, w.Body.String(), w.Header().Get("Retry-After"))
	}
}

func TestWalkProfileParsingAndIdempotence(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	prov := &scriptedProvider{decisions: []*Decision{dSpeak("看见光斑"), dSpeak("看见杯子")}}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)
	img := sampleJPEG(t, 32, 32)

	// Old client: walk_profile omitted -> eco default (12s interval).
	w := postTurn(t, h, token, turnFields{kind: KindAuto, version: "0", imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("legacy auto: %d %s", w.Code, w.Body.String())
	}
	atomic.AddInt64(clk, 11999)
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: "1", imageBytes: img})
	if w.Code != 429 || decodeAPIError(t, w).RetryAfter != 1 {
		t.Fatalf("legacy default must be eco: %d %s", w.Code, w.Body.String())
	}
	atomic.AddInt64(clk, 1)
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: "1", imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("legacy eco at 12s: %d %s", w.Code, w.Body.String())
	}

	// Invalid profiles and non-auto carrying walk_profile are rejected before budget.
	for _, f := range []turnFields{
		{kind: KindAuto, version: "2", walkProfile: "turbo", imageBytes: img},
		{kind: KindAuto, version: "2", walkProfile: strings.Repeat("a", 32), imageBytes: img},
		{kind: KindManual, version: "2", walkProfile: WalkProfileNormal, imageBytes: img},
		{kind: KindText, version: "2", walkProfile: WalkProfileNormal, text: "你好"},
	} {
		if w := postTurn(t, h, token, f); w.Code != 400 {
			t.Fatalf("expected 400 for invalid walk_profile %q kind=%s: %d %s", f.walkProfile, f.kind, w.Code, w.Body.String())
		}
	}
	// Duplicate walk_profile field -> 400.
	body := duplicateProfileBody(t, img, "2")
	r := httptest.NewRequest(http.MethodPost, "/api/turns", strings.NewReader(body))
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Content-Type", "multipart/form-data; boundary=walkboundary")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Request-Id", nextReqID())
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("duplicate walk_profile must be 400: %d %s", w.Code, w.Body.String())
	}

	// Same request ID changing profile -> payload conflict, no extra model call.
	atomic.AddInt64(clk, 12000)
	id := nextReqID()
	w = postTurnWithID(t, h, token, id, turnFields{kind: KindAuto, version: "2", walkProfile: WalkProfileEco, imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("first eco turn: %d %s", w.Code, w.Body.String())
	}
	first := decodeResult(t, w)
	calls := prov.calls
	atomic.AddInt64(clk, 12000)
	w = postTurnWithID(t, h, token, id, turnFields{kind: KindAuto, version: "3", walkProfile: WalkProfileSensitive, imageBytes: img})
	if w.Code != 409 || decodeAPIError(t, w).Code != "version_conflict" {
		t.Fatalf("profile change on same request ID must conflict: %d %s", w.Code, w.Body.String())
	}
	if prov.calls != calls {
		t.Fatal("conflicting replay called the model")
	}
	w = postTurnWithID(t, h, token, id, turnFields{kind: KindAuto, version: "2", walkProfile: WalkProfileEco, imageBytes: img})
	if w.Code != 200 || decodeResult(t, w).TurnID != first.TurnID {
		t.Fatalf("identical replay must hit idempotence: %d %s", w.Code, w.Body.String())
	}
	if prov.calls != calls {
		t.Fatal("idempotent replay called the model")
	}
}

func duplicateProfileBody(t *testing.T, img []byte, version string) string {
	t.Helper()
	// Uses a fixed boundary to keep the test self-contained.
	var b strings.Builder
	part := func(name, value string) {
		b.WriteString("--walkboundary\r\n")
		fmt.Fprintf(&b, "Content-Disposition: form-data; name=%q\r\n\r\n%s\r\n", name, value)
	}
	part("kind", KindAuto)
	part("version", version)
	part("walk_profile", WalkProfileEco)
	part("walk_profile", WalkProfileNormal)
	b.WriteString("--walkboundary\r\nContent-Disposition: form-data; name=\"image\"; filename=\"frame.jpg\"\r\nContent-Type: image/jpeg\r\n\r\n")
	b.Write(img)
	b.WriteString("\r\n--walkboundary--\r\n")
	return b.String()
}

func TestWalkTotalBudgetReserveAndExhausted(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	// walkProvider always returns a fresh visible detail to keep speak gating satisfied.
	prov := &walkProvider{scriptedProvider: &scriptedProvider{}}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)
	img := sampleJPEG(t, 32, 32)

	// Spread calls 6s apart so only the game budget (not the per-minute cap) stops us.
	for i := 0; i < TotalCallsPerGame-AutoManualReserve-1; i++ {
		w := postTurn(t, h, token, turnFields{kind: KindAuto, version: fmt.Sprint(i), walkProfile: WalkProfileNormal, imageBytes: img})
		if w.Code != 200 {
			t.Fatalf("auto call %d: %d %s", i, w.Code, w.Body.String())
		}
		res := decodeResult(t, w)
		if res.RemainingCalls != TotalCallsPerGame-i-1 {
			t.Fatalf("call %d remaining: %+v", i, res)
		}
		if res.AutoPaused || res.LimitReason != "" {
			t.Fatalf("unexpected early pause at call %d: %+v", i, res)
		}
		atomic.AddInt64(clk, 6000)
	}
	// 156th call: remaining becomes 4 -> auto paused with manual_reserve, model still called once.
	version := fmt.Sprint(TotalCallsPerGame - AutoManualReserve - 1)
	w := postTurn(t, h, token, turnFields{kind: KindAuto, version: version, walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != 200 {
		t.Fatalf("auto call at reserve boundary: %d %s", w.Code, w.Body.String())
	}
	paused := decodeResult(t, w)
	if !paused.AutoPaused || paused.LimitReason != LimitReasonManualReserve || paused.RemainingCalls != AutoManualReserve || paused.Line != nil {
		t.Fatalf("expected auto pause with manual reserve: %+v", paused)
	}
	// Manual calls still work for the last 4 calls; at 0 everything is exhausted.
	for i := AutoManualReserve; i > 1; i-- {
		atomic.AddInt64(clk, 6000)
		w = postTurn(t, h, token, turnFields{kind: KindText, version: strconv.Itoa(paused.Version), text: fmt.Sprintf("手动%d", i)})
		if w.Code != 200 {
			t.Fatalf("manual reserve call (remain %d): %d %s", i, w.Code, w.Body.String())
		}
		paused = decodeResult(t, w)
		if paused.RemainingCalls != i-1 {
			t.Fatalf("manual remaining: %+v", paused)
		}
	}
	atomic.AddInt64(clk, 6000)
	w = postTurn(t, h, token, turnFields{kind: KindText, version: strconv.Itoa(paused.Version), text: "最后一次"})
	if w.Code != 200 || decodeResult(t, w).RemainingCalls != 0 {
		t.Fatalf("final call: %d %s", w.Code, w.Body.String())
	}
	last := decodeResult(t, w)
	atomic.AddInt64(clk, 60000)
	w = postTurn(t, h, token, turnFields{kind: KindText, version: strconv.Itoa(last.Version), text: "已用尽"})
	if w.Code != 429 || decodeAPIError(t, w).LimitReason != LimitReasonExhausted {
		t.Fatalf("exhausted session: %d %s", w.Code, w.Body.String())
	}
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: strconv.Itoa(last.Version), walkProfile: WalkProfileNormal, imageBytes: img})
	if w.Code != 429 || decodeAPIError(t, w).LimitReason != LimitReasonExhausted {
		t.Fatalf("exhausted auto: %d %s", w.Code, w.Body.String())
	}
	// New session starts with a fresh budget.
	token2 := loginSession(t, h)
	w = postTurn(t, h, token2, turnFields{kind: KindText, version: "0", text: "新会话"})
	if w.Code != 200 || decodeResult(t, w).RemainingCalls != TotalCallsPerGame-1 {
		t.Fatalf("fresh session budget: %d %s", w.Code, w.Body.String())
	}
}

func TestAutoSpeakGateAndPromptShortReplyRules(t *testing.T) {
	s := &Session{LastSpokenMS: 7000}
	if s.CheckAutoSpeakGate(KindAuto, 16999) {
		t.Fatal("auto speak before 10s must be silent")
	}
	if !s.CheckAutoSpeakGate(KindAuto, 17000) {
		t.Fatal("auto speak at 10s must pass")
	}
	if !s.CheckAutoSpeakGate(KindText, 7000) {
		t.Fatal("text must bypass auto speak gate")
	}
	s.Quiet = true
	if s.CheckAutoSpeakGate(KindAuto, 20000) {
		t.Fatal("quiet must suppress auto speak")
	}
	s.Quiet = false
	s.DismissWish(20000)
	if s.CheckAutoSpeakGate(KindAuto, 79999) {
		t.Fatal("dismissed wish must suppress auto speak")
	}
	if !s.CheckAutoSpeakGate(KindAuto, 80000) {
		t.Fatal("suppression must expire at 60s")
	}

	// FormatPrompt explicitly passes auto_speak_allowed and short-reply guidance stays in system prompt.
	prompt := FormatPrompt(PromptContext{Kind: KindAuto, NowMS: 1000, SpeakGateOK: true})
	if !strings.Contains(prompt, "auto_speak_allowed: true") {
		t.Fatalf("prompt missing auto_speak_allowed: %s", prompt)
	}
	prompt = FormatPrompt(PromptContext{Kind: KindAuto, NowMS: 1000, SpeakGateOK: false})
	if !strings.Contains(prompt, "auto_speak_allowed: false") {
		t.Fatalf("prompt missing false auto_speak_allowed: %s", prompt)
	}
	if strings.Contains(FormatPrompt(PromptContext{Kind: KindText, NowMS: 1000}), "auto_speak_allowed") {
		t.Fatal("non-auto prompt should not include auto_speak_allowed")
	}
	for _, want := range []string{
		"只说一小句", "不必每次追问", "没有新意就安静",
		"不要为表示在线而说空泛的确认句", "静帧不能证明发生过动作、声音或用户意图",
		"杯沿那一点，像月牙。", "又是那只蓝杯子。", "风又吹起来了",
	} {
		if !strings.Contains(SystemPromptV1, want) {
			t.Fatalf("system prompt missing %q", want)
		}
	}
	// Short auto speak with a new detail is permitted; no-new-detail stays silent.
	v, err := ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr("杯沿那一点，像月牙。"), Focus: &Focus{Key: "cup", Detail: "月牙亮斑", Confidence: 0.9}},
		ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, NewDetail: true, AllowedRecall: map[string]bool{}},
	)
	if err != nil || v.Decision.Action != ActionSpeak || v.Decision.Line == nil {
		t.Fatalf("short grounded reply should be allowed: %+v err=%v", v, err)
	}
	v, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr("杯沿那一点，像月牙。")},
		ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, NewDetail: false, AllowedRecall: map[string]bool{}},
	)
	if err != nil || v.Decision.Action != ActionSilent || v.Decision.Line != nil {
		t.Fatalf("no new detail must be suppressed: %+v err=%v", v, err)
	}
	v, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("今天下班早")},
		ValidationContext{Kind: KindText, SpeakGateOK: false, AllowedRecall: map[string]bool{}},
	)
	if err != nil || v.Decision.Action != ActionSpeak {
		t.Fatalf("manual/text must bypass auto gate: %+v err=%v", v, err)
	}
}

func TestFailedAutoTurnStillCountsBudget(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	prov := &scriptedProvider{errs: []error{errors.New("upstream down"), context.DeadlineExceeded, &upstreamStatusError{status: 429}}}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)
	img := sampleJPEG(t, 32, 32)
	for i, want := range []int{502, 504, 429} {
		atomic.AddInt64(clk, 7000)
		w := postTurn(t, h, token, turnFields{kind: KindAuto, version: "0", walkProfile: WalkProfileNormal, imageBytes: img})
		if w.Code != want {
			t.Fatalf("failed auto %d: got %d want %d %s", i, w.Code, want, w.Body.String())
		}
	}
	s := m.sessionByToken(token)
	s.mu.Lock()
	calls, autoTimes := s.TotalCalls, len(s.AutoTimes)
	s.mu.Unlock()
	if calls != 3 || autoTimes != 3 {
		t.Fatalf("failed auto turns must reserve budget: calls=%d autoTimes=%d", calls, autoTimes)
	}
}

func TestCheckBudgetWindowEdgeCases(t *testing.T) {
	at := int64(1_000_000)
	if got := windowSlotWaitMS([]int64{}, at, 4); got != 0 {
		t.Fatalf("empty window: %d", got)
	}
	// Expired timestamps (outside (at-60000, at]) are ignored.
	if got := windowSlotWaitMS([]int64{at - 60000, at - 60001}, at, 1); got != 0 {
		t.Fatalf("boundary exclusion: %d", got)
	}
	if got := windowSlotWaitMS([]int64{at - 59999}, at, 1); got != 1 {
		t.Fatalf("oldest inside window: %d", got)
	}
	if got := ceilRetrySeconds(1); got != 1 {
		t.Fatalf("ceil 1ms: %d", got)
	}
	if got := ceilRetrySeconds(1001); got != 2 {
		t.Fatalf("ceil 1001ms: %d", got)
	}
	if math.Abs(float64(ceilRetrySeconds(59999))-60) > 0 {
		t.Fatalf("ceil 59999ms: %d", ceilRetrySeconds(59999))
	}
}
