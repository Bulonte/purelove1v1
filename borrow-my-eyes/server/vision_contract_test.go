package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestLiveProviderQwen4MaxContractOffline(t *testing.T) {
	var got map[string]any
	var gotAuth string
	var calls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		gotAuth = r.Header.Get("Authorization")
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"model":"qwen4-max","choices":[{"finish_reason":"stop","message":{"content":"{\"action\":\"speak\",\"reason\":\"reply\",\"line\":\"杯子旁边有条阴影\"}"}}]}`)
	}))
	defer srv.Close()

	cfg := Config{
		ChatURL:         srv.URL,
		Model:           "qwen4-max",
		APIKey:          "test-only-secret",
		EnableThinking:  nil,
		MaxTokens:       350,
		StoryMaxTokens:  768,
		UpstreamTimeout: 8 * time.Second,
	}
	p, err := NewLiveProvider(cfg)
	if err != nil {
		t.Fatalf("NewLiveProvider: %v", err)
	}
	p.Client = srv.Client()
	img := []byte{0xff, 0xd8, 0xff, 0xd9}
	pc := PromptContext{Kind: KindManual, Task: TaskNormal}
	d, err := p.Decide(context.Background(), pc, TurnInput{Kind: KindManual, HasImage: true, Image: img})
	if err != nil || d == nil || d.Line == nil || *d.Line != "杯子旁边有条阴影" {
		t.Fatalf("normal image decide: d=%+v err=%v", d, err)
	}
	if gotAuth != "Bearer test-only-secret" {
		t.Fatalf("unexpected auth header")
	}
	if got["model"] != "qwen4-max" || got["temperature"] != float64(0.4) || got["max_tokens"] != float64(350) {
		t.Fatalf("unexpected model params: %+v", got)
	}
	if _, ok := got["enable_thinking"]; ok {
		t.Fatalf("enable_thinking must be omitted when unset: %+v", got)
	}
	rf, ok := got["response_format"].(map[string]any)
	if !ok || rf["type"] != "json_object" {
		t.Fatalf("json_object required: %+v", got["response_format"])
	}
	msgs, ok := got["messages"].([]any)
	if !ok || len(msgs) != 2 {
		t.Fatalf("expected exactly two messages: %+v", got["messages"])
	}
	userMsg, ok := msgs[1].(map[string]any)
	if !ok {
		t.Fatalf("user message malformed")
	}
	parts, ok := userMsg["content"].([]any)
	if !ok || len(parts) != 2 {
		t.Fatalf("expected text + image parts: %+v", userMsg["content"])
	}
	imagePart, ok := parts[1].(map[string]any)
	if !ok || imagePart["type"] != "image_url" {
		t.Fatalf("image part missing")
	}
	imageURL, ok := imagePart["image_url"].(map[string]any)
	if !ok || imageURL["url"] != "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(img) {
		t.Fatalf("image data URI missing: %+v", imagePart)
	}
	if imageURL["detail"] != "low" {
		t.Fatalf("expected low image detail: %+v", imageURL)
	}
	textPart, ok := parts[0].(map[string]any)
	if !ok || !strings.Contains(textPart["text"].(string), "JSON") {
		t.Fatalf("JSON keyword missing in prompt")
	}
	if calls != 1 {
		t.Fatalf("expected single upstream call, got %d", calls)
	}

	// Story task uses a larger output budget with the same single-call structure.
	storyLine := strings.Repeat("灯", 120)
	storyResp := `{"choices":[{"finish_reason":"stop","message":{"content":"{\"action\":\"speak\",\"reason\":\"reply\",\"line\":\"` + storyLine + `\"}"}}]}`
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, storyResp)
	})
	_, err = p.Decide(context.Background(), PromptContext{Kind: KindText, Task: TaskStory}, TurnInput{Kind: KindText})
	if err != nil {
		t.Fatalf("story decide: %v", err)
	}
	if got["max_tokens"] != float64(768) {
		t.Fatalf("story budget should be 768, got %+v", got["max_tokens"])
	}
	if _, ok := got["image_url"]; ok {
		t.Fatal("text-only request must not include image")
	}
}

func TestLiveProviderThinkingToggleIsConfigDriven(t *testing.T) {
	check := func(enable *bool, wantPresent bool, wantValue bool) {
		t.Helper()
		var got map[string]any
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &got)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"{\"action\":\"silent\",\"reason\":\"quiet\",\"line\":null}"}}]}`)
		}))
		defer srv.Close()
		p, err := NewLiveProvider(Config{ChatURL: srv.URL, Model: "qwen4-max", APIKey: "k", EnableThinking: enable})
		if err != nil {
			t.Fatalf("NewLiveProvider: %v", err)
		}
		p.Client = srv.Client()
		d, err := p.Decide(context.Background(), PromptContext{Kind: KindText, Task: TaskNormal}, TurnInput{Kind: KindText})
		if err != nil || d == nil || d.Action != ActionSilent {
			t.Fatalf("decide: d=%+v err=%v", d, err)
		}
		v, present := got["enable_thinking"]
		if present != wantPresent {
			t.Fatalf("enable_thinking present=%t want %t", present, wantPresent)
		}
		if present && v != wantValue {
			t.Fatalf("enable_thinking=%v want %v", v, wantValue)
		}
	}
	check(nil, false, false)
	f := false
	check(&f, true, false)
	tr := true
	check(&tr, true, true)
}

