package web

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

func TestSMBConflictResolutionRequiresAuthAndCurrentReport(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	selection, err := json.Marshal(smbConflictSelection{"expired", "127.0.0.1", "445"})
	if err != nil {
		t.Fatal(err)
	}
	stale := base64.RawURLEncoding.EncodeToString(selection)
	for _, test := range []struct {
		method, path, body string
		auth               bool
		code               int
	}{
		{http.MethodGet, "/api/smb/conflicts", "", false, http.StatusUnauthorized},
		{http.MethodPost, "/api/smb/conflicts/resolve", `{"id":"` + stale + `"}`, false, http.StatusUnauthorized},
		{http.MethodPost, "/api/smb/conflicts/resolve", `{"pid":1}`, true, http.StatusBadRequest},
		{http.MethodPost, "/api/smb/conflicts/resolve", `{"id":"` + stale + `"}`, true, http.StatusConflict},
	} {
		req := httptest.NewRequest(test.method, test.path, strings.NewReader(test.body))
		req.Header.Set("Content-Type", "application/json")
		if test.auth {
			req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		}
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		if res.Code != test.code {
			t.Fatalf("%s %s: got %d, want %d: %s", test.method, test.path, res.Code, test.code, res.Body)
		}
	}
}
