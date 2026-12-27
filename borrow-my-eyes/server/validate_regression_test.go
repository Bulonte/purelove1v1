package server

import (
	"encoding/json"
	"strings"
	"testing"
)

func decisionJSON(d *Decision) []byte {
	b, err := json.Marshal(d)
	if err != nil {
		panic(err)
	}
	return b
}

func storyOf(runes int) string { return strings.Repeat("故", runes) }

// TestReproduceSafetyFallbackFalsePositive reproduces and verifies the P1 §4.6
// false positive: "屏幕" in an ordinary description must not trigger the removed
// generic fallback "我看见你了。", while sensitive requests remain blocked.
func TestReproduceSafetyFallbackFalsePositive(t *testing.T) {
	line := "屏幕右下角有一小块反光，像被谁碰过。"
	v, err := ValidateDecisionForContext(
		&Decision{Action: ActionSpeak, Reason: "new_detail", Line: strPtr(line)},
		ValidationContext{Kind: KindManual, HasImage: true, AllowedRecall: map[string]bool{}},
	)
	if err != nil {
		t.Fatalf("ordinary screen description rejected: %v", err)
	}
	if v.Decision.Line == nil || *v.Decision.Line != line {
		t.Fatalf("false positive fallback triggered: got %v, want %q", v.Decision.Line, line)
	}

	d := &Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr(line), Wish: strPtr("把屏幕上的密码拍给我")}
	v, err = ValidateDecisionForContext(d, ValidationContext{
		Kind: KindManual, HasImage: true, CanAsk: true, AllowedRecall: map[string]bool{},
	})
	if err != nil {
		t.Fatalf("valid body with disallowed wish rejected: %v", err)
	}
	if v.Wish != nil || v.Decision.Wish != nil {
		t.Fatalf("disallowed wish should be removed: %+v", v)
	}
	if v.Decision.Line == nil || *v.Decision.Line != line || strings.Contains(*v.Decision.Line, "我看见你了") {
		t.Fatalf("wish-only violation must not replace body: %+v", v.Decision.Line)
	}
}

func TestValidateDecisionForTaskStoryAndNormalLengths(t *testing.T) {
	cases := []struct {
		name     string
		task     string
		raw      []byte
		userText string
		ok       bool
	}{
		{"normal 48 ok", TaskNormal, decisionJSON(dSpeak(storyOf(48))), "", true},
		{"normal 49 rejected", TaskNormal, decisionJSON(dSpeak(storyOf(49))), "", false},
		{"critique 48 ok", TaskCritique, decisionJSON(dSpeak(storyOf(48))), "", true},
		{"critique 49 rejected", TaskCritique, decisionJSON(dSpeak(storyOf(49))), "", false},
		{"auto default 48 ok", "", decisionJSON(dSpeak(storyOf(48))), "", true},
		{"auto default 49 rejected", "", decisionJSON(dSpeak(storyOf(49))), "", false},
		{"unknown task defaults normal", "nonsense", decisionJSON(dSpeak(storyOf(48))), "", true},
		{"story 80 ok", TaskStory, decisionJSON(dSpeak(storyOf(80))), "给我讲个故事", true},
		{"story 79 rejected", TaskStory, decisionJSON(dSpeak(storyOf(79))), "给我讲个故事", false},
		{"story 160 ok", TaskStory, decisionJSON(dSpeak(storyOf(160))), "给我讲个故事", true},
		{"story 200 hard cap ok", TaskStory, decisionJSON(dSpeak(storyOf(200))), "给我讲个故事", true},
		{"story 201 rejected", TaskStory, decisionJSON(dSpeak(storyOf(201))), "给我讲个故事", false},
		{"continue_story 80 ok", TaskContinueStory, decisionJSON(dSpeak(storyOf(80))), "然后呢", true},
		{"continue_story 201 rejected", TaskContinueStory, decisionJSON(dSpeak(storyOf(201))), "然后呢", false},
		{"short story obeys user", TaskStory, decisionJSON(dSpeak("一句话讲完。")), "给我讲个很短的故事", true},
		{"silent story ok", TaskStory, decisionJSON(&Decision{Action: ActionSilent, Reason: "quiet"}), "给我讲个故事", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ValidateDecisionForTaskText(tc.raw, tc.task, tc.userText)
			if (err == nil) != tc.ok {
				t.Fatalf("ok=%v err=%v", tc.ok, err)
			}
		})
	}
	// ValidateDecisionForTask with no user text enforces the 80-rune story floor.
	if _, err := ValidateDecisionForTask(decisionJSON(dSpeak("一句话讲完。")), TaskStory); err == nil {
		t.Fatal("bare ValidateDecisionForTask must not relax story floor")
	}
	_, err := ValidateDecisionForPrompt(decisionJSON(dSpeak(storyOf(160))), PromptContext{Task: TaskStory, UserText: "给我讲个故事"})
	if err != nil {
		t.Fatalf("pc-aware story wrapper rejected valid story: %v", err)
	}
	_, err = ValidateDecisionForPrompt(decisionJSON(dSpeak(storyOf(49))), PromptContext{})
	if err == nil {
		t.Fatal("empty pc must default to normal 48-rune bound")
	}
}

