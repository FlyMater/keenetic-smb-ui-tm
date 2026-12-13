package web

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

func TestLogDebugSetting(t *testing.T) {
	server, cfg := newLogDebugTestServer(t)
	for _, step := range []struct {
		method, body string
		auth         bool
		status       int
		enabled      bool
	}{
		{http.MethodGet, "", false, 401, false},
		{http.MethodPatch, `{"enabled":true}`, false, 401, false},
		{http.MethodGet, "", true, 200, false},
		{http.MethodPatch, `{}`, true, 400, false},
		{http.MethodPatch, `{"enabled":null}`, true, 400, false},
		{http.MethodPatch, `{"enabled":true} {}`, true, 400, false},
		{http.MethodPatch, `{"enabled":true}`, true, 200, true},
		{http.MethodPatch, `{"enabled":true}`, true, 200, true},
		{http.MethodPatch, `{"enabled":false}`, true, 200, false},
	} {
		res := logDebugRequest(server, step.method, step.body, step.auth)
		if res.Code != step.status {
			t.Fatalf("%s %s: %d %s", step.method, step.body, res.Code, res.Body)
		}
		if res.Code == http.StatusOK {
			var data map[string]bool
			if err := json.Unmarshal(res.Body.Bytes(), &data); err != nil || data["enabled"] != step.enabled {
				t.Fatalf("unexpected settings response: %s (%v)", res.Body, err)
			}
		}
		saved, err := config.Load(cfg.Paths.ConfigFile)
		if err != nil || saved.SMB.DebugLogging != step.enabled || server.smb.Running() {
			t.Fatalf("unexpected saved setting or Samba state: %v", err)
		}
	}
	if _, err := os.Stat(cfg.Paths.SambaConf); !os.IsNotExist(err) {
		t.Fatalf("stopped Samba configuration was touched: %v", err)
	}
	cfg.Web.ReadOnly = true
	if res := logDebugRequest(server, http.MethodGet, "", true); !strings.Contains(res.Body.String(), `"readonly": true`) {
		t.Fatalf("read-only state missing: %s", res.Body)
	}
	if res := logDebugRequest(server, http.MethodPatch, `{"enabled":true}`, true); res.Code != http.StatusForbidden {
		t.Fatalf("read-only panel accepted PATCH: %d", res.Code)
	}
}

func TestLogDebugRejectsActiveOrUnknownSMBSessions(t *testing.T) {
	server, cfg := newLogDebugTestServer(t)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	smbd := filepath.Join(bin, "smbd")
	if err := os.WriteFile(smbd, data, 0700); err != nil {
		t.Fatal(err)
	}
	process := exec.Command(smbd, "-test.run=^TestLogDebugSambaProcess$", "--", "--configfile", cfg.Paths.SambaConf)
	stdin, err := process.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := process.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = process.Wait()
	})
	if err := os.WriteFile(filepath.Join(cfg.Paths.SambaPidDir, "smbd.pid"), []byte(strconv.Itoa(process.Process.Pid)), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "testparm"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, sessions := range []string{
		"printf '%s\\n' 'PID Username Group Machine Protocol Version' '--------' '123 backup users mac SMB3 -'",
		"exit 1",
	} {
		if err := os.WriteFile(filepath.Join(bin, "smbstatus"), []byte("#!/bin/sh\n"+sessions+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		if res := logDebugRequest(server, http.MethodPatch, `{"enabled":false}`, true); res.Code != http.StatusOK {
			t.Fatalf("reapplying the current state should not check sessions: %d %s", res.Code, res.Body)
		}
		res := logDebugRequest(server, http.MethodPatch, `{"enabled":true}`, true)
		if res.Code != http.StatusConflict || cfg.SMB.DebugLogging || !server.smb.Running() {
			t.Fatalf("expected refusal with Samba still running: %d %s", res.Code, res.Body)
		}
	}
}

func TestLogDebugSambaProcess(t *testing.T) {
	if filepath.Base(os.Args[0]) == "smbd" {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
}

func newLogDebugTestServer(t *testing.T) (*Server, *config.Config) {
	t.Helper()
	cfg := config.Default()
	dir := t.TempDir()
	cfg.Paths = config.Paths{ConfigFile: filepath.Join(dir, "config.json"), SambaConf: filepath.Join(dir, "smb.conf"), SambaPidDir: dir, DataDir: dir}
	cfg.SMB.SharePath = filepath.Join(dir, "share")
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.cancel)
	return server, cfg
}

func logDebugRequest(server *Server, method, body string, auth bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "/api/logs/debug", strings.NewReader(body))
	if auth {
		req.SetBasicAuth(server.cfg.Web.User, server.cfg.Web.Password)
	}
	res := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(res, req)
	return res
}
