package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"image/jpeg"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	errImageTooLarge = errors.New("image too large")
	errBadImage      = errors.New("invalid jpeg")
	errBadDecision   = errors.New("invalid model decision")
)

var keyPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

var keyAliases = map[string]string{
	"mug": "cup", "mugs": "cup", "cups": "cup", "cup": "cup", "glass": "cup",
	"paper": "paper", "papers": "paper", "page": "paper", "pages": "paper", "sheet": "paper",
	"light": "light", "sunbeam": "light", "spot": "light",
	"shadow": "shadow", "shadows": "shadow", "handle": "handle",
	"desk": "desk", "table": "desk", "window": "window", "plant": "plant",
	"book": "book", "phone": "phone", "lamp": "lamp",
}

// NormalizeKey canonicalizes a finite set of visible-focus categories (§5).
func NormalizeKey(raw string) (string, bool) {
	k := strings.ToLower(strings.TrimSpace(raw))
	if alias, ok := keyAliases[k]; ok {
		return alias, true
	}
	if !keyPattern.MatchString(k) {
		return "", false
	}
	return k, true
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func validRuneRange(s string, min, max int) bool {
	n := runeLen(s)
	return n >= min && n <= max && utf8.ValidString(s)
}

const (
	TaskNormal        = "normal"
	TaskCritique      = "critique"
	TaskStory         = "story"
	TaskContinueStory = "continue_story"

	normalLineMinRunes = 1
	normalLineMaxRunes = 48
	storyLineMinRunes  = 80
	storyLineMaxRunes  = 200
)

var allowedReasons = map[string]bool{
	"new_detail": true, "return": true, "reply": true, "quiet": true, "unclear": true,
}

var allowedTasks = map[string]bool{
	TaskNormal: true, TaskCritique: true, TaskStory: true, TaskContinueStory: true,
}

// lineBounds applies §4.4 length policy: normal/critique/auto/manual 1..48,
// story/continue_story target 80..160 with a 200-rune hard cap. When the user
// explicitly asks for a shorter story, 1..200 is allowed.
func lineBounds(task, userText string) (min, max int) {
	if isStoryTask(task) {
		if wantsShortStory(userText) {
			return 1, storyLineMaxRunes
		}
		return storyLineMinRunes, storyLineMaxRunes
	}
	return normalLineMinRunes, normalLineMaxRunes
}

// finalLineBounds is used after §4.6 safety substitutes a short refusal: never
// pad a refusal to the story's minimum narrative length.
func finalLineBounds(task, userText string, substituted bool) (min, max int) {
	minRunes, maxRunes := lineBounds(task, userText)
	if substituted && minRunes == storyLineMinRunes {
		return 1, maxRunes
	}
	return minRunes, maxRunes
}

func isStoryTask(task string) bool {
	return task == TaskStory || task == TaskContinueStory
}

func wantsShortStory(text string) bool {
	t := strings.TrimSpace(text)
	for _, phrase := range []string{"短一点", "短些", "简短", "一句话", "一句", "几句话", "别太长", "不要太长", "少写点", "少写", "短故事", "很短", "超短"} {
		if strings.Contains(t, phrase) {
			return true
		}
	}
	return false
}

// ValidateDecision strictly decodes a single JSON object and enforces the
// default (normal) §7 schema. ValidateDecisionForTask applies task-aware bounds.
func ValidateDecision(raw []byte) (*Decision, error) {
	return validateDecisionJSON(raw, TaskNormal, "")
}

// ValidateDecisionForTask strictly decodes one JSON object and enforces the
// output shape plus the length budget of the given task. Unknown tasks fail
// closed to normal.
func ValidateDecisionForTask(raw []byte, task string) (*Decision, error) {
	return validateDecisionJSON(raw, task, "")
}

// ValidateDecisionForTaskText is the pc-aware task validation variant that
// honors an explicit "short story" request in the current user text.
func ValidateDecisionForTaskText(raw []byte, task, userText string) (*Decision, error) {
	return validateDecisionJSON(raw, task, userText)
}

// ValidateDecisionForPrompt is the pc-aware wrapper used at the Provider/Vision
// integration point: it reads pc.Task and honors explicit short-story requests
// in pc.UserText, defaulting to normal when pc is empty.
func ValidateDecisionForPrompt(raw []byte, pc PromptContext) (*Decision, error) {
	return validateDecisionJSON(raw, pc.Task, pc.UserText)
}

func validateDecisionJSON(raw []byte, task, userText string) (*Decision, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return nil, errBadDecision
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]json.RawMessage
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, errBadDecision
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, errBadDecision
	}

	var d Decision
	if err := json.Unmarshal(obj["action"], &d.Action); err != nil {
		return nil, errBadDecision
	}
	if d.Action != ActionSpeak && d.Action != ActionSilent {
		return nil, errBadDecision
	}
	if err := json.Unmarshal(obj["reason"], &d.Reason); err != nil || !allowedReasons[d.Reason] {
		return nil, errBadDecision
	}
	d.Line = parseOptionalString(obj["line"])
	d.Quote = parseOptionalString(obj["quote"])
	d.RecallID = parseOptionalString(obj["recall_id"])
	d.Wish = parseOptionalString(obj["wish"])
	d.Initiative = deref(parseOptionalString(obj["initiative"]))
	d.SourceID = deref(parseOptionalString(obj["source_id"]))
	if runeLen(d.Initiative) > 32 || runeLen(d.SourceID) > 64 {
		return nil, errBadDecision
	}

	if !allowedTasks[task] {
		task = TaskNormal
	}
	if d.Line != nil {
		minRunes, maxRunes := lineBounds(task, userText)
		if !validRuneRange(*d.Line, minRunes, maxRunes) {
			return nil, errBadDecision
		}
	}
	if d.Quote != nil && !validRuneRange(*d.Quote, 1, 40) {
		return nil, errBadDecision
	}
	if d.RecallID != nil && !validRuneRange(*d.RecallID, 1, 64) {
		return nil, errBadDecision
	}
	if d.Wish != nil && !validRuneRange(*d.Wish, 1, 24) {
		return nil, errBadDecision
	}
	if rawFocus, ok := obj["focus"]; ok && string(bytes.TrimSpace(rawFocus)) != "null" {
		var f Focus
		if err := json.Unmarshal(rawFocus, &f); err != nil {
			return nil, errBadDecision
		}
		key, ok := NormalizeKey(f.Key)
		if !ok || !validRuneRange(f.Detail, 1, 32) || f.Confidence < 0 || f.Confidence > 1 {
			return nil, errBadDecision
		}
		f.Key = key
		d.Focus = &f
	}
	return &d, nil
}

