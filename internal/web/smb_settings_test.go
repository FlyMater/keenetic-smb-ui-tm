package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/acl"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/samba"
)

func TestSMBSettingsPatchRestrictions(t *testing.T) {
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	cfg.TimeMachine = &config.TimeMachine{Enabled: true, UUID: "usb", Share: "TimeMachine", User: "backup"}
	cfg.Folders = []config.Folder{{Enabled: true, Rules: []acl.Rule{{User: "admin", Access: "rw"}}}}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	request := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/smb/settings", strings.NewReader(body))
		req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		return res
	}
	report := request(http.MethodGet, "")
	if report.Code != http.StatusOK || strings.Contains(report.Body.String(), cfg.SMB.Users[0].Password) {
		t.Fatalf("unexpected GET response %d: %s", report.Code, report.Body)
	}
	var payload struct {
		Locked    map[string]string `json:"locked"`
		SharePath string            `json:"share_path"`
	}
	if err := json.Unmarshal(report.Body.Bytes(), &payload); err != nil || payload.SharePath != cfg.SMB.SharePath || len(payload.Locked) != 5 {
		t.Fatalf("incorrect current settings: %+v, %v", payload, err)
	}
	for _, tc := range []struct {
		body, field string
		status      int
	}{
		{`{"listen_ip":"192.168.1.9"}`, "listen_ip", 422},
		{`{"bind_device":"other"}`, "bind_device", 422},
		{`{"ports":"1445"}`, "ports", 422},
		{`{"enabled":false}`, "enabled", 422},
		{`{"share_readonly":true}`, "share_readonly", 422},
		{`{"min_protocol":"SMB3_11","max_protocol":"SMB2_10"}`, "max_protocol", 422},
		{`{"extra_options":["include = /elsewhere"]}`, "extra_options", 422},
		{`{"share_path":"/var/other"}`, "", 400},
		{`{"users":[]}`, "", 400},
		{`{}`, "", 200},
	} {
		res := request(http.MethodPatch, tc.body)
		var detail smbSettingsError
		if res.Code != tc.status || json.Unmarshal(res.Body.Bytes(), &detail) != nil || detail.Field != tc.field {
			t.Errorf("%s => %d %s", tc.body, res.Code, res.Body)
		}
	}
	cfg.Web.ReadOnly = true
	if res := request(http.MethodPatch, `{"server_string":"New"}`); res.Code != http.StatusForbidden {
		t.Fatalf("read-only editor accepted PATCH: %d", res.Code)
	}
}

func TestSMBAutoDisableEntwareSambaPreference(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	fresh, err := config.Load(path)
	if err != nil || !fresh.SMB.AutoDisableEntwareSamba {
		t.Fatalf("new installation must enable automatic conflict resolution: %v", err)
	}
	if err := os.WriteFile(path, []byte(`{"smb":{"enabled":true}}`), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	for _, step := range []struct {
		method, body string
		want         bool
	}{
		{http.MethodGet, "", true},
		{http.MethodPatch, `{"auto_disable_entware_samba":true}`, true},
		{http.MethodPatch, `{}`, true},
		{http.MethodPatch, `{"auto_disable_entware_samba":false}`, false},
	} {
		req := httptest.NewRequest(step.method, "/api/smb/settings", strings.NewReader(step.body))
		req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
		res := httptest.NewRecorder()
		server.http.Handler.ServeHTTP(res, req)
		var report struct{ Settings smbSettings }
		if err := json.Unmarshal(res.Body.Bytes(), &report); err != nil || res.Code != http.StatusOK ||
			report.Settings.AutoDisableEntwareSamba != step.want {
			t.Fatalf("%s %s: %d %s", step.method, step.body, res.Code, res.Body)
		}
		saved, err := config.Load(cfg.Paths.ConfigFile)
		if err != nil {
			t.Fatal(err)
		}
		if saved.SMB.AutoDisableEntwareSamba != step.want {
			t.Fatalf("saved preference = %t, want %t", saved.SMB.AutoDisableEntwareSamba, step.want)
		}
	}
}

func TestSMBSettingsTransactionPersistsOrRestores(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "testparm"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	failure := errors.New("smbd did not start")
	for _, installErr := range []error{nil, failure} {
		name := "persist"
		if installErr != nil {
			name = "rollback"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			cfg := config.Default()
			cfg.Paths = config.Paths{
				ConfigFile: filepath.Join(dir, "config.json"), DataDir: dir,
				SambaConf: filepath.Join(dir, "smb.conf"), SambaPidDir: dir,
			}
			if err := cfg.Save(); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(cfg.Paths.SambaConf, []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			server, err := New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer server.cancel()
			server.tm.paused = true
			old := cfg.Snapshot()
			input := editableSMBSettings(old.SMB)
			input.ServerString = "New name"
			input.ExtraOptions = []string{"kernel oplocks = yes"}
			next, invalid := prepareSMBSettings(&old, input)
			if invalid != nil {
				t.Fatal(invalid)
			}
			tx, err := samba.NewTransaction(filepath.Join(dir, "transaction"), cfg.Paths.ConfigFile, cfg.Paths.SambaConf)
			if err != nil {
				t.Fatal(err)
			}
			err = server.applySMBSettings(context.Background(), &old, &next, tx,
				func(_ context.Context, candidate *config.Config, _ diskBindings) error {
					if candidate.SMB.ServerString != input.ServerString || cfg.SMB.ServerString != old.SMB.ServerString || !server.tm.paused {
						t.Fatal("configuration changed before the install succeeded")
					}
					if err := os.WriteFile(cfg.Paths.SambaConf, []byte("candidate"), 0600); err != nil {
						return err
					}
					return installErr
				})
			if !errors.Is(err, installErr) || tx.Pending() || !server.tm.paused {
				t.Fatalf("unexpected transaction result %v; pending=%v", err, tx.Pending())
			}
			persisted, err := config.Load(cfg.Paths.ConfigFile)
			if err != nil {
				t.Fatal(err)
			}
			content, err := os.ReadFile(cfg.Paths.SambaConf)
			if err != nil {
				t.Fatal(err)
			}
			wantName, wantConfig := input.ServerString, "candidate"
			if installErr != nil {
				wantName, wantConfig = old.SMB.ServerString, "original"
			}
			if cfg.SMB.ServerString != wantName || persisted.SMB.ServerString != wantName || string(content) != wantConfig {
				t.Fatalf("unexpected live/file settings: %q %q %q", cfg.SMB.ServerString, persisted.SMB.ServerString, content)
			}
		})
	}
}
