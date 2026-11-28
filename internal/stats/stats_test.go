package stats

import "testing"

func TestDiskUsageExcludesReservedBlocksFromUsedSpace(t *testing.T) {
	got := diskUsageFromBlocks("/share", 4096, 1000, 700, 650)
	want := Disk{Path: "/share", Total: 4096000, Used: 1228800, Free: 2662400, UsedPC: 30}
	if got != want {
		t.Fatalf("disk usage = %+v, want %+v", got, want)
	}
}
