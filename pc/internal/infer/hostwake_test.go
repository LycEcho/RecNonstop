package infer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHostWakePostsAuthenticatedWakeRequest(t *testing.T) {
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		if r.Method != http.MethodPost {
			t.Errorf("method = %q, want POST", r.Method)
		}
		if r.URL.Path != "/api/wake" {
			t.Errorf("path = %q, want /api/wake", r.URL.Path)
		}
		if got := r.Header.Get("Content-Type"); !strings.HasPrefix(got, "application/json") {
			t.Errorf("Content-Type = %q, want application/json", got)
		}
		if got := r.Header.Get("X-Api-Token"); got != "test-token" {
			t.Errorf("X-Api-Token = %q, want test-token", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read request body: %v", err)
		}
		if got := string(body); got != "{}" {
			t.Errorf("body = %q, want {}", got)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()

	hostWake(context.Background(), srv.URL+"/api/wake", "test-token")
	if !called {
		t.Fatal("wake endpoint was not called")
	}
}

func TestHostWakeNoopWhenURLIsEmpty(t *testing.T) {
	hostWake(context.Background(), "", "ignored")
}