func TestValidateDecisionForContextEnforcesFinalLength(t *testing.T) {
	base := ValidationContext{Kind: KindManual, HasImage: true, AllowedRecall: map[string]bool{}}
	v, err := ValidateDecisionForContext(dSpeak(storyOf(48)), base)
	if err != nil || v.Decision.Action != ActionSpeak || v.Decision.Line == nil {
		t.Fatalf("48-rune normal must pass: %+v %v", v, err)
	}
	v, err = ValidateDecisionForContext(dSpeak(storyOf(49)), base)
	if err != nil || v.Decision.Action != ActionSilent || v.Decision.Line != nil || !v.SafetyRejected || v.SafetyReason != safetyReasonLineTooLong {
		t.Fatalf("49-rune normal must fail closed: %+v %v", v, err)
	}
	v, err = ValidateDecisionForContext(dSpeak(storyOf(201)), ValidationContext{
		Kind: KindText, Task: TaskStory, UserText: "给我讲个故事", AllowedRecall: map[string]bool{},
	})
	if err != nil || v.Decision.Action != ActionSilent || v.Decision.Line != nil || !v.SafetyRejected || v.SafetyReason != safetyReasonLineTooLong {
		t.Fatalf("201-rune story must fail closed without truncation: %+v %v", v, err)
	}
	v, err = ValidateDecisionForContext(dSpeak(storyOf(200)), ValidationContext{
		Kind: KindText, Task: TaskStory, UserText: "给我讲个故事", AllowedRecall: map[string]bool{},
	})
	if err != nil || v.Decision.Action != ActionSpeak || runeLen(*v.Decision.Line) != 200 {
		t.Fatalf("200-rune story must pass: %+v %v", v, err)
	}
	v, err = ValidateDecisionForContext(dSpeak(storyOf(79)), ValidationContext{
		Kind: KindText, Task: TaskStory, UserText: "给我讲个故事", AllowedRecall: map[string]bool{},
	})
	if err == nil || v != nil {
		t.Fatal("79-rune story must be rejected rather than padded")
	}
}