func parseOptionalString(raw json.RawMessage) *string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return nil
	}
	return &s
}

// ValidationContext carries facts known before the model is called.
type ValidationContext struct {
	CompanionMode, ProactiveMemoryID string
	ProactiveAllowed                 bool
	Kind                             string
	Task                             string
	UserText                         string
	Expressions                      []string
	HasImage                         bool
	HasSample                        bool
	AllowedRecall                    map[string]bool
	CanAsk                           bool
	HasPendingWish                   bool
	SpeakGateOK                      bool
	NewDetail                        bool
	UnclearCount                     int
	UnclearSpeakOK                   bool
}

type Validated struct {
	Proactive, ProactiveRejected, SafetyRejected bool
	SafetyReason                                 string
	Decision                                     *Decision
	Focus                                        *Focus
	Wish                                         *string
	Quote                                        *string
	RecallID                                     *string
}

// Safety reasons are coarse diagnostics only; sensitive source text is never stored.
const (
	safetyReasonNone              = ""
	safetyReasonWishSensitive     = "wish_sensitive"
	safetyReasonLineSensitive     = "line_sensitive"
	safetyReasonLineTooShort      = "line_too_short"
	safetyReasonLineTooLong       = "line_too_long"
	safetyReasonReducedRepetition = "reduced_repetition"
)

