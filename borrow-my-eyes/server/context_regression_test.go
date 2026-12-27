package server

import (
	"strings"
	"testing"
)

func TestPromptContextKeepsDialogueAcrossSilentAutoFrames(t *testing.T) {
	s := &Session{}
	storyLine := strings.Repeat("事件", 48)
	s.rememberTurn(Turn{ID: "story-1", Kind: KindText, Text: "给我讲个故事", Line: &storyLine}, TaskStory)
	for i := 0; i < 12; i++ {
		s.rememberTurn(Turn{ID: "silent", Kind: KindAuto}, TaskNormal)
	}
	line := "然后呢"
	s.rememberTurn(Turn{ID: "continue-1", Kind: KindText, Text: line, Line: &line}, TaskContinueStory)
	pc := s.BuildPromptContext(TurnInput{Kind: KindText, UserText: "继续"}, 1000)
	if pc.Task != TaskContinueStory || pc.LastStoryTurnID != "continue-1" {
		t.Fatalf("story continuation context lost: task=%q story_turn=%q", pc.Task, pc.LastStoryTurnID)
	}
	if len(pc.History) < 2 || pc.History[0].ID != "story-1" {
		t.Fatalf("effective dialogue lost across silent frames: %+v", pc.History)
	}
}

func TestPromptContextIncludesQuotedTurnOutsideEffectiveWindow(t *testing.T) {
	s := &Session{}
	line := "这是原始分享"
	s.rememberTurn(Turn{ID: "quoted", Kind: KindText, Text: "原始分享", Line: &line}, TaskNormal)
	for i := 0; i < 5; i++ {
		id := string(rune('a' + i))
		s.rememberTurn(Turn{ID: id, Kind: KindText, Text: id, Line: &id}, TaskNormal)
	}
	pc := s.BuildPromptContext(TurnInput{Kind: KindText, ReplyTo: "quoted", UserText: "说说这条"}, 1000)
	if len(pc.History) > 6 || pc.History[0].ID != "quoted" {
		t.Fatalf("quoted turn was not prioritized within bounded history: %+v", pc.History)
	}
}
