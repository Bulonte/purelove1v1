package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTunnelGate(t *testing.T) {
	const host = "demo.trycloudflare.com"
	h := tunnelGate(host, "testkey", false, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "127.0.0.1" || r.Header.Get("Origin") != "http://127.0.0.1" {
			t.Fatal("expected local request after access check")
		}
		w.WriteHeader(204)
	}))
	join := httptest.NewRequest("GET", "https://"+host+"/join/testkey", nil)
	join.Header.Set("X-Forwarded-Proto", "https")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, join)
	cookies := w.Result().Cookies()
	if w.Code != 303 || len(cookies) != 1 || !cookies[0].Secure || !cookies[0].HttpOnly {
		t.Fatal("missing secure admission cookie")
	}
	open := tunnelGate(host, "unused", true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	openRequest := httptest.NewRequest("GET", "https://"+host+"/", nil)
	openRequest.Header.Set("X-Forwarded-Proto", "https")
	openResponse := httptest.NewRecorder()
	open.ServeHTTP(openResponse, openRequest)
	if openResponse.Code != 204 {
		t.Fatalf("open mode rejected direct visit: %d", openResponse.Code)
	}
	for _, tc := range []struct {
		host, proto, origin string
		admitted            bool
		want                int
	}{
		{host, "https", host, false, 403},
		{host, "http", host, true, 403},
		{"localhost", "https", host, true, 403},
		{host, "https", "other.example", true, 403},
		{host, "https", host, true, 204},
	} {
		r := httptest.NewRequest("POST", "https://"+tc.host+"/api/sessions", nil)
		r.Header.Set("Origin", "https://"+tc.origin)
		r.Header.Set("X-Forwarded-Proto", tc.proto)
		if tc.admitted {
			r.AddCookie(cookies[0])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Errorf("%+v: got %d", tc, w.Code)
		}
	}
}
