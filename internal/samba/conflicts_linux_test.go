package samba

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

func TestDisableEntwareSMBAutostart(t *testing.T) {
	dir := t.TempDir()
	script := filepath.Join(dir, "S91smb")
	backup := t.TempDir()
	writeScript := func(contents string, mode os.FileMode) fsIdentity {
		t.Helper()
		if err := os.WriteFile(script, []byte(contents), mode); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(script)
		if err != nil {
			t.Fatal(err)
		}
		return smbFileIdentity(info)
	}
	stop := func() error {
		if _, err := os.Lstat(script); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("script remained in init directory while stopping: %v", err)
		}
		return nil
	}
	original := writeScript("old non-executable script", 0644)
	if err := disableEntwareSMBAutostart(script, backup, original, stop); err != nil {
		t.Fatal(err)
	}
	reinstalled := writeScript("package restored the script", 0755)
	stopErr := errors.New("stop failed")
	if err := disableEntwareSMBAutostart(script, backup, reinstalled, func() error { return stopErr }); !errors.Is(err, stopErr) {
		t.Fatalf("stop error was lost: %v", err)
	}
	info, err := os.Lstat(script)
	if err != nil || smbFileIdentity(info) != reinstalled {
		t.Fatalf("package script was not restored with its original identity: %v", err)
	}
	if err := disableEntwareSMBAutostart(script, backup, reinstalled, stop); err != nil {
		t.Fatal(err)
	}
	saved, err := filepath.Glob(filepath.Join(backup, "*", "S91smb"))
	if err != nil || len(saved) != 2 {
		t.Fatalf("expected two distinct backups, got %v: %v", saved, err)
	}
	contents := make(map[string]os.FileMode)
	for _, path := range saved {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		contents[string(data)] = info.Mode()
	}
	if contents["old non-executable script"] != original.mode || contents["package restored the script"] != reinstalled.mode {
		t.Fatalf("backup contents or permissions changed: %v", contents)
	}
}

func TestSMBConflictEndpoint(t *testing.T) {
	cfg := config.Default()
	cfg.SMB.ListenIP, cfg.SMB.Ports = "192.168.1.250", "139"
	endpoint, err := configuredSMBEndpoint(cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		addr string
		port uint16
		want bool
	}{
		{"0.0.0.0", 445, true}, {"::", 445, true},
		{"192.168.1.250", 445, true}, {"::ffff:192.168.1.250", 139, true},
		{"192.168.1.1", 445, false}, {"192.168.1.250", 1445, false},
	} {
		if got := endpoint.overlaps(netip.MustParseAddr(test.addr), test.port); got != test.want {
			t.Errorf("%s:%d overlap = %v", test.addr, test.port, got)
		}
	}
}

func TestSMBConflictFindsActualSocketOwner(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	cfg := config.Default()
	cfg.SMB.ListenIP = "127.0.0.1"
	cfg.SMB.Ports = fmt.Sprint(listener.Addr().(*net.TCPAddr).Port)
	cfg.Paths.SambaPidDir = filepath.Join(t.TempDir(), "pids")
	m := &Manager{}
	report, err := m.InspectConflicts(context.Background(), cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Listeners) != 1 || report.Listeners[0].Address != "127.0.0.1" ||
		report.Listeners[0].Owner != "samba.test" || report.ID != "" {
		t.Fatalf("unexpected report for foreign listener: %+v", report)
	}
	if err := m.CheckConflicts(context.Background(), cfg, false); err == nil {
		t.Fatal("foreign listener allowed")
	}
	cfg.SMB.Enabled = true
	cfg.SMB.AutoDisableEntwareSamba = true
	if err := m.PrepareStart(context.Background(), cfg, false); err == nil ||
		!strings.Contains(err.Error(), "conflicts with samba.test") {
		t.Fatalf("automatic resolution allowed a foreign listener: %v", err)
	}
	cfg.SMB.ListenIP = "127.0.0.2"
	if err := m.CheckConflicts(context.Background(), cfg, false); err != nil {
		t.Fatalf("listener on a separate address blocks SMB: %v", err)
	}
}

func TestSMBConflictSeparatesManagedSambaAndEntwareClients(t *testing.T) {
	cfg := config.Default()
	managed := smbProcess{pid: 50, exe: entwareSMBBinary, args: "smbd\x00-D\x00--configfile\x00" + cfg.Paths.SambaConf + "\x00", start: "20"}
	entware := smbProcess{pid: 51, exe: entwareSMBBinary, args: "smbd\x00-D\x00", start: "21"}
	active := smbProcess{pid: 52, exe: entwareSMBBinary, args: entware.args, parent: "51"}
	child := smbProcess{pid: 54, exe: entwareSMBBinary, args: managed.args, parent: "50"}
	socket := smbSocket{state: "0A", port: 445, owners: []smbProcess{managed, child}}
	if owner := socketSMBOwner(socket, managed, entware, cfg); owner != "Keenetic SMB" {
		t.Fatal(owner)
	}
	socket.owners = []smbProcess{managed, entware}
	if owner := socketSMBOwner(socket, managed, entware, cfg); owner != "Multiple services" {
		t.Fatal(owner)
	}
	socket.owners = []smbProcess{entware, active}
	if owner := socketSMBOwner(socket, managed, entware, cfg); owner != entwareSMBLabel {
		t.Fatal(owner)
	}
	endpoint, _ := configuredSMBEndpoint(cfg, true)
	socket.state = "01"
	socket.port = 139
	socket.owners = []smbProcess{active}
	if !hasEntwareSMBClient(socket, endpoint, entware) {
		t.Fatal("active client on port 139 was missed")
	}
	socket.owners = []smbProcess{child}
	if hasEntwareSMBClient(socket, endpoint, entware) {
		t.Fatal("a managed client was treated as an Entware client")
	}
}

func TestSMBEntwareAutostartRiskAndShares(t *testing.T) {
	cfg := config.Default()
	cfg.SMB.ListenIP = "192.168.1.250"
	endpoint, _ := configuredSMBEndpoint(cfg, true)
	const global = "[global]\nusershare max shares = 0\nregistry shares = No\nconfig backend = file\n"
	for _, test := range []struct {
		settings        string
		overlap, shared bool
	}{
		{"bind interfaces only = No\n", true, false},
		{"bind interfaces only = Yes\ninterfaces = 192.168.1.1/32\n", false, false},
		{"bind interfaces only = Yes\ninterfaces = br0\n", true, false},
		{"bind interfaces only = Yes\ninterfaces = 192.168.1.250\n", true, false},
		{"smb ports = 1445\n", false, false},
		{"\n[homes]\n", true, true},
		{"usershare max shares = 8\n", true, true},
	} {
		t.Run(strings.TrimSpace(test.settings), func(t *testing.T) {
			info := parseEntwareSMBConfig(global + test.settings)
			if info.mayOverlap(endpoint) != test.overlap || info.shared() != test.shared {
				t.Fatalf("unexpected verdict for %s", test.settings)
			}
		})
	}
	if !externalEntwareSMBConfig("include = /opt/etc/samba/%m.conf") ||
		externalEntwareSMBConfig("log file = /opt/var/log/samba/%m") {
		t.Fatal("did not distinguish dynamic configuration from normal log directives")
	}
}