func TestLiveProviderErrorHandlingContracts(t *testing.T) {
	resp := `{"choices":[{"message":{"content":"{\"action\":\"speak\",\"reason\":\"reply\",\"line\":\"杯子旁边有条阴影\"}"}}]}`
	makeProvider := func(handler http.HandlerFunc) (*LiveProvider, func()) {
		srv := httptest.NewTLSServer(handler)
		p, err := NewLiveProvider(Config{ChatURL: srv.URL, Model: "qwen4-max", APIKey: "k", MaxTokens: 350, StoryMaxTokens: 768})
		if err != nil {
			srv.Close()
			t.Fatalf("NewLiveProvider: %v", err)
		}
		p.Client = srv.Client()
		return p, srv.Close
	}
	reply := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, body)
	}
	pc := PromptContext{Kind: KindText, Task: TaskNormal}
	in := TurnInput{Kind: KindText}

	t.Run("upstream 429 surfaces status", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
		defer closeFn()
		_, err := p.Decide(context.Background(), pc, in)
		var se *upstreamStatusError
		if !errors.As(err, &se) || se.status != http.StatusTooManyRequests {
			t.Fatalf("expected upstreamStatusError 429, got %T %v", err, err)
		}
	})
	t.Run("length finish_reason rejected", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) {
			reply(w, `{"model":"qwen4-max","choices":[{"finish_reason":"length","message":{"content":"{\"action\":"}}]}`)
		})
		defer closeFn()
		_, err := p.Decide(context.Background(), pc, in)
		var le *liveDecisionError
		if !errors.As(err, &le) || le.code != "truncated" || !errors.Is(err, errUpstreamTruncated) {
			t.Fatalf("expected truncated liveDecisionError, got %T %v", err, err)
		}
	})
	t.Run("reasoning text never becomes a line", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) {
			reply(w, `{"model":"qwen4-max","choices":[{"finish_reason":"stop","message":{"reasoning_content":"先想想再说话","content":""}}]}`)
		})
		defer closeFn()
		_, err := p.Decide(context.Background(), pc, in)
		var le *liveDecisionError
		if !errors.As(err, &le) || le.code != "thinking_only" || !errors.Is(err, errUpstreamThinking) {
			t.Fatalf("expected thinking_only liveDecisionError, got %T %v", err, err)
		}
	})
	t.Run("malformed JSON rejected", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) { reply(w, `not json`) })
		defer closeFn()
		_, err := p.Decide(context.Background(), pc, in)
		var le *liveDecisionError
		if !errors.As(err, &le) || le.code != "invalid_json" {
			t.Fatalf("expected invalid_json liveDecisionError, got %T %v", err, err)
		}
	})
	t.Run("invalid decision rejected", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) {
			reply(w, `{"choices":[{"message":{"content":"{\"action\":\"speak\",\"reason\":\"reply\",\"line\":\"超长\""}}]}`)
		})
		defer closeFn()
		_, err := p.Decide(context.Background(), pc, in)
		var le *liveDecisionError
		if !errors.As(err, &le) || le.code != "invalid_decision" || !errors.Is(err, errBadDecision) {
			t.Fatalf("expected invalid_decision liveDecisionError, got %T %v", err, err)
		}
	})
	t.Run("selection never falls back to another model", func(t *testing.T) {
		p, closeFn := makeProvider(func(w http.ResponseWriter, r *http.Request) { reply(w, resp) })
		defer closeFn()
		d, err := p.Decide(context.Background(), pc, in)
		if err != nil || d == nil || p.Model != "qwen4-max" {
			t.Fatalf("unexpected fallback: d=%+v err=%v model=%s", d, err, p.Model)
		}
	})
}

