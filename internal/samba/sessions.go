package samba

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"time"
)

var sessionServerID = regexp.MustCompile(`^(?:[0-9]+:)?[1-9][0-9]*(?:\.[0-9]+)?$`)

// SessionCount reads the live session table for the managed Samba instance.
func (m *Manager) SessionCount(ctx context.Context) (int, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, "smbstatus", "-p", "--configfile", m.cfg.Paths.SambaConf)
	cmd.WaitDelay = 250 * time.Millisecond
	output, err := cmd.Output()
	if err != nil {
		return 0, false
	}
	return parseSessionTable(output)
}

func parseSessionTable(output []byte) (int, bool) {
	header := []string{"PID", "Username", "Group", "Machine"}
	lines := bufio.NewScanner(bytes.NewReader(output))
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) >= len(header) && slices.Equal(fields[:len(header)], header) {
			break
		}
	}
	if !lines.Scan() {
		return 0, false
	}
	separator := strings.TrimSpace(lines.Text())
	if separator == "" || strings.Trim(separator, "-") != "" {
		return 0, false
	}

	count := 0
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		if len(fields) >= 6 && sessionServerID.MatchString(fields[0]) {
			count++
		}
	}
	if lines.Err() != nil {
		return 0, false
	}
	return count, true
}
