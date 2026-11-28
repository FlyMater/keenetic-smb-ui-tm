package ndms

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestCommandUsesFirmwareLibraries(t *testing.T) {
	t.Setenv("LD_LIBRARY_PATH", "/opt/lib:/lib")
	t.Setenv("NDM_MOUNT_ROOT", "/tmp/mnt")
	environment := command(context.Background(), "show version").Env
	if slices.ContainsFunc(environment, func(entry string) bool {
		return strings.HasPrefix(entry, "LD_LIBRARY_PATH=")
	}) {
		t.Fatal("ndmc inherited Entware's library path")
	}
	if !slices.Contains(environment, "NDM_MOUNT_ROOT=/tmp/mnt") {
		t.Fatal("ndmc lost the firmware mount root")
	}
}
