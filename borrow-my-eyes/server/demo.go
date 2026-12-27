package server

import (
	"context"
	"errors"
	"fmt"
)

// Provider produces at most one candidate Decision per turn.
// Live and Demo share validation and gating; Demo never receives user images.
type Provider interface {
	Decide(ctx context.Context, pc PromptContext, in TurnInput) (*Decision, error)
}

// DemoProvider implements local deterministic rules with fixed fixtures only.
// It ignores private user images and free user text for model inference.
type DemoProvider struct{}

var (
	demoSampleLines = map[string]string{
		"cup":    "杯把旁那道弧影又缺了一小块。你能转一点吗？",
		"desk":   "纸页上这块光斑挪了位置，像在替你把下午摊平。",
		"turned": "杯把的影子合拢了，这次它总算把缺口藏好。",
	}
	demoSampleFocus = map[string]Focus{
		"cup":    {Key: "cup", Detail: "杯把旁有弧形阴影", Confidence: 0.91},
		"desk":   {Key: "light", Detail: "纸页上的光斑", Confidence: 0.89},
		"turned": {Key: "handle", Detail: "杯把影子合拢", Confidence: 0.93},
	}
	demoSampleWish = map[string]string{
		"cup": "把杯子转一点",
	}
)

func (DemoProvider) Decide(_ context.Context, pc PromptContext, in TurnInput) (*Decision, error) {
	switch in.Kind {
	case KindSample:
		sid := in.SampleID
		line, ok := demoSampleLines[sid]
		if !ok {
			return nil, errors.New("unknown demo sample")
		}
		focus := demoSampleFocus[sid]
		f := focus
		d := &Decision{
			Action: ActionSpeak,
			Reason: "new_detail",
			Line:   strPtr(line),
			Focus:  &f,
		}
		if _, ok := demoSampleWish[sid]; ok && pc.CanAsk && pc.PendingWish == nil {
			w := demoSampleWish[sid]
			d.Wish = &w
		}
		return d, nil

	case KindText:
		// Free text is validated and responded to with purely local rules.
		line := "我记住你这句话了。"
		if text := trimSpaces(in.UserText); text != "" {
			runes := []rune(text)
			if len(runes) > 14 {
				line = "你说「" + string(runes[:14]) + "」，我记下了。"
			} else {
				line = "你说「" + text + "」，我记下了。"
			}
		}
		return &Decision{Action: ActionSpeak, Reason: "reply", Line: strPtr(line)}, nil

	case KindManual, KindAuto:
		// Private user images are never sent to any model; deterministic local
		// response acknowledges the sighting without claiming visual recognition.
		if in.Kind == KindAuto && !pc.SpeakGateOK {
			return &Decision{Action: ActionSilent, Reason: "quiet"}, nil
		}
		line := "这一眼我收到了，只是样例模式不认你的照片。"
		if in.ReplyTo != "" {
			line = "收到，这一眼我收到了。"
		}
		return &Decision{Action: ActionSpeak, Reason: "quiet", Line: strPtr(line)}, nil
	}
	return nil, fmt.Errorf("unsupported demo kind: %s", in.Kind)
}

func trimSpaces(s string) string {
	start, end := 0, len(s)
	for start < end && isSpace(s[start]) {
		start++
	}
	for end > start && isSpace(s[end-1]) {
		end--
	}
	return s[start:end]
}

func isSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}
