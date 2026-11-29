package samba

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/FlyMater/keenetic-smb-ui-tm/internal/config"
)

const sessionTableHeader = `PID     Username     Group        Machine                                   Protocol Version  Encryption  Signing
-------------------------------------------------------------------------------------------------------------------------
`

const macSessionRow = "12345   backup      users        mac (ipv4:192.168.1.2:62421)               SMB3_11          -           partial(AES-128-GMAC)\n"

func TestParseSessionTable(t *testing.T) {
	tests := []struct {
		name, output string
		count        int
		available    bool
	}{
		{"empty table", sessionTableHeader, 0, true},
		{"Mac connected", "\nSamba version 4.24.5\n" + sessionTableHeader + macSessionRow, 1, true},
		{"several sessions and diagnostics", macSessionRow + sessionTableHeader + macSessionRow +
			"12345   guest       users        pc (ipv4:192.168.1.3:62422)                SMB2_10          -           -\n" +
			"12345.1 backup      users        mac (ipv4:192.168.1.2:62422)               SMB3_11          -           -\n" +
			"Unexpected diagnostics from the Samba server\n", 3, true},
		{"profiling output", "System Calls\nsyscall_opendir_count: 1\n", 0, false},
		{"missing separator", "PID Username Group Machine Protocol Version\n" + macSessionRow, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			count, available := parseSessionTable([]byte(tt.output))
			if count != tt.count || available != tt.available {
				t.Fatalf("got (%d, %t), want (%d, %t)", count, available, tt.count, tt.available)
			}
		})
	}
}

func TestSessionCountUsesManagedConfiguration(t *testing.T) {
	cfg := config.Default()
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	cfg.Paths.SambaConf = filepath.Join(dir, "managed samba.conf")
	t.Setenv("TEST_MANAGED_SMB_CONF", cfg.Paths.SambaConf)
	manager := New(cfg)

	if count, available := manager.SessionCount(context.Background()); count != 0 || available {
		t.Fatalf("missing smbstatus returned (%d, %t)", count, available)
	}

	smbstatus := filepath.Join(dir, "smbstatus")
	script := `#!/bin/sh
[ "$#" -eq 3 ] && [ "$1" = "-p" ] && [ "$2" = "--configfile" ] && [ "$3" = "$TEST_MANAGED_SMB_CONF" ] || exit 2
printf '%s' '` + sessionTableHeader + macSessionRow + `'
`
	if err := os.WriteFile(smbstatus, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	if count, available := manager.SessionCount(context.Background()); count != 1 || !available {
		t.Fatalf("managed session count returned (%d, %t)", count, available)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if count, available := manager.SessionCount(ctx); count != 0 || available {
		t.Fatalf("cancelled session count returned (%d, %t)", count, available)
	}
	if err := os.WriteFile(smbstatus, []byte(script+"exit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if count, available := manager.SessionCount(context.Background()); count != 0 || available {
		t.Fatalf("failed smbstatus returned (%d, %t)", count, available)
	}
}