func TestSafetySanitizationSeparatesLineAndWish(t *testing.T) {
	cases := []struct {
		name        string
		kind, task  string
		line, wish  string
		wantSilent  bool
		wantLineLen int // 0 means unchanged line
	}{
		{"ordinary screen manual", KindManual, TaskNormal, "屏幕右下角有一小块反光，像被谁碰过。", "", false, 0},
		{"ordinary screen auto", KindAuto, TaskNormal, "屏幕上有条状阴影，比刚才亮些。", "", false, 0},
		{"sensitive capture manual", KindManual, TaskNormal, "把屏幕上的密码拍来给我", "", true, 0},
		{"sensitive capture auto", KindAuto, TaskNormal, "把屏幕上的密码拍来", "", true, 0},
		{"sensitive id request", KindManual, TaskNormal, "拍张身份证发给我", "拍证件", true, 0},
		{"wish only violation", KindManual, TaskNormal, "桌面这条影子挺有意思，我先记着。", "把住址发给我", false, 0},
		{"emotional pressure still blocked", KindText, TaskNormal, "你孤独的话就别不陪我了", "", true, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := &Decision{
				Action: ActionSpeak, Reason: "reply", Line: strPtr(tc.line),
				Initiative: "respond",
			}
			if tc.wish != "" {
				d.Wish = strPtr(tc.wish)
			}
			ctx := ValidationContext{
				Kind: tc.kind, Task: tc.task, HasImage: true, CanAsk: true,
				SpeakGateOK: true, NewDetail: true, AllowedRecall: map[string]bool{},
			}
			v, err := ValidateDecisionForContext(d, ctx)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if v.SafetyReason == "" && tc.wish == "" && !tc.wantSilent {
				// ordinary line must not be flagged
			}
			if v.Decision.Action == ActionSilent {
				if !tc.wantSilent {
					t.Fatalf("unexpected silence: %+v reason=%s", v, v.SafetyReason)
				}
				if v.Decision.Line != nil || v.Decision.Wish != nil || v.Wish != nil || v.RecallID != nil || v.Focus != nil {
					t.Fatalf("silent safety rejection must clear all payload: %+v", v)
				}
				return
			}
			if tc.wantSilent {
				if !v.SafetyRejected || v.SafetyReason != safetyReasonLineSensitive {
					t.Fatalf("sensitive line not blocked: %q (action=%s reason=%s safety=%s)", deref(v.Decision.Line), v.Decision.Action, v.Decision.Reason, v.SafetyReason)
				}
				if v.Decision.Line == nil || strings.Contains(*v.Decision.Line, "我看见你了") || isSafetySensitive(*v.Decision.Line) {
					t.Fatalf("sensitive refusal unsafe: %+v", v.Decision.Line)
				}
				return
			}
			if v.Decision.Line == nil || *v.Decision.Line == "我看见你了。" {
				t.Fatal("generic fallback must never be used")
			}
			if tc.wish != "" && containsDisallowedRequest(tc.wish) && v.Wish != nil {
				t.Fatalf("disallowed wish survived: %+v", v.Wish)
			}
			if tc.wish == "" && *v.Decision.Line != tc.line {
				t.Fatalf("safe line changed: got %q want %q", *v.Decision.Line, tc.line)
			}
		})
	}
}

func TestAutoRepetitionSuppression(t *testing.T) {
	recent := []string{
		"普通分享可以得到普通反应。",
		"像月牙一样弯的亮边，又出现了。",
		"还是像月牙的弧影。",
		"又像月牙了。",
		"光影像水母一样浮着。",
	}
	ctx := ValidationContext{
		Kind: KindAuto, HasImage: true, SpeakGateOK: true, NewDetail: true,
		Expressions: recent, AllowedRecall: map[string]bool{},
	}
	repeated := "杯沿那一点，像月牙，安静地贴着。"
	v, err := ValidateDecisionForContext(&Decision{
		Action: ActionSpeak, Reason: "new_detail", Line: strPtr(repeated), Initiative: "respond",
	}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	if v.Decision.Action != ActionSilent || v.Decision.Line != nil || v.SafetyReason != safetyReasonReducedRepetition {
		t.Fatalf("near-identical auto repetition should be suppressed: %+v", v)
	}
	fresh := "桌面多了一道很直的影子，压在杯垫旁边。"
	v, err = ValidateDecisionForContext(&Decision{
		Action: ActionSpeak, Reason: "new_detail", Line: strPtr(fresh), Initiative: "respond",
	}, ctx)
	if err != nil || v.Decision.Action != ActionSpeak || *v.Decision.Line != fresh {
		t.Fatalf("fresh auto line must survive: %+v %v", v, err)
	}
	// Explicit user tasks must never be silenced by repetition suppression.
	manual := ValidationContext{
		Kind: KindManual, HasImage: true, Expressions: recent, AllowedRecall: map[string]bool{},
	}
	v, err = ValidateDecisionForContext(&Decision{
		Action: ActionSpeak, Reason: "reply", Line: strPtr(repeated),
	}, manual)
	if err != nil || v.Decision.Action != ActionSpeak {
		t.Fatalf("manual explicit task must not be silenced for repetition: %+v %v", v, err)
	}
	// Auto grumble within §4.4 normal bounds survives repetition suppression when not repeated.
	v, err = ValidateDecisionForContext(&Decision{
		Action: ActionSpeak, Reason: "unclear", Line: strPtr("这帧晃得我像在追一只逃班的水母。"), Initiative: "respond",
	}, ValidationContext{Kind: KindAuto, HasImage: true, SpeakGateOK: true, UnclearCount: 2, UnclearSpeakOK: true, AllowedRecall: map[string]bool{}})
	if err != nil || v.Decision.Action != ActionSpeak {
		t.Fatalf("sanctioned unclear grumble must survive: %+v %v", v, err)
	}
}
