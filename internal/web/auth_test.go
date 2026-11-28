package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

func TestUnauthorizedBrowserDoesNotReceiveBasicChallenge(t *testing.T) {
	cfg := config.Default()
	server := &Server{cfg: cfg, sessions: newSessions()}
	handler := server.auth(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	tests := []struct {
		name      string
		prepare   func(*http.Request)
		status    int
		challenge bool
	}{
		{"browser before asset refresh", func(r *http.Request) { r.Header.Set("Sec-Fetch-Mode", "cors") }, 401, false},
		{"browser without fetch metadata", func(r *http.Request) { r.Header.Set("X-Requested-With", "keenetic-smb-ui") }, 401, false},
		{"session invalidated by restart", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "old-session"})
		}, 401, false},
		{"command line negotiation", func(*http.Request) {}, 401, true},
		{"valid Basic credentials", func(r *http.Request) { r.SetBasicAuth(cfg.Web.User, cfg.Web.Password) }, 204, false},
		{"valid browser session", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: sessionCookie, Value: server.sessions.create()})
		}, 204, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/api/status", nil)
			tt.prepare(request)
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			hasChallenge := response.Header().Get("WWW-Authenticate") != ""
			if response.Code != tt.status || hasChallenge != tt.challenge {
				t.Fatalf("status %d, Basic challenge %t, want %d and %t", response.Code, hasChallenge, tt.status, tt.challenge)
			}
		})
	}
}
