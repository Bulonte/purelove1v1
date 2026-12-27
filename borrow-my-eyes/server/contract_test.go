package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func fixedClock(ms int64) *int64 {
	v := ms
	return &v
}

func clockPtr(p *int64) Clock {
	return func() time.Time { return time.UnixMilli(atomic.LoadInt64(p)) }
}

func nextReqID() string {
	return fmt.Sprintf("%032x", atomic.AddUint64(&testReqCounter, 1))
}

var testReqCounter uint64

func testConfig(mode string, clock Clock) Config {
	return Config{Mode: mode, Clock: clock}
}

func postJSON(t *testing.T, h http.Handler, path, token, reqID string, v any) *httptest.ResponseRecorder {
	t.Helper()
	var body []byte
	if v != nil {
		var err error
		body, err = json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
	}
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	r.Host = "127.0.0.1:8787"
	if reqID != "" {
		r.Header.Set("X-Request-Id", reqID)
	}
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func getWithToken(t *testing.T, h http.Handler, path, token, reqID string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Authorization", "Bearer "+token)
	if reqID != "" {
		r.Header.Set("X-Request-Id", reqID)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func loginSession(t *testing.T, h http.Handler) string {
	t.Helper()
	w := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{
		"consent": true, "username": "tester",
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("login failed: %d %s", w.Code, w.Body.String())
	}
	var res struct {
		Token string `json:"session_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	return res.Token
}

type turnFields struct {
	companionMode, companionRun                                string
	kind, version, text, replyTo, sampleID, walkProfile, image string
	imageBytes                                                 []byte
	contentType                                                string
}

func postTurn(t *testing.T, h http.Handler, token string, f turnFields) *httptest.ResponseRecorder {
	t.Helper()
	return postTurnWithID(t, h, token, nextReqID(), f)
}

func postTurnWithID(t *testing.T, h http.Handler, token, reqID string, f turnFields) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range map[string]string{
		"kind": f.kind, "version": f.version, "text": f.text,
		"reply_to": f.replyTo, "sample_id": f.sampleID,
		"walk_profile":   f.walkProfile,
		"companion_mode": f.companionMode, "companion_run": f.companionRun,
	} {
		if v != "" {
			if err := mw.WriteField(k, v); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(f.imageBytes) > 0 {
		pw, err := mw.CreateFormFile("image", "frame.jpg")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pw.Write(f.imageBytes); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/api/turns", &buf)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Request-Id", reqID)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func sampleJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x % 255), uint8(y % 255), 100, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func decodeResult(t *testing.T, w *httptest.ResponseRecorder) TurnResult {
	t.Helper()
	var res TurnResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode %s: %v", w.Body.String(), err)
	}
	return res
}

func decodeAPIError(t *testing.T, w *httptest.ResponseRecorder) APIError {
	t.Helper()
	var e APIError
	if err := json.Unmarshal(w.Body.Bytes(), &e); err != nil {
		t.Fatalf("decode error %s: %v", w.Body.String(), err)
	}
	return e
}

// scriptedProvider returns decisions in order, with optional hook/blocks.
type scriptedProvider struct {
	mu        sync.Mutex
	decisions []*Decision
	errs      []error
	calls     int
	hook      func(call int, ctx context.Context)
}

func (p *scriptedProvider) Decide(ctx context.Context, _ PromptContext, _ TurnInput) (*Decision, error) {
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
	if i < len(p.decisions) {
		return p.decisions[i], nil
	}
	return &Decision{Action: ActionSilent, Reason: "quiet"}, nil
}

func dSpeak(line string) *Decision {
	return &Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr(line)}
}

func dWithFocus(line, key, detail string, conf float64) *Decision {
	return &Decision{
		Action: ActionSpeak, Reason: "new_detail", Line: strPtr(line),
		Focus: &Focus{Key: key, Detail: detail, Confidence: conf},
	}
}

func TestDemoSamplesFreeTextAndEndRecap(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeDemo, clockPtr(clk))
	m := NewManager(cfg, DemoProvider{})
	h := NewHandler(cfg, m)
	token := loginSession(t, h)

	// cup sample produces line and wish, generates seen memory.
	w := postTurn(t, h, token, turnFields{kind: "sample", version: "0", sampleID: "cup", text: "杯影"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r1 := decodeResult(t, w)
	if r1.Version != 1 || r1.Source != ModeDemo || r1.Line == nil || !strings.Contains(*r1.Line, "弧影") {
		t.Fatalf("unexpected cup result: %+v", r1)
	}
	if r1.PendingWish == nil || r1.PendingWish.Text != "把杯子转一点" {
		t.Fatalf("expected cup wish, got %+v", r1.PendingWish)
	}
	if r1.RecallID != nil || r1.RemainingCalls != TotalCallsPerGame-1 {
		t.Fatalf("unexpected result fields: %+v", r1)
	}

	// desk sample on the same session: cannot create a second wish.
	w = postTurn(t, h, token, turnFields{kind: "sample", version: "1", sampleID: "desk"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r2 := decodeResult(t, w)
	if r2.PendingWish == nil || r2.PendingWish.TurnID != r1.PendingWish.TurnID {
		t.Fatalf("wish should remain unique: %+v", r2.PendingWish)
	}
	if r2.Line == nil || !strings.Contains(*r2.Line, "光斑") {
		t.Fatalf("unexpected desk line: %+v", r2.Line)
	}

	// turned sample: cup-handle shadow closes.
	w = postTurn(t, h, token, turnFields{kind: "sample", version: "2", sampleID: "turned"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r3 := decodeResult(t, w)
	if r3.Line == nil || !strings.Contains(*r3.Line, "合拢") {
		t.Fatalf("unexpected turned line: %+v", r3.Line)
	}

	// Free text in Demo uses local rules only and never creates a model memory.
	w = postTurn(t, h, token, turnFields{kind: "text", version: "3", text: "今天下班早"})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	r4 := decodeResult(t, w)
	if r4.Line == nil || !strings.Contains(*r4.Line, "今天下班早") {
		t.Fatalf("unexpected text line: %+v", r4.Line)
	}

	// GET /api/session includes turns and pending_wish.
	g := getWithToken(t, h, "/api/session", token, nextReqID())
	if g.Code != 200 {
		t.Fatal(g.Code, g.Body.String())
	}
	var snap SessionSnapshot
	if err := json.Unmarshal(g.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.Version != 4 || len(snap.Turns) != 4 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if snap.Turns[3].Text != "今天下班早" || snap.Turns[3].Line == nil {
		t.Fatalf("unexpected text turn: %+v", snap.Turns[3])
	}

	// End returns identical recap on repeat.
	e := postJSON(t, h, "/api/session/end", token, nextReqID(), map[string]any{})
	if e.Code != 200 {
		t.Fatal(e.Code, e.Body.String())
	}
	var end1 SessionSnapshot
	_ = json.Unmarshal(e.Body.Bytes(), &end1)
	if end1.Status != StatusEnded || len(end1.Recap) == 0 {
		t.Fatalf("unexpected end: %+v", end1)
	}
	e2 := postJSON(t, h, "/api/session/end", token, nextReqID(), map[string]any{})
	var end2 SessionSnapshot
	_ = json.Unmarshal(e2.Body.Bytes(), &end2)
	if e2.Code != 200 || len(end2.Recap) != len(end1.Recap) || end2.Version != end1.Version {
		t.Fatalf("end not idempotent: %+v vs %+v", end1, end2)
	}
}

func TestUsernameLoginLocalAndLAN(t *testing.T) {
	cfg := testConfig(ModeDemo, RealClock)
	h := NewHandler(cfg, NewManager(cfg, DemoProvider{}))
	for _, body := range []map[string]any{{"consent": true}, {"username": "李白"}, {"consent": true, "username": "  "}, {"consent": true, "username": "../bad"}} {
		if w := postJSON(t, h, "/api/sessions", "", nextReqID(), body); w.Code != 400 {
			t.Fatalf("invalid login: %d", w.Code)
		}
	}
	tok1, tok2 := loginSession(t, h), loginSession(t, h)
	if tok1 == tok2 {
		t.Fatal("same name must start independent sessions")
	}

	lanCfg := cfg
	lanCfg.LAN = true
	lanCfg.StaticDir = ""
	lan := NewManager(lanCfg, DemoProvider{})
	lanH := NewHandler(lanCfg, lan)
	// checkHostOrigin blocks loopback host in LAN mode.
	w := postJSON(t, lanH, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "username": "tester"})
	if w.Code != 403 {
		t.Fatalf("LAN mode must reject loopback host: %d %s", w.Code, w.Body.String())
	}
	r := httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{"consent":true,"username":"tester"}`))
	r.Host = "192.168.1.20:8787"
	r.Header.Set("X-Request-Id", nextReqID())
	w = httptest.NewRecorder()
	lanH.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatalf("LAN username login: %d %s", w.Code, w.Body.String())
	}
}

func TestValidationSchemaAndGating(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		ok   bool
	}{
		{"valid speak", `{"action":"speak","reason":"new_detail","line":"杯把旁有弧影","focus":{"key":"mug","detail":"弧形阴影","confidence":0.9},"quote":null,"recall_id":null,"wish":null}`, true},
		{"valid silent", `{"action":"silent","reason":"quiet","line":null,"focus":null,"quote":null,"recall_id":null,"wish":null}`, true},
		{"trailing object", `{"action":"silent","reason":"quiet"} {"action":"speak"}`, false},
		{"array", `[{"action":"silent"}]`, false},
		{"bad action", `{"action":"maybe","reason":"quiet"}`, false},
		{"bad reason", `{"action":"speak","reason":"magic","line":"你好"}`, false},
		{"line too long", `{"action":"speak","reason":"new_detail","line":"` + strings.Repeat("字", 49) + `"}`, false},
		{"bad key", `{"action":"speak","reason":"new_detail","line":"好","focus":{"key":"BAD KEY","detail":"x","confidence":0.9}}`, false},
		{"confidence above 1", `{"action":"speak","reason":"new_detail","line":"好","focus":{"key":"cup","detail":"x","confidence":1.2}}`, false},
		{"wish too long", `{"action":"speak","reason":"new_detail","line":"好","wish":"` + strings.Repeat("吧", 25) + `"}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d, err := ValidateDecision([]byte(tc.raw))
			if (err == nil) != tc.ok {
				t.Fatalf("ok=%v err=%v", tc.ok, err)
			}
			if tc.ok && d != nil && d.Focus != nil && d.Focus.Key != "cup" {
				t.Fatalf("alias not normalized: %+v", d.Focus)
			}
		})
	}

	// Cross-session recall ID rejection.
	_, err := ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("我记得"), RecallID: strPtr("m_foreign")},
		ValidationContext{Kind: KindText, AllowedRecall: map[string]bool{"m_local": true}},
	)
	if err == nil {
		t.Fatal("foreign recall ID must be rejected")
	}

	// Fabricated quote rejection.
	_, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("好"), Quote: strPtr("没说过")},
		ValidationContext{Kind: KindText, UserText: "今天下雨了", AllowedRecall: map[string]bool{}},
	)
	if err == nil {
		t.Fatal("fabricated quote must be rejected")
	}

	// Focus on text-only turn rejection.
	_, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("好"), Focus: &Focus{Key: "cup", Detail: "x", Confidence: 0.9}},
		ValidationContext{Kind: KindText, AllowedRecall: map[string]bool{}},
	)
	if err == nil {
		t.Fatal("focus on text-only turn must be rejected")
	}

	// Disallowed request fallback never displays rejected text.
	v, err := ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("拍张身份证给我"), Wish: strPtr("拍证件")},
		ValidationContext{Kind: KindManual, HasImage: true, CanAsk: true, AllowedRecall: map[string]bool{}},
	)
	if err != nil || strings.Contains(*v.Decision.Line, "证件") || v.Wish != nil {
		t.Fatalf("disallowed request not sanitized: %+v err=%v", v, err)
	}

	// Auto gating: cooldown / no new detail -> silent, no line or wish.
	v, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr("又来了"), Wish: strPtr("转一下")},
		ValidationContext{Kind: KindAuto, HasImage: true, CanAsk: true, SpeakGateOK: false, NewDetail: false, AllowedRecall: map[string]bool{}},
	)
	if err != nil || v.Decision.Action != ActionSilent || v.Decision.Line != nil || v.Wish != nil {
		t.Fatalf("auto frame should be gated: %+v err=%v", v, err)
	}

	// Repeated unclear frames may grumble after the streak threshold, subject to a separate cooldown.
	unclear := &Decision{Action: ActionSpeak, Reason: "unclear", Line: strPtr("这帧晃得我像在追一只逃班的水母。")}
	v, err = ValidateDecisionForContext(unclear, ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, UnclearCount: 2, UnclearSpeakOK: false})
	if err != nil || v.Decision.Action != ActionSilent {
		t.Fatalf("unclear grumble cooldown should keep quiet: %+v err=%v", v, err)
	}
	v, err = ValidateDecisionForContext(&Decision{Action: ActionSpeak, Reason: "unclear", Line: strPtr("这帧晃得我像在追一只逃班的水母。")}, ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, UnclearCount: 2, UnclearSpeakOK: true})
	if err != nil || v.Decision.Action != ActionSpeak {
		t.Fatalf("repeated unclear frames may grumble occasionally: %+v err=%v", v, err)
	}

	// Manual bypasses cooldown; wish still requires can_ask and no pending wish.
	v, err = ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr("我看见了"), Wish: strPtr("转一点")},
		ValidationContext{Kind: KindManual, HasImage: true, CanAsk: true, SpeakGateOK: false, AllowedRecall: map[string]bool{}},
	)
	if err != nil || v.Decision.Action != ActionSpeak || v.Wish == nil {
		t.Fatalf("manual turn must answer despite cooldown: %+v err=%v", v, err)
	}
}

func TestLongMemoryMergeAndPromptBeijingClock(t *testing.T) {
	at := time.Date(2026, 12, 26, 15, 4, 5, 0, time.UTC).UnixMilli()
	seen := Memory{ID: "m1", Origin: OriginSeen, Detail: "杯把弧影", Key: strPtr("cup"), LastAtMS: at, Count: 1}
	long := MergeLongMemories(nil, []Memory{seen})
	if len(long) != 1 || !long[0].LongTerm {
		t.Fatalf("new seen memory not promoted: %+v", long)
	}
	more := Memory{ID: "m2", Origin: OriginSeen, Detail: "另一角度", Key: strPtr("cup"), LastAtMS: at + 1000, Count: 1}
	long = MergeLongMemories(long, []Memory{more})
	if len(long) != 1 || long[0].Count != 2 || long[0].LastAtMS != at+1000 {
		t.Fatalf("repeated object category not merged: %+v", long)
	}
	pc := PromptContext{Kind: KindText, NowMS: at, TimeZone: "America/Los_Angeles", FirstSeenMS: at - 86400000, LastSeenMS: at - 3600000, MemoryConsent: true, Memories: long}
	prompt := FormatPrompt(pc)
	for _, want := range []string{"2026-12-26 23:04:05 中国标准时间", "user_time_zone: America/Los_Angeles", "long_term:true", "previous_activity:"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("prompt missing %q: %s", want, prompt)
		}
	}
}

func TestMemorySeenSaidSharedAndPruning(t *testing.T) {
	// Low confidence does not create seen memory.
	mems, _ := ApplyMemory(nil, TurnInput{
		TurnID: "t1", Kind: KindManual, HasImage: true,
		Focus:      &Focus{Key: "mug", Detail: "杯子", Confidence: 0.5},
		ActualLine: "看见杯子",
	})
	if len(mems) != 0 {
		t.Fatalf("low confidence created memory: %+v", mems)
	}

	// High confidence alias mug -> cup; per-key at most one per turn.
	mems, _ = ApplyMemory(mems, TurnInput{
		TurnID: "t2", Kind: KindManual, HasImage: true,
		Focus:      &Focus{Key: "mug", Detail: "杯把旁弧影", Confidence: 0.9},
		Validated:  &Validated{Focus: &Focus{Key: "mug", Detail: "杯把旁弧影", Confidence: 0.9}},
		ActualLine: "弧影缺了一块",
	})
	if len(mems) != 1 || mems[0].Origin != OriginSeen || *mems[0].Key != "cup" {
		t.Fatalf("expected canonical cup seen memory: %+v", mems)
	}

	// A second sighting of the same category only increases count; never confirms same object.
	mems, _ = ApplyMemory(mems, TurnInput{
		TurnID: "t3", Kind: KindManual, HasImage: true,
		Focus:      &Focus{Key: "cup", Detail: "另一只杯子", Confidence: 0.95},
		Validated:  &Validated{Focus: &Focus{Key: "cup", Detail: "另一只杯子", Confidence: 0.95}},
		ActualLine: "又是一只",
	})
	if len(mems) != 1 || mems[0].Count != 2 || mems[0].Detail != "杯把旁弧影" {
		t.Fatalf("repeat sighting must only probe: %+v", mems)
	}

	// said stores exact user text from the turn; no model-invented quote.
	mems, _ = ApplyMemory(mems, TurnInput{
		TurnID: "t4", Kind: KindText, UserText: "我刚下班", ActualLine: "辛苦了",
	})
	if len(mems) != 2 || mems[1].Origin != OriginSaid || mems[1].Detail != "我刚下班" {
		t.Fatalf("said memory mismatch: %+v", mems)
	}

	// shared requires explicit reply_to matching the pending wish turn.
	mems, _ = ApplyMemory(mems, TurnInput{
		TurnID: "t5", Kind: KindText, UserText: "转好了", ReplyTo: "wrong-id",
		Pending: &PendingWish{TurnID: "t2", Text: "转一点"}, ActualLine: "嗯",
	})
	if len(mems) != 2 {
		t.Fatalf("mismatched reply_to must not create shared: %+v", mems)
	}
	mems, _ = ApplyMemory(mems, TurnInput{
		TurnID: "t6", Kind: KindText, UserText: "转好了", ReplyTo: "t2",
		Pending: &PendingWish{TurnID: "t2", Text: "转一点"}, ActualLine: "合拢了",
	})
	if len(mems) != 3 || mems[2].Origin != OriginShared || len(mems[2].Evidence) != 2 {
		t.Fatalf("shared memory mismatch: %+v", mems)
	}

	// Recap prefers shared > said > seen and includes actual line only.
	recap := BuildRecap(mems)
	if len(recap) != 2 || recap[0].Detail != "转好了" || recap[0].Line != "合拢了" {
		t.Fatalf("unexpected recap: %+v", recap)
	}

	// Evidence pruning: when t2/t6 roll out, dependent memories lose support.
	pruned := PruneMemoriesForTurns(mems, []Turn{{ID: "t4"}, {ID: "t7"}})
	for _, m := range pruned {
		if m.Origin == OriginSeen {
			t.Fatalf("unsupported seen memory retained: %+v", m)
		}
	}
}

func TestPolicyBudgetCooldownWishExpiryAndDismiss(t *testing.T) {
	s := &Session{clock: func() time.Time { return time.UnixMilli(0) }}
	// Auto cooldown 12s boundary (eco default).
	if d := s.CheckBudget(KindAuto, WalkDefaultProfile, 1000); !d.Allowed {
		t.Fatal("first auto call should pass")
	}
	s.ReserveCall(KindAuto, 1000)
	if d := s.CheckBudget(KindAuto, WalkDefaultProfile, 1000+11999); d.Allowed || d.RetryMS != 1 || d.Reason != LimitReasonWindow {
		t.Fatalf("auto call before 12s must be rejected: %+v", d)
	}
	if d := s.CheckBudget(KindAuto, WalkDefaultProfile, 1000+12000); !d.Allowed {
		t.Fatalf("auto call at 12s must pass: %+v", d)
	}

	// Per-minute caps: 4 auto (eco), 20 total.
	s = &Session{clock: func() time.Time { return time.UnixMilli(0) }}
	for i := 0; i < AutoPerMinute; i++ {
		s.ReserveCall(KindAuto, int64(1000+i*12000))
	}
	if d := s.CheckBudget(KindAuto, WalkProfileEco, 1000+AutoPerMinute*12000); d.Allowed {
		t.Fatal("auto per-minute cap must hold")
	}
	if d := s.CheckBudget(KindManual, WalkDefaultProfile, 1000+AutoPerMinute*12000); !d.Allowed {
		t.Fatalf("manual should still pass under auto cap: %+v", d)
	}

	// Speak cooldown 10s boundary, manual bypasses.
	s = &Session{LastSpokenMS: 1000, clock: func() time.Time { return time.UnixMilli(0) }}
	if s.CheckAutoSpeakGate(KindAuto, 1000+9999) {
		t.Fatal("auto speak before 10s must be silent")
	}
	if !s.CheckAutoSpeakGate(KindAuto, 1000+10000) {
		t.Fatal("auto speak at 10s must pass")
	}
	if !s.CheckAutoSpeakGate(KindManual, 1000) {
		t.Fatal("manual must bypass cooldown")
	}

	// Wish expiry: 90s or after two subsequent image turns.
	wish := &PendingWish{TurnID: "t1", Text: "转一点", ExpiresAtMS: 1700000091000, CreatedMS: 1700000001000}
	s.PendingWish = wish
	s.UpdatePendingWish(1700000090999, false)
	if s.PendingWish == nil {
		t.Fatal("wish should survive before 90s")
	}
	s.UpdatePendingWish(1700000091000, false)
	if s.PendingWish != nil {
		t.Fatal("wish should expire at 90s")
	}
	s.PendingWish = &PendingWish{TurnID: "t2", Text: "转一点", ExpiresAtMS: 1700000091000, CreatedMS: 1700000001000}
	s.UpdatePendingWish(1700000002000, true)
	if s.PendingWish == nil {
		t.Fatal("wish should survive one image turn")
	}
	s.UpdatePendingWish(1700000003000, true)
	if s.PendingWish != nil {
		t.Fatal("wish should expire after two image turns")
	}

	// Dismiss suppresses new wishes for 60s.
	s.DismissWish(10000)
	if s.SuppressWishUntil != 70000 || s.CheckAutoSpeakGate(KindAuto, 69000) {
		t.Fatalf("dismiss suppression wrong: %+v", s)
	}
}

func TestConcurrentReplayBusyAndVersionConflict(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	var callCount atomic.Int32
	prov := &scriptedProvider{
		decisions: []*Decision{dSpeak("第一句"), dSpeak("第二句")},
		hook: func(_ int, _ context.Context) {
			callCount.Add(1)
			started <- struct{}{}
			<-release
		},
	}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)

	// First request blocks inside provider.
	firstID := nextReqID()
	var wg sync.WaitGroup
	var firstW *httptest.ResponseRecorder
	wg.Add(1)
	go func() {
		defer wg.Done()
		firstW = postTurnWithID(t, h, token, firstID, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	}()
	<-started

	// Concurrent replay with same request ID returns busy (in-flight, not committed yet).
	busy := postTurnWithID(t, h, token, firstID, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	if busy.Code != 409 || decodeAPIError(t, busy).Code != "busy" {
		t.Fatalf("in-flight replay should be busy: %d %s", busy.Code, busy.Body.String())
	}

	// Different ID while busy -> busy; stale version -> version_conflict.
	b2 := postTurn(t, h, token, turnFields{kind: "text", version: "0", text: "你好"})
	if b2.Code != 409 || decodeAPIError(t, b2).Code != "busy" {
		t.Fatalf("expected busy: %d %s", b2.Code, b2.Body.String())
	}
	close(release)
	wg.Wait()
	if firstW.Code != 200 {
		t.Fatalf("first turn failed: %d %s", firstW.Code, firstW.Body.String())
	}
	r1 := decodeResult(t, firstW)
	if r1.Version != 1 {
		t.Fatalf("expected version 1: %+v", r1)
	}

	// Replay committed ID -> identical result, no second model call.
	replay := postTurnWithID(t, h, token, firstID, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	if replay.Code != 200 {
		t.Fatalf("idempotent replay failed: %d %s", replay.Code, replay.Body.String())
	}
	rReplay := decodeResult(t, replay)
	if rReplay.Version != r1.Version || rReplay.TurnID != r1.TurnID || rReplay.Line == nil || *rReplay.Line != *r1.Line {
		t.Fatalf("replay mismatch: %+v vs %+v", rReplay, r1)
	}
	if callCount.Load() != 1 {
		t.Fatalf("replay must not call upstream; calls=%d", callCount.Load())
	}

	// Same request ID with different payload -> version_conflict / payload mismatch.
	conflict := postTurnWithID(t, h, token, firstID, turnFields{kind: "text", version: "0", text: "不同载荷"})
	if conflict.Code != 409 {
		t.Fatalf("payload conflict should be 409: %d %s", conflict.Code, conflict.Body.String())
	}

	// Stale version rejected before upstream call.
	stale := postTurn(t, h, token, turnFields{kind: "text", version: "0", text: "旧版本"})
	if stale.Code != 409 || decodeAPIError(t, stale).Code != "version_conflict" {
		t.Fatalf("stale version must be 409 version_conflict: %d %s", stale.Code, stale.Body.String())
	}
	if callCount.Load() != 1 {
		t.Fatalf("stale version must not call upstream")
	}
}

func TestEndAndDeleteRaceWithInflight(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	prov := &scriptedProvider{
		decisions: []*Decision{dSpeak("迟到的回复")},
		hook: func(_ int, _ context.Context) {
			started <- struct{}{}
			<-release
		},
	}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)

	turnDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		turnDone <- postTurn(t, h, token, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	}()
	<-started
	endW := postJSON(t, h, "/api/session/end", token, nextReqID(), map[string]any{})
	if endW.Code != 200 {
		t.Fatalf("end failed: %d %s", endW.Code, endW.Body.String())
	}
	close(release)
	turnW := <-turnDone
	if turnW.Code != 409 {
		t.Fatalf("late turn must not commit after end: %d %s", turnW.Code, turnW.Body.String())
	}
	s := m.sessionByToken(token)
	s.mu.Lock()
	v := s.Version
	turns := len(s.Turns)
	s.mu.Unlock()
	if turns != 0 || v != 1 {
		t.Fatalf("ended session mutated: version=%d turns=%d", v, turns)
	}

	// Delete cancels in-flight and removes the session.
	token2 := loginSession(t, h)
	release2 := make(chan struct{})
	started2 := make(chan struct{}, 2)
	prov2 := &scriptedProvider{
		decisions: []*Decision{dSpeak("不该提交")},
		hook: func(_ int, _ context.Context) {
			started2 <- struct{}{}
			<-release2
		},
	}
	m2 := NewManager(cfg, prov2)
	h2 := NewHandler(cfg, m2)
	tok := loginSession(t, h2)
	done2 := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done2 <- postTurn(t, h2, tok, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	}()
	<-started2
	req := httptest.NewRequest(http.MethodDelete, "/api/session", nil)
	req.Host = "127.0.0.1:8787"
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("X-Request-Id", nextReqID())
	delW := httptest.NewRecorder()
	h2.ServeHTTP(delW, req)
	if delW.Code != 204 {
		t.Fatalf("delete failed: %d %s", delW.Code, delW.Body.String())
	}
	close(release2)
	<-done2
	if m2.sessionByToken(tok) != nil {
		t.Fatal("deleted session still present")
	}
	_ = token2
}

func TestHTTPErrorsImageAndMIMEValidation(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	prov := &scriptedProvider{decisions: []*Decision{dSpeak("收到")}}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)

	// Missing X-Request-Id on POST -> 400.
	r := httptest.NewRequest(http.MethodPost, "/api/turns", nil)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 400 {
		t.Fatalf("missing request id should be 400: %d", w.Code)
	}

	// Wrong Content-Type -> 415.
	r = httptest.NewRequest(http.MethodPost, "/api/turns", strings.NewReader(`{}`))
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Request-Id", nextReqID())
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 415 {
		t.Fatalf("expected 415: %d %s", w.Code, w.Body.String())
	}

	// Fake JPEG MIME but text bytes -> 415, no memory written.
	w = postTurn(t, h, token, turnFields{kind: "manual", version: "0", imageBytes: []byte("not a jpeg")})
	if w.Code != 415 {
		t.Fatalf("forged JPEG must be 415: %d %s", w.Code, w.Body.String())
	}
	s := m.sessionByToken(token)
	s.mu.Lock()
	memCount, calls := len(s.Memories), s.TotalCalls
	s.mu.Unlock()
	if memCount != 0 || calls != 0 {
		t.Fatalf("failed turn wrote state: memories=%d calls=%d", memCount, calls)
	}

	// Oversized image (> 1MiB) -> 413.
	big := bytes.Repeat([]byte{0xff, 0xd8, 0xff}, MaxImageBytes/3+10)
	w = postTurn(t, h, token, turnFields{kind: "manual", version: "0", imageBytes: big})
	if w.Code != 413 {
		t.Fatalf("oversized image must be 413: %d %s", w.Code, w.Body.String())
	}

	// Image dimension > 960 -> 415.
	w = postTurn(t, h, token, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 961, 10)})
	if w.Code != 415 {
		t.Fatalf("oversized dimension must be 415: %d %s", w.Code, w.Body.String())
	}

	// Missing image on manual/text-empty -> 400.
	w = postTurn(t, h, token, turnFields{kind: "manual", version: "0"})
	if w.Code != 400 {
		t.Fatalf("manual without image must be 400: %d", w.Code)
	}
	w = postTurn(t, h, token, turnFields{kind: "text", version: "0"})
	if w.Code != 400 {
		t.Fatalf("text without text must be 400: %d", w.Code)
	}
	w = postTurn(t, h, token, turnFields{kind: "text", version: "0", text: strings.Repeat("字", 161)})
	if w.Code != 400 {
		t.Fatalf("text over 160 chars must be 400: %d", w.Code)
	}

	// Live mode forbids sample.
	w = postTurn(t, h, token, turnFields{kind: "sample", version: "0", sampleID: "cup"})
	if w.Code != 400 {
		t.Fatalf("sample in Live mode must be 400: %d", w.Code)
	}

	// Origin enforcement: no cross-origin.
	r = httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Origin", "http://evil.example")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatalf("foreign Origin must be 403: %d", w.Code)
	}
}

func TestFailedTurnDoesNotWriteMemoryOrVersion(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	prov := &scriptedProvider{
		errs: []error{errBadDecision, context.DeadlineExceeded, &upstreamStatusError{status: 429}},
	}
	m := NewManager(cfg, prov)
	h := NewHandler(cfg, m)
	token := loginSession(t, h)

	for i, want := range []int{502, 504, 429} {
		w := postTurn(t, h, token, turnFields{kind: "text", version: "0", text: "测试"})
		if w.Code != want {
			t.Fatalf("case %d: want %d got %d %s", i, want, w.Code, w.Body.String())
		}
	}
	s := m.sessionByToken(token)
	s.mu.Lock()
	ver, mems, calls := s.Version, len(s.Memories), s.TotalCalls
	s.mu.Unlock()
	if ver != 0 || mems != 0 || calls != 3 {
		t.Fatalf("failed turns must not commit version/memory but must count budget: ver=%d mems=%d calls=%d", ver, mems, calls)
	}
}

func TestYeah14RequiresPasswordAndAdminEndpoints(t *testing.T) {
	root := t.TempDir()
	archive, err := OpenArchiveStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	cfg := testConfig(ModeDemo, RealClock)
	cfg.Archive = archive
	cfg.AdminPassword = "fixture-admin-secret"
	m := NewManager(cfg, DemoProvider{})
	h := NewHandler(cfg, m)
	body := map[string]any{"consent": true, "username": "yeah14"}
	if got := postJSON(t, h, "/api/sessions", "", nextReqID(), body); got.Code != http.StatusUnauthorized {
		t.Fatalf("yeah14 without password: %d %s", got.Code, got.Body.String())
	}
	body["password"] = "wrong"
	if got := postJSON(t, h, "/api/sessions", "", nextReqID(), body); got.Code != http.StatusUnauthorized {
		t.Fatalf("yeah14 wrong password: %d", got.Code)
	}
	ordinary := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "username": "ordinary"})
	if ordinary.Code != http.StatusCreated {
		t.Fatalf("ordinary login: %d", ordinary.Code)
	}
	var ordinaryToken struct {
		Token string `json:"session_token"`
	}
	_ = json.Unmarshal(ordinary.Body.Bytes(), &ordinaryToken)
	if got := getWithToken(t, h, "/api/admin/users", ordinaryToken.Token, nextReqID()); got.Code != http.StatusUnauthorized {
		t.Fatalf("ordinary user accessed admin: %d", got.Code)
	}
	login := postJSON(t, h, "/api/admin/login", "", nextReqID(), map[string]any{"password": "fixture-admin-secret"})
	if login.Code != http.StatusCreated {
		t.Fatalf("admin login: %d %s", login.Code, login.Body.String())
	}
	var admin struct {
		Token   string `json:"session_token"`
		IsAdmin bool   `json:"is_admin"`
	}
	_ = json.Unmarshal(login.Body.Bytes(), &admin)
	if !admin.IsAdmin {
		t.Fatal("admin identity not set")
	}
	if got := getWithToken(t, h, "/api/admin/users", admin.Token, nextReqID()); got.Code != http.StatusOK {
		t.Fatalf("admin user listing: %d %s", got.Code, got.Body.String())
	}
	const memoryPath = "/api/admin/memories?username=ordinary"
	if err := archive.saveLongMemories("ordinary", []Memory{{ID: "test", Detail: "海边", LongTerm: true, LastAtMS: m.nowMS()}}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{ordinaryToken.Token, 401}, {admin.Token, 204}} {
		req := httptest.NewRequest(http.MethodDelete, memoryPath, nil)
		req.Host = "127.0.0.1:8787"
		req.Header.Set("Authorization", "Bearer "+tc.token)
		req.Header.Set("X-Request-Id", nextReqID())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Fatalf("memory deletion: %d, want %d", w.Code, tc.want)
		}
		got := getWithToken(t, h, memoryPath, admin.Token, nextReqID())
		if got.Code != 200 || strings.Contains(got.Body.String(), "海边") != (tc.want == 401) {
			t.Fatalf("memory listing: %s", got.Body.String())
		}
	}
	body["password"] = cfg.AdminPassword
	userLogin := postJSON(t, h, "/api/sessions", "", nextReqID(), body)
	if userLogin.Code != http.StatusCreated {
		t.Fatalf("protected user login: %d", userLogin.Code)
	}
	for _, path := range []string{"/api/archive", "/api/archive/history", "/api/archive/dialogue", "/api/archive/image"} {
		if got := getWithToken(t, h, path+"?username=YEAH14", ordinaryToken.Token, nextReqID()); got.Code != http.StatusUnauthorized {
			t.Fatalf("protected archive %s: %d", path, got.Code)
		}
	}
	deleteReq := httptest.NewRequest(http.MethodPost, "/api/admin/delete-user", strings.NewReader(`{"username":"yeah14"}`))
	deleteReq.Host = "127.0.0.1:8787"
	deleteReq.Header.Set("Authorization", "Bearer "+admin.Token)
	deleteReq.Header.Set("X-Request-Id", nextReqID())
	deleteRec := httptest.NewRecorder()
	h.ServeHTTP(deleteRec, deleteReq)
	if deleteRec.Code != http.StatusForbidden {
		t.Fatalf("superuser deletion was allowed: %d", deleteRec.Code)
	}
}

func TestSessionExpiryAndMaxSessions(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeDemo, clockPtr(clk))
	m := NewManager(cfg, DemoProvider{})
	h := NewHandler(cfg, m)
	var tokens []string
	for i := 0; i < MaxSessions; i++ {
		body := map[string]any{"consent": true, "username": fmt.Sprintf("tester%d", i)}
		w := postJSON(t, h, "/api/sessions", "", nextReqID(), body)
		if w.Code != 201 {
			t.Fatalf("session %d create: %d %s", i, w.Code, w.Body.String())
		}
		var result struct {
			Token string `json:"session_token"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		tokens = append(tokens, result.Token)
	}
	w := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "username": "tester"})
	if w.Code != 429 {
		t.Fatalf("max sessions must return 429: %d %s", w.Code, w.Body.String())
	}
	atomic.AddInt64(clk, int64(SessionIdle/time.Millisecond)+1000)
	w = postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "username": "tester"})
	if w.Code != 201 {
		t.Fatalf("expired sessions should free slots: %d %s", w.Code, w.Body.String())
	}
	g := getWithToken(t, h, "/api/session", tokens[0], nextReqID())
	if g.Code != 401 {
		t.Fatalf("expired token must be 401: %d", g.Code)
	}
}