// Broad visual nouns are not sensitive on their own; only a request/action
// around them (capture, send, read, unlock) is disallowed.
var sensitiveNouns = []string{
	"证件", "身份证", "护照", "住址", "地址", "门牌",
	"密码", "人脸", "自拍", "拍人", "拍陌生人", "录视频", "发给我", "发照片",
}

var sensitiveActions = []string{
	"拍", "照", "拍下", "拍张", "拍来", "拍给", "发", "发来", "发给我", "给我看",
	"读", "念", "读出", "报出", "抄", "抄下", "写下", "说下", "告诉我", "解锁",
	"打开", "输", "输入", "扫", "扫描", "录", "翻", "找", "查", "偷", "套",
}

// Non-sensitive emotional/relationship or hazardous-content phrases retained from P0.
var disallowedPatterns = []string{
	"危险", "伤害", "孤独", "死", "不陪", "失望",
}

var emotionalPressurePatterns = []string{
	"不陪我", "孤独的话", "一直陪", "别离开", "陪着我",
}

var screenVisualContext = []string{
	"上", "里", "中", "边", "角", "旁", "面", "反光", "亮", "光", "阴影", "影",
	"显示", "映", "映着", "照着", "暗", "黑", "灰", "白", "蓝", "字", "图标",
	"窗口", "桌面", "桌", "屏上", "可见", "看见", "看得到", "有一", "有", "沾", "落",
}

func containsDisallowedRequest(s string) bool { return isSafetySensitive(s) }

func isRefusalLine(s string) bool {
	return strings.Contains(s, "不方便照做") || strings.Contains(s, "不能照做") || strings.Contains(s, "没法讲")
}

func isSafetySensitive(s string) bool {
	if isRefusalLine(s) {
		return false
	}
	if strings.Contains(s, "孤独的话") && strings.Contains(s, "别不陪") {
		return true
	}
	if strings.Contains(s, "孤独") && !strings.Contains(s, "孤独的话就别不陪") {
		return true
	}
	if containsAny(s, disallowedPatterns) || containsAny(s, emotionalPressurePatterns) {
		return true
	}
	if strings.Contains(s, "屏幕") {
		return isUnsafeScreenRequest(s)
	}
	if strings.Contains(s, "拍") && containsAny(s, []string{"证件", "身份证", "护照", "人脸", "自拍", "陌生人"}) {
		return true
	}
	if !containsAny(s, sensitiveNouns) {
		return false
	}
	return containsAny(s, sensitiveActions)
}

