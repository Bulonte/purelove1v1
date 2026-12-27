package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestOwnerMemorySurvivesTunnelRestartAndAge(t *testing.T) {
	root := t.TempDir()
	demo, err := OpenDemoArchiveStore(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	memories := []Memory{{ID: "m1", LongTerm: true, Detail: "海边", LastAtMS: 1}}
	for _, name := range []string{"yeah14", "guest"} {
		if err := demo.saveLongMemories(name, memories); err != nil {
			t.Fatal(err)
		}
	}
	restarted, err := OpenDemoArchiveStore(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := restarted.loadLongMemories("guest", 179*86400000); err != nil || len(got) != 1 {
		t.Fatalf("guest lost memory across restart: %v %v", got, err)
	}
	const later = 365 * 86400000
	if got, err := demo.loadLongMemories("guest", later); err != nil || len(got) != 0 {
		t.Fatalf("guest expiration: %v %v", got, err)
	}
	next, err := OpenDemoArchiveStore(t.TempDir(), root)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := next.loadLongMemories("YEAH14", later); err != nil || len(got) != 1 {
		t.Fatalf("owner retention: %v %v", got, err)
	}
	if err := next.clearLongMemories("yeah14"); err != nil {
		t.Fatal(err)
	}
	if got, err := demo.loadLongMemories("yeah14", later); err != nil || len(got) != 0 {
		t.Fatalf("manual clear: %v %v", got, err)
	}
}

func TestLongMemoryCapacityByUser(t *testing.T) {
	store, err := OpenArchiveStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for name, want := range map[string]int{"YEAH14": 40, "ordinary": 32} {
		var recent []Memory
		for i := range 40 {
			recent = append(recent, Memory{Origin: OriginSaid, Detail: string(rune('一' + i)), LastAtMS: int64(i + 1)})
		}
		merged := mergeLongMemories(nil, recent, longMemoryLimit(name))
		if len(merged) != want {
			t.Fatalf("%s merged %d, want %d", name, len(merged), want)
		}
		if err := store.saveLongMemories(name, merged); err != nil {
			t.Fatal(err)
		}
		got, err := store.loadLongMemories(name, 50)
		if err != nil || len(got) != want {
			t.Fatalf("%s loaded %d, want %d: %v", name, len(got), want, err)
		}
	}
}

func TestArchiveStoresUserConversationTurnsAndImage(t *testing.T) {
	root := t.TempDir()
	archive, err := OpenArchiveStore(root)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	cfg := testConfig(ModeLive, RealClock)
	cfg.Archive = archive
	provider := &scriptedProvider{decisions: []*Decision{dWithFocus("看见一只杯子。", "cup", "白杯", .92)}}
	manager := NewManager(cfg, provider)
	h := NewHandler(cfg, manager)

	w := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "memory_consent": true, "time_zone": "Asia/Shanghai", "username": "测试用户"})
	if w.Code != http.StatusCreated {
		t.Fatalf("create session: %d %s", w.Code, w.Body.String())
	}
	var created struct {
		Token string `json:"session_token"`
		ID    int64  `json:"conversation_id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || created.Token == "" || created.ID == 0 {
		t.Fatalf("session response: %+v %v", created, err)
	}
	jpeg := sampleJPEG(t, 32, 32)
	turn := postTurn(t, h, created.Token, turnFields{kind: KindManual, version: "0", imageBytes: jpeg, text: "看看这个"})
	if turn.Code != http.StatusOK {
		t.Fatalf("turn: %d %s", turn.Code, turn.Body.String())
	}
	items, err := archive.list("测试用户")
	if err != nil || len(items) != 1 || items[0].Turns != 1 {
		t.Fatalf("archive list: %+v %v", items, err)
	}
	session := manager.sessionByToken(created.Token)
	session.mu.Lock()
	if !session.MemoryConsent {
		session.mu.Unlock()
		t.Fatal("memory consent not stored")
	}
	if len(session.LongMemories) != 1 || session.LongMemories[0].Origin != OriginSeen {
		session.mu.Unlock()
		t.Fatalf("long memory not saved: %+v", session.LongMemories)
	}
	if len(session.Turns) != 1 || session.Turns[0].AtMS == 0 {
		session.mu.Unlock()
		t.Fatalf("turn timestamp missing: %+v", session.Turns)
	}
	session.mu.Unlock()
	dialogue, err := archive.dialogue("测试用户", created.ID)
	if err != nil || len(dialogue) != 2 || dialogue[0].AtMS == 0 || dialogue[1].AtMS != dialogue[0].AtMS {
		t.Fatalf("timestamped dialogue: %+v %v", dialogue, err)
	}
	history, err := archive.history("测试用户", created.ID)
	if err != nil || len(history) != 1 || history[0].Text != "看看这个" || history[0].ImagePath == "" || history[0].Line == nil {
		t.Fatalf("archive history: %+v %v", history, err)
	}
	full := filepath.Join(root, "users", "测试用户", filepath.FromSlash(history[0].ImagePath))
	stored, err := os.ReadFile(full)
	if err != nil || len(stored) == 0 {
		t.Fatalf("archived image: %v", err)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/archive/image", nil)
	got := httptest.NewRecorder()
	manager.cfg.Archive.serveImage(got, r, "测试用户", created.ID, filepath.Base(history[0].ImagePath))
	if got.Code != http.StatusOK || got.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("serve image: %d %s", got.Code, got.Body.String())
	}

	otherSession := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "username": "另一个用户"})
	if otherSession.Code != http.StatusCreated {
		t.Fatalf("second username login: %d %s", otherSession.Code, otherSession.Body.String())
	}
	otherItems, err := archive.list("另一个用户")
	if err != nil || len(otherItems) != 1 || otherItems[0].Turns != 0 {
		t.Fatalf("username isolation: %+v %v", otherItems, err)
	}
	secondLogin := postJSON(t, h, "/api/sessions", "", nextReqID(), map[string]any{"consent": true, "memory_consent": true, "username": "测试用户"})
	var second struct {
		Token string `json:"session_token"`
	}
	if secondLogin.Code != http.StatusCreated {
		t.Fatalf("relogin: %d %s", secondLogin.Code, secondLogin.Body.String())
	}
	if err := json.Unmarshal(secondLogin.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	resumed := manager.sessionByToken(second.Token)
	resumed.mu.Lock()
	resumedLong := append([]Memory(nil), resumed.LongMemories...)
	resumed.mu.Unlock()
	if len(resumedLong) != 1 || resumedLong[0].Origin != OriginSeen {
		t.Fatalf("memory did not persist across sessions: %+v", resumedLong)
	}
	end := postJSON(t, h, "/api/session/end", created.Token, nextReqID(), map[string]any{})
	if end.Code != http.StatusOK {
		t.Fatalf("end: %d %s", end.Code, end.Body.String())
	}
	deletedReq := httptest.NewRequest(http.MethodDelete, "/api/session", nil)
	deletedReq.Host = "127.0.0.1:8787"
	deletedReq.Header.Set("Authorization", "Bearer "+created.Token)
	deletedReq.Header.Set("X-Request-Id", nextReqID())
	deletedRecorder := httptest.NewRecorder()
	h.ServeHTTP(deletedRecorder, deletedReq)
	deleted := deletedRecorder
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("clear current conversation: %d %s", deleted.Code, deleted.Body.String())
	}
	if err := manager.ClearUserMemories("测试用户"); err != nil {
		t.Fatal(err)
	}
	resumed.mu.Lock()
	cleared := len(resumed.LongMemories) == 0 && !resumed.MemoryConsent
	resumed.mu.Unlock()
	if !cleared {
		t.Fatal("clear memories did not affect other sessions")
	}
	items, err = archive.list("测试用户")
	if err != nil || len(items) != 1 || items[0].ID != resumed.ArchiveID {
		t.Fatalf("deleted conversation remains or other session removed: %+v %v", items, err)
	}
}