func TestDemoPrivateImageNeverSentToModel(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeDemo, clockPtr(clk))
	m := NewManager(cfg, DemoProvider{})
	h := NewHandler(cfg, m)
	token := loginSession(t, h)
	w := postTurn(t, h, token, turnFields{kind: "manual", version: "0", imageBytes: sampleJPEG(t, 32, 32)})
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	res := decodeResult(t, w)
	if res.Line == nil || !strings.Contains(*res.Line, "样例") {
		t.Fatalf("demo manual should state sample mode only: %+v", res.Line)
	}
	s := m.sessionByToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.Memories) != 0 {
		t.Fatalf("demo private image must not write seen memory: %+v", s.Memories)
	}
}

func TestLiveProviderHTTPAdapter(t *testing.T) {
	var gotAuth, gotBody string
	var status int
	var response string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	defer srv.Close()
	p := &LiveProvider{
		ChatURL: srv.URL, Model: "test-vision", APIKey: "secret",
		SystemPrompt: SystemPromptV1, Client: srv.Client(),
	}
	status = 200
	response = `{"choices":[{"message":{"content":"{\"action\":\"speak\",\"reason\":\"new_detail\",\"line\":\"光斑挪了\"}"}}]}`
	d, err := p.Decide(context.Background(), PromptContext{Kind: KindManual}, TurnInput{
		Kind: KindManual, HasImage: true, Image: sampleJPEG(t, 16, 16),
	})
	if err != nil || d == nil || d.Line == nil || *d.Line != "光斑挪了" {
		t.Fatalf("live decide failed: %+v err=%v", d, err)
	}
	if gotAuth != "Bearer secret" || !strings.Contains(gotBody, "data:image/jpeg;base64,") || !strings.Contains(gotBody, "json_object") {
		t.Fatalf("upstream request wrong: auth=%q body=%q", gotAuth, gotBody)
	}

	response = `{"choices":[{"message":{"content":"not json"}}]}`
	if _, err := p.Decide(context.Background(), PromptContext{Kind: KindText}, TurnInput{Kind: KindText}); !errors.Is(err, errBadDecision) {
		t.Fatalf("invalid JSON must yield errBadDecision: %v", err)
	}
	status = 429
	if _, err := p.Decide(context.Background(), PromptContext{Kind: KindText}, TurnInput{Kind: KindText}); err == nil {
		t.Fatal("429 must yield error")
	}
	if _, err := NewLiveProvider(Config{ChatURL: "http://insecure.example/v1/chat/completions", Model: "m", APIKey: "k"}); err == nil {
		t.Fatal("HTTP upstream must be rejected")
	}
}

func TestStaticHandlerNeverExposesRoot(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "index.html"), []byte("<html>ok</html>"), 0600)
	_ = os.WriteFile(filepath.Join(dir, "app.js"), []byte("console.log(1)"), 0600)
	h := StaticHandler(dir)
	for _, path := range []string{"/", "/index.html", "/app.js"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/.env.local", "/../secret.txt", "/go.mod", "/%2e%2e/go.mod"} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 404 {
			t.Fatalf("must not expose %s: %d", path, w.Code)
		}
	}
}
