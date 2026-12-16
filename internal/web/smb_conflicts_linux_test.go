package web

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
	"github.com/FlyMater/keenetic-smb-ui-tm/internal/timemachine"
)

func TestSMBAutoRecoveryChecksConflictsWithoutDiskSelection(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Default()
	dir := t.TempDir()
	cfg.Paths.ConfigFile = filepath.Join(dir, "config.json")
	cfg.Paths.SambaPidDir = filepath.Join(dir, "pids")
	cfg.SMB.ListenIP = "127.0.0.1"
	cfg.SMB.Ports = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	cfg.SMB.Enabled = true
	cfg.SMB.AutoDisableEntwareSamba = false
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()

	if err := server.reconcileTimeMachine(context.Background(), false, false); err != nil {
		t.Fatalf("recovery attempted with option disabled: %v", err)
	}
	cfg.SMB.AutoDisableEntwareSamba = true
	if err := server.reconcileTimeMachine(context.Background(), false, false); err == nil ||
		!strings.Contains(err.Error(), "conflicts with") {
		t.Fatalf("recovery did not check the blocked port: %v", err)
	}
	server.tm.paused = true
	if err := server.reconcileTimeMachine(context.Background(), false, false); err != nil {
		t.Fatalf("recovery attempted after a manual stop: %v", err)
	}
}

func TestSMBConflictAfterFormatPreviewStopsBeforeWriting(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Default()
	cfg.Paths.ConfigFile = filepath.Join(t.TempDir(), "config.json")
	cfg.SMB.ListenIP = "127.0.0.1"
	cfg.SMB.Ports = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	server, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer server.cancel()
	request := diskFormatRequest{
		FormatTarget: timemachine.FormatTarget{Disk: "sdb", DiskID: strings.Repeat("a", 64), Format: "hfsplus"},
		TimeMachine:  timeMachineRequest{TimeMachine: config.TimeMachine{Enabled: true}},
	}
	token, err := server.rememberFormatConfirmation(request, timemachine.FormatPlan{}, nil, time.Now(), 1)
	if err != nil {
		t.Fatal(err)
	}
	request.Confirmation = token
	raw, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/local-disks/format", strings.NewReader(string(raw)))
	req.Header.Set("Content-Type", "application/json")
	req.SetBasicAuth(cfg.Web.User, cfg.Web.Password)
	res := httptest.NewRecorder()
	server.http.Handler.ServeHTTP(res, req)
	if res.Code != http.StatusUnprocessableEntity || !strings.Contains(res.Body.String(), "conflicts with") {
		t.Fatalf("format did not reject the new external listener: %d %s", res.Code, res.Body)
	}
	status := server.formatStatus
	if status.Status != "not_started" || status.Writing {
		t.Fatalf("unexpected write status: %+v", status)
	}
}
