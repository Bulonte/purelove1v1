package server

import (
	"net/http"
	"strings"
	"testing"
)

func TestCompanionGateAndSessionBinding(t *testing.T) {
	s := &Session{Status: StatusActive, CreatedMS: 1000}
	s.companion.lastUserMS = 1000
	pc := PromptContext{Kind: KindAuto, NowMS: 1000 + naturalIdle.Milliseconds() - 1, SpeakGateOK: true, Image: []byte{1}}
	if got := s.companionGate(&pc); got != "quiet" {
		t.Fatalf("unbound default: %s", got)
	}
	run := "0123456789abcdef0123456789abcdef"
	if !s.companion.bind(run, companionNatural) {
		t.Fatal("bind")
	}
	initial := PromptContext{Kind: KindAuto, NowMS: 1000 + naturalIdle.Milliseconds() - 1, SpeakGateOK: true, Image: []byte{1}}
	if got := (&Session{Status: StatusActive, CreatedMS: 1000, companion: s.companion}).companionGate(&initial); got != "idle" {
		t.Fatalf("initial idle before edge: %s", got)
	}
	if got := s.companionGate(&pc); got != "idle" {
		t.Fatalf("before boundary: %s", got)
	}
	pc.NowMS++
	if got := s.companionGate(&pc); got != "allowed" || !pc.ProactiveAllowed {
		t.Fatalf("at boundary: %s %+v", got, pc)
	}
	if s.companion.bind(run, companionQuiet) {
		t.Fatal("same run mode change accepted")
	}
	fresh := "fedcba9876543210fedcba9876543210"
	if !s.companion.bind(fresh, companionNatural) {
		t.Fatal("fresh run rejected")
	}
	if s.companion.bind(run, companionNatural) {
		t.Fatal("replayed prior run accepted")
	}
}

func TestProactiveValidationIsSourceBound(t *testing.T) {
	base := ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, NewDetail: true, CompanionMode: companionNatural, ProactiveAllowed: true, AllowedRecall: map[string]bool{"m1": true}, ProactiveMemoryID: "m1"}
	d := &Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr("杯沿亮了一点。"), Focus: &Focus{Key: "cup", Detail: "杯沿亮点", Confidence: .95}, Initiative: "continue", SourceID: "current_scene"}
	v, err := ValidateDecisionForContext(d, base)
	if err != nil || !v.Proactive {
		t.Fatalf("valid continuation: %+v %v", v, err)
	}
	cases := []struct {
		name string
		edit func(*Decision, *ValidationContext)
	}{
		{"closed gate", func(_ *Decision, c *ValidationContext) { c.ProactiveAllowed = false }},
		{"unknown source", func(d *Decision, _ *ValidationContext) { d.SourceID = "invented" }},
		{"question", func(d *Decision, _ *ValidationContext) { d.Line = strPtr("你看到了吗？") }},
		{"wish", func(d *Decision, _ *ValidationContext) { d.Wish = strPtr("给我看看窗外") }},
		{"chatty disabled", func(d *Decision, c *ValidationContext) { c.CompanionMode = "chatty" }},
		{"empty", func(d *Decision, _ *ValidationContext) { d.Line = strPtr("") }},
		{"pending wish", func(_ *Decision, c *ValidationContext) { c.HasPendingWish = true }},
		{"global gate", func(_ *Decision, c *ValidationContext) { c.SpeakGateOK = false }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := *d
			c := base
			tc.edit(&x, &c)
			out, e := ValidateDecisionForContext(&x, c)
			if e != nil || out.Decision.Action != ActionSilent || !out.ProactiveRejected {
				t.Fatalf("must fail closed: %+v %v", out, e)
			}
		})
	}
	recall := &Decision{Action: ActionSpeak, Reason: "return", Line: strPtr("你说过喜欢海边。"), RecallID: strPtr("m1"), Initiative: "recall", SourceID: "m1"}
	v, err = ValidateDecisionForContext(recall, base)
	if err != nil || !v.Proactive {
		t.Fatalf("valid recall: %+v %v", v, err)
	}
}

func TestManualReserveBlocksAutoAdmission(t *testing.T) {
	s := &Session{TotalCalls: TotalCallsPerGame - AutoManualReserve}
	if d := s.CheckBudget(KindAuto, WalkProfileSensitive, 1000); d.Allowed || d.Reason != LimitReasonManualReserve {
		t.Fatalf("auto reserve: %+v", d)
	}
	if d := s.CheckBudget(KindManual, WalkDefaultProfile, 1000); !d.Allowed {
		t.Fatalf("manual reserve must remain usable: %+v", d)
	}
}

func TestAutoRunBindingRejectsModeChanges(t *testing.T) {
	clk := fixedClock(1_700_000_000_000)
	cfg := testConfig(ModeLive, clockPtr(clk))
	h := NewHandler(cfg, NewManager(cfg, &scriptedProvider{}))
	token := loginSession(t, h)
	img := sampleJPEG(t, 20, 20)
	run := "0123456789abcdef0123456789abcdef"
	w := postTurn(t, h, token, turnFields{kind: KindAuto, version: "0", walkProfile: WalkProfileNormal, companionMode: companionNatural, companionRun: run, imageBytes: img})
	if w.Code != http.StatusOK {
		t.Fatalf("first auto: %d %s", w.Code, w.Body.String())
	}
	*clk += 6000
	w = postTurn(t, h, token, turnFields{kind: KindAuto, version: "1", walkProfile: WalkProfileNormal, companionMode: companionQuiet, companionRun: run, imageBytes: img})
	if w.Code != http.StatusConflict {
		t.Fatalf("mode switch: %d %s", w.Code, w.Body.String())
	}
}

func TestCommittedUserTurnQuietlyLowersCompanionMode(t *testing.T) {
	c := companionState{}
	c.record(&TurnRequest{Kind: KindAuto}, &Validated{Decision: &Decision{Action: ActionSilent}}, 2000)
	if c.lastUserMS != 0 {
		t.Fatal("auto silent reset user idle")
	}
	c.record(&TurnRequest{Kind: KindText, Text: "安静点"}, &Validated{Decision: &Decision{Action: ActionSpeak, Line: strPtr("好。")}}, 3000)
	if c.responsesSince != 1 {
		t.Fatalf("actual assistant reply not counted: %+v", c)
	}
	if c.lastUserMS != 3000 || !c.quietRequested {
		t.Fatalf("quiet request not honored: %+v", c)
	}
}

func TestPromptInitiativeContract(t *testing.T) {
	p := FormatPrompt(PromptContext{Kind: KindAuto, CompanionMode: companionNatural, ProactiveAllowed: true, ProactiveMemoryID: "m1"})
	for _, s := range []string{"proactive_allowed: true", "source_id: current_scene", "source_id: \"m1\"", "initiative"} {
		if !strings.Contains(p, s) {
			t.Fatalf("prompt missing %q", s)
		}
	}
}
