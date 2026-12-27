package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"testing"
	"time"
)

func reqID() string { return "0123456789abcdef0123456789abcdef" }
func TestDemoSessionSampleEndAndDelete(t *testing.T) {
	cfg := Config{Mode: ModeDemo, Clock: func() time.Time { return time.Unix(100, 0) }}
	m := NewManager(cfg, DemoProvider{})
	h := NewHandler(cfg, m)
	w := postJSON(t, h, "/api/sessions", "", reqID(), map[string]any{"consent": true, "username": "tester"})
	if w.Code != 201 {
		t.Fatal(w.Code, w.Body.String())
	}
	var session struct {
		Token string `json:"session_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("kind", "sample")
	_ = mw.WriteField("version", "0")
	_ = mw.WriteField("sample_id", "cup")
	_ = mw.Close()
	r := httptest.NewRequest("POST", "/api/turns", &body)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Content-Type", mw.FormDataContentType())
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-Request-Id", reqID())
	out := httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != 200 {
		t.Fatal(out.Code, out.Body.String())
	}
	var turn TurnResult
	if err := json.Unmarshal(out.Body.Bytes(), &turn); err != nil {
		t.Fatal(err)
	}
	if turn.Version != 1 || turn.Line == nil || turn.PendingWish == nil {
		t.Fatalf("unexpected result: %+v", turn)
	}
	end := postJSON(t, h, "/api/session/end", session.Token, reqID(), map[string]any{})
	if end.Code != 200 {
		t.Fatal(end.Code, end.Body.String())
	}
	var snap SessionSnapshot
	_ = json.Unmarshal(end.Body.Bytes(), &snap)
	if snap.Status != StatusEnded || len(snap.Recap) == 0 {
		t.Fatalf("unexpected recap %+v", snap)
	}
	r = httptest.NewRequest("DELETE", "/api/session", nil)
	r.Host = "127.0.0.1:8787"
	r.Header.Set("Authorization", "Bearer "+session.Token)
	r.Header.Set("X-Request-Id", "fedcba9876543210fedcba9876543210")
	out = httptest.NewRecorder()
	h.ServeHTTP(out, r)
	if out.Code != 204 {
		t.Fatal(out.Code, out.Body.String())
	}
}