func TestConfigDefaultsAndOptionalBool(t *testing.T) {
	if got := envModel(""); got != "qwen4-max" {
		t.Fatalf("default model=%q", got)
	}
	if got := envModel("  custom-model  "); got != "custom-model" {
		t.Fatalf("explicit model=%q", got)
	}
	if parseOptionalBool("") != nil {
		t.Fatal("empty optional bool must be nil")
	}
	for _, tc := range []struct {
		v    string
		want bool
	}{{"false", false}, {"0", false}, {"true", true}, {"1", true}} {
		got := parseOptionalBool(tc.v)
		if got == nil || *got != tc.want {
			t.Fatalf("parseOptionalBool(%q)=%v want %v", tc.v, got, tc.want)
		}
	}
	if parseOptionalBool("yes") != nil {
		t.Fatal("unrecognized optional bool must be nil")
	}
	if got := envInt("9000", 350, 1, maxConfiguredMaxTokens); got != 350 {
		t.Fatalf("out of range int should fall back: %d", got)
	}
	if got := envDuration("0", 8*time.Second); got != 8*time.Second {
		t.Fatalf("invalid duration should fall back: %v", got)
	}
	if got := envTemperature("9", defaultTemperature); got != defaultTemperature {
		t.Fatalf("invalid temperature should fall back: %v", got)
	}

	t.Setenv("EYES_MODE", "live")
	t.Setenv("EYES_CHAT_URL", "https://cn-beijing.maas.qianwenaiapi.com/compatible-mode/v1/chat/completions")
	t.Setenv("EYES_API_KEY", "test-only")
	t.Setenv("EYES_MODEL", "")
	t.Setenv("EYES_ENABLE_THINKING", "")
	cfg, err := ConfigFromEnv()
	if err != nil {
		t.Fatalf("ConfigFromEnv: %v", err)
	}
	if cfg.Model != "qwen4-max" || cfg.EnableThinking != nil {
		t.Fatalf("cfg model=%q thinking=%v", cfg.Model, cfg.EnableThinking)
	}
	if cfg.MaxTokens != defaultMaxTokens || cfg.StoryMaxTokens != defaultStoryMaxTokens || cfg.UpstreamTimeout != 8*time.Second {
		t.Fatalf("unexpected token/time defaults: %+v", cfg)
	}
	p, err := NewLiveProvider(cfg)
	if err != nil {
		t.Fatalf("NewLiveProvider: %v", err)
	}
	if p.Model != "qwen4-max" || p.EnableThinking != nil {
		t.Fatalf("provider model=%q thinking=%v", p.Model, p.EnableThinking)
	}
	f := false
	cfg.EnableThinking = &f
	p2, err := NewLiveProvider(cfg)
	if err != nil || p2.EnableThinking == nil || *p2.EnableThinking {
		t.Fatalf("thinking=false config not preserved: %v %v", p2, err)
	}
	f = true
	if *p2.EnableThinking {
		t.Fatal("provider thinking pointer must be independent of config")
	}
	if !reflect.DeepEqual(SystemPromptV1, p.SystemPrompt) {
		t.Fatal("system prompt mismatch")
	}
}
