package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleTrackRejectsBadInput(t *testing.T) {
	app := &App{} // validation fails before the DB is touched
	cases := map[string]string{
		"not json":      `nope`,
		"no ids":        `{"events":[{"type":"click"}]}`,
		"no events":     `{"visitorId":"v","sessionId":"s","events":[]}`,
		"only bad type": `{"visitorId":"v","sessionId":"s","events":[{"type":"evil"}]}`,
	}
	for name, body := range cases {
		rec := httptest.NewRecorder()
		app.handleTrack(rec, httptest.NewRequest(http.MethodPost, "/track", strings.NewReader(body)))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: got %d, want 400", name, rec.Code)
		}
	}
}

func TestClipAndBot(t *testing.T) {
	if got := clip("héllo wörld", 5); got != "héllo" {
		t.Errorf("clip split a rune: %q", got)
	}
	if !looksLikeBot("Mozilla/5.0 (compatible; Googlebot/2.1)") || looksLikeBot("Mozilla/5.0 (Windows NT 10.0) Chrome/120") {
		t.Error("bot detection wrong")
	}
}