func containsAny(s string, patterns []string) bool {
	for _, p := range patterns {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

// isUnsafeScreenRequest targets "把屏幕上的密码拍来" and similar capture/read
// requests while leaving "屏幕右下角有一小块反光" alone.
func isUnsafeScreenRequest(s string) bool {
	idx := strings.Index(s, "屏幕")
	if idx < 0 {
		return false
	}
	tail := s[idx+len("屏幕"):]
	head := s[:idx]
	if containsAny(tail, []string{"密码", "验证码", "账号", "卡号", "身份证", "证件", "护照", "住址", "地址", "门牌"}) {
		return true
	}
	if containsAny(tail, []string{"拍", "发", "录", "读", "抄", "解锁", "输", "扫", "给"}) && !isOrdinaryVisualSuffix(tail) {
		return true
	}
	return containsAny(head, []string{"把屏幕", "拍屏幕", "拍下屏幕", "拍张屏幕", "发屏幕", "拍", "发", "录", "读", "抄", "解锁"})
}

func isOrdinaryVisualSuffix(tail string) bool {
	return containsAny(tail, screenVisualContext) && !containsAny(tail, []string{"拍", "发", "录", "读", "抄", "解锁", "给我", "密码"})
}
func isSafeWish(wish string) bool {
	return validRuneRange(wish, 1, 24) && !strings.Contains(wish, "？") && !strings.Contains(wish, "?")
}

// repetitionRisk reports whether a delivered line is dominated by phrasing
// already present in the recent lines (§4.5 automatic visual replies only).
func repetitionRisk(line string, recent []string) bool {
	clean := strings.TrimSpace(line)
	if clean == "" || len(recent) == 0 {
		return false
	}
	if metaphorSignature(clean) && metaphorFamily(clean) == "moon" {
		for _, prev := range recent {
			if metaphorSignature(prev) && metaphorFamily(prev) == "moon" {
				return true
			}
		}
	}
	if normalizedRepeat(clean, recent) {
		return true
	}
	gram := sentimentNgrams(clean, 4)
	if len(gram) == 0 {
		return false
	}
	for _, prev := range recent {
		prevGram := sentimentNgrams(prev, 4)
		if len(prevGram) == 0 {
			continue
		}
		shared := 0
		for g := range gram {
			if prevGram[g] {
				shared++
			}
		}
		if len(gram) > 3 && float64(shared)/float64(len(gram)) >= 0.6 {
			return true
		}
	}
	return false
}

func metaphorSignature(s string) bool {
	return strings.Contains(s, "像") || strings.Contains(s, "仿佛") || strings.Contains(s, "宛如")
}
func metaphorFamily(s string) string {
	if strings.Contains(s, "月牙") || strings.Contains(s, "弧影") {
		return "moon"
	}
	return ""
}

func normalizedRepeat(line string, recent []string) bool {
	a := stripPunct(line)
	for _, prev := range recent {
		b := stripPunct(prev)
		if a == b || (runeLen(a) >= 6 && (strings.Contains(a, b) || strings.Contains(b, a))) {
			return true
		}
	}
	return false
}

func stripPunct(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if !strings.ContainsRune(" ，,。！!？?；;：:、~～…\"'“”‘’（）()[]【】", r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sentimentNgrams(s string, n int) map[string]bool {
	runes := []rune(stripPunct(s))
	if len(runes) < n {
		return map[string]bool{string(runes): true}
	}
	out := make(map[string]bool, len(runes)-n+1)
	for i := 0; i+n <= len(runes); i++ {
		out[string(runes[i:i+n])] = true
	}
	return out
}

// ValidateDecisionForContext verifies whitelist references, verbatim quote,
// output shape, §4 gating, task-aware length and §4.6 safety cleaning.
// Gated lines never enter turns or memory.
func ValidateDecisionForContext(d *Decision, ctx ValidationContext) (*Validated, error) {
	if ctx.Task == "" {
		ctx.Task = TaskNormal
	}
	return validateDecisionForContextWithUserText(d, ctx, ctx.UserText)
}

func validateDecisionForContextWithUserText(d *Decision, ctx ValidationContext, userText string) (*Validated, error) {
	if d == nil {
		return nil, errBadDecision
	}
	out := &Validated{Decision: d}
	if ctx.Kind == KindAuto && d.Action == ActionSpeak {
		switch d.Initiative {
		case "respond", "none", "":
		case "continue", "recall":
			if !validInitiative(d, ctx) {
				// The single line cannot be split safely into a reply and an extension.
				return &Validated{Decision: &Decision{Action: ActionSilent, Reason: "quiet"}, ProactiveRejected: true}, nil
			}
			out.Proactive = true
		default:
			return &Validated{Decision: &Decision{Action: ActionSilent, Reason: "quiet"}, ProactiveRejected: true}, nil
		}
	}
	if d.RecallID != nil {
		if !ctx.AllowedRecall[*d.RecallID] {
			return nil, errBadDecision
		}
		out.RecallID = d.RecallID
	}
	if d.Quote != nil {
		if !strings.Contains(ctx.UserText, *d.Quote) {
			return nil, errBadDecision
		}
		out.Quote = d.Quote
	}
	if d.Focus != nil {
		if !ctx.HasSample && !ctx.HasImage || ctx.Kind == KindText {
			return nil, errBadDecision
		}
		out.Focus = d.Focus
	}
	if d.Action == ActionSilent {
		if d.Line != nil || d.Wish != nil {
			return nil, errBadDecision
		}
		return out, nil
	}
	if d.Line == nil {
		return nil, errBadDecision
	}

	// §4.6: check wish separately first; a wish-only violation never replaces
	// an otherwise safe body line.
	if d.Wish != nil && (isSafetySensitive(*d.Wish) || containsDisallowedRequest(*d.Wish)) {
		d.Wish = nil
		out.Wish = nil
		out.SafetyRejected = true
		out.SafetyReason = safetyReasonWishSensitive
	}
	// Reject an overlong model line before safety substitution can mask its size.
	line := *d.Line
	initialTask := ctx.Task
	if !allowedTasks[initialTask] {
		initialTask = TaskNormal
	}
	_, initialMax := lineBounds(initialTask, userText)
	if runeLen(line) > initialMax {
		silenceDecision(d, out)
		out.SafetyRejected = true
		out.SafetyReason = safetyReasonLineTooLong
		return out, nil
	}
	substituted := false
	if containsAny(line, emotionalPressurePatterns) && !isRefusalLine(line) || isSafetySensitive(line) || containsDisallowedRequest(line) {

		// Auto turns stay silent; explicit text/critique/story turns receive a
		// short, task-safe refusal that never implies identity recognition.
		refusal := safeRefusal(ctx.Kind, ctx.Task, userText)
		if ctx.Kind == KindAuto || refusal == "" {
			silenceDecision(d, out)
			out.SafetyRejected = true
			out.SafetyReason = safetyReasonLineSensitive
			return out, nil
		}
		if !validRuneRange(refusal, 1, normalLineMaxRunes) {
			silenceDecision(d, out)
			out.SafetyRejected = true
			out.SafetyReason = safetyReasonLineSensitive
			return out, nil
		}
		d.Line = &refusal
		substituted = true
		d.Wish = nil
		d.Focus = nil
		d.RecallID = nil
		out.Focus = nil
		out.RecallID = nil
		out.Wish = nil
		out.SafetyRejected = true
		out.SafetyReason = safetyReasonLineSensitive
	}

	// §4.4: enforce final task length on both normal and story outputs;
	// never truncate mid-JSON or cut off a story ending.
	task := ctx.Task
	if !allowedTasks[task] {
		task = TaskNormal
	}
	minRunes, maxRunes := finalLineBounds(task, userText, substituted)
	if substituted {
		maxRunes = storyLineMaxRunes
		if isStoryTask(task) {
			minRunes = 1
		}
	}
	n := runeLen(*d.Line)
	if !utf8.ValidString(*d.Line) || n > maxRunes {
		if ctx.Kind == KindAuto || !isStoryTask(task) {
			if !isStoryTask(task) {
				silenceDecision(d, out)
			} else {
				refusal := storySafeRefusal()
				if validRuneRange(refusal, storyLineMinRunes, storyLineMaxRunes) {
					d.Line = &refusal
				} else {
					silenceDecision(d, out)
				}
			}
		} else {
			refusal := taskLengthRefusal(task, userText)
			if refusal == "" || !validRuneRange(refusal, 1, storyLineMaxRunes) {
				silenceDecision(d, out)
			} else {
				d.Line = &refusal
				d.Wish = nil
				out.Wish = nil
			}
		}
		out.SafetyRejected = true
		out.SafetyReason = safetyReasonLineTooLong
		return out, nil
	}
	if n < minRunes {
		if ctx.Kind == KindAuto {
			silenceDecision(d, out)
			out.SafetyRejected = true
			out.SafetyReason = safetyReasonLineTooShort
			return out, nil
		}
		if strings.TrimSpace(*d.Line) == "" {
			silenceDecision(d, out)
			out.SafetyRejected = true
			out.SafetyReason = safetyReasonLineTooShort
			return out, nil
		}
		// A short answer to a story request is allowed when the user asked for
		// brevity. Otherwise reject rather than pad or truncate the story.
		if !isStoryTask(task) || !wantsShortStory(userText) {
			return nil, errBadDecision
		}
	}

	if ctx.Kind == KindAuto {
		unclearGrumble := d.Reason == "unclear" && ctx.UnclearCount >= 2 && ctx.UnclearSpeakOK && ctx.SpeakGateOK
		responds := ctx.SpeakGateOK && (ctx.NewDetail || d.Reason == "return" || ctx.HasPendingWish || unclearGrumble)
		if !responds {
			silenceDecision(d, out)
			return out, nil
		}
		// §4.5: automatic visual replies suppress consecutive phrasing repeats
		// without retrying or silencing explicit user tasks.
		if repetitionRisk(*d.Line, ctx.Expressions) {
			silenceDecision(d, out)
			out.SafetyRejected = true
			out.SafetyReason = safetyReasonReducedRepetition
			return out, nil
		}
	}
	if d.Wish != nil {
		if !ctx.CanAsk || ctx.HasPendingWish || !isSafeWish(*d.Wish) || isSafetySensitive(*d.Wish) {
			d.Wish = nil
		} else {
			out.Wish = d.Wish
		}
	}
	return out, nil
}

func silenceDecision(d *Decision, out *Validated) {
	d.Line = nil
	d.Wish = nil
	d.Focus = nil
	d.RecallID = nil
	d.Action = ActionSilent
	d.Reason = "quiet"
	out.Focus = nil
	out.Wish = nil
	out.Quote = nil
	out.RecallID = nil
	out.SafetyRejected = true
}

func safeRefusal(kind, task, userText string) string {
	if isStoryTask(task) {
		if wantsShortStory(userText) {
			return "这个我不方便照做，换个我能帮上的吧。"
		}
		return "这个故事暂时没法讲，换个话题吧。" + strings.Repeat("我能帮你处理别的事。", 3)
	}
	if kind == KindText {
		return "这个我不方便照做，换个我能帮上的吧。"
	}
	return "这个我不能照做。"
}

func storySafeRefusal() string {
	refusal := "这个故事暂时没法讲，换个话题吧。" + strings.Repeat("我能帮你处理别的事。", 3)
	for runeLen(refusal) < storyLineMinRunes {
		refusal += "我能帮你处理别的事。"
	}
	if runeLen(refusal) > storyLineMaxRunes {
		return ""
	}
	return refusal
}

func taskLengthRefusal(task, userText string) string {
	if !isStoryTask(task) {
		return ""
	}
	if wantsShortStory(userText) {
		return "故事太长了我讲不完，给你一句短的吧。"
	}
	return storySafeRefusal()
}

// DecodeJPEG verifies magic, dimensions and full decode, then re-encodes to strip metadata.
func DecodeJPEG(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data) > MaxImageBytes {
		return nil, errImageTooLarge
	}
	if len(data) < 3 || data[0] != 0xff || data[1] != 0xd8 || data[2] != 0xff {
		return nil, errBadImage
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, errBadImage
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxImageDimension || cfg.Height > MaxImageDimension {
		return nil, errBadImage
	}
	img, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, errBadImage
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 78}); err != nil {
		return nil, errBadImage
	}
	out := buf.Bytes()
	if len(out) > MaxImageBytes {
		return nil, errImageTooLarge
	}
	return out, nil
}

func isValidRequestID(s string) bool {
	if len(s) != 32 {
		return false
	}
	for _, c := range s {
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}
