//go:build linux
// +build linux

package stats

import "syscall"

func diskUsage(path string) (Disk, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return Disk{}, false
	}
	blockSize := st.Frsize
	if blockSize <= 0 {
		blockSize = st.Bsize
	}
	if blockSize <= 0 || st.Blocks == 0 {
		return Disk{}, false
	}
	return diskUsageFromBlocks(path, uint64(blockSize), st.Blocks, st.Bfree, st.Bavail), true
}
