package httpcheck

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestLocal(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://localhost:3000/health": true, "https://127.0.0.1/x": true, "http://[::1]:8080/": true,
		"http://example.com/": false, "http://10.0.0.5/": false, "file:///etc/passwd": false, "http://localhost.evil.com/": false,
	} {
		if got := Local(raw) == nil; got != ok {
			t.Errorf("%s: local=%v, want %v", raw, got, ok)
		}
	}
}

func TestCheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer ok.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "db down: password=hunter2", 503) }))
	defer bad.Close()
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(5 * time.Second) }))
	defer slow.Close()
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/", http.StatusFound)
	}))
	defer away.Close()

	res, _, _ := Check(context.Background(), []Target{
		{"ok", ok.URL}, {"bad", bad.URL}, {"slow", slow.URL}, {"away", away.URL}, {"remote", "http://example.com/"},
	})
	if !res[0].Healthy() || res[0].Status != 200 {
		t.Errorf("ok: %+v", res[0])
	}
	if res[1].Healthy() || res[1].Status != 503 || strings.Contains(res[1].Error, "hunter2") {
		t.Errorf("bad: %+v (body must not be kept)", res[1])
	}
	if res[2].Healthy() || !strings.Contains(res[2].Error, "timed out") {
		t.Errorf("slow: %+v", res[2])
	}
	if res[3].Healthy() || !strings.Contains(res[3].Error, "this Mac") {
		t.Errorf("redirect off this Mac followed: %+v", res[3])
	}
	if res[4].Healthy() || res[4].LatencyMS != 0 {
		t.Errorf("remote URL requested: %+v", res[4])
	}
}
