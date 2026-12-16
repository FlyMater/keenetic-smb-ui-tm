package timemachine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWholeDiskGPTRequiresPartitionWipe(t *testing.T) {
	dir := t.TempDir()
	sfdisk := filepath.Join(dir, "sfdisk")
	if err := os.WriteFile(sfdisk, []byte("#!/bin/sh\n[ \"$1\" = --help ] || exit 99\nprintf '%s\\n' ' -w, --wipe <mode>'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkPartitionWipeSupport(context.Background(), sfdisk); err == nil || !strings.Contains(err.Error(), "--wipe-partitions") {
		t.Fatalf("sfdisk without partition wipe support was accepted: %v", err)
	}
}

func TestWholeDiskGPTRemovesOldSignaturesBeforeReread(t *testing.T) {
	tools := make(map[string]string)
	for _, name := range []string{"sfdisk", "blkid"} {
		path, err := exec.LookPath(name)
		if err != nil {
			t.Skipf("%s is unavailable", name)
		}
		tools[name] = path
	}
	ctx := context.Background()
	const diskSize = 96 << 20
	for _, spec := range formatSpecs {
		t.Run(spec.name, func(t *testing.T) {
			mkfs, err := exec.LookPath(spec.tool)
			if err != nil {
				t.Skipf("%s is unavailable", spec.tool)
			}
			dir := t.TempDir()
			file, err := os.Create(filepath.Join(dir, "disk.img"))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := file.Truncate(diskSize); err != nil {
				t.Fatal(err)
			}
			sysfs := filepath.Join(dir, "sda")
			if err := os.MkdirAll(filepath.Join(sysfs, "queue"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(sysfs, "queue", "logical_block_size"), []byte("512\n"), 0600); err != nil {
				t.Fatal(err)
			}
			plan := preparedFormat{
				disk:  usbDisk{usbBlock: usbBlock{USBDevice: USBDevice{Name: "sda", Size: diskSize}, sysfs: sysfs}},
				tools: tools, spec: spec,
			}
			table, err := plan.writeWholeDiskGPT(ctx, file)
			if err != nil {
				t.Fatal(err)
			}
			part := table.Partitions[0]
			fs, err := os.Create(filepath.Join(dir, "filesystem.img"))
			if err != nil {
				t.Fatal(err)
			}
			defer fs.Close()
			if err := fs.Truncate(int64(part.Size * table.SectorSize)); err != nil {
				t.Fatal(err)
			}
			args := append([]string(nil), spec.args...)
			if spec.name == "ext4" || spec.name == "ntfs" {
				args = append(args, "-F")
			}
			if out, err := blockCommand(ctx, mkfs, fs, "", append(args, blockArgument)...); err != nil {
				t.Fatalf("create old filesystem: %v\n%s", err, out)
			}
			if _, err := fs.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.NewOffsetWriter(file, int64(part.Start*table.SectorSize)), fs); err != nil {
				t.Fatal(err)
			}
			if _, err := verifyWholeDiskGPT(ctx, tools, file, "sda", diskSize, 512, spec); err == nil ||
				!strings.Contains(err.Error(), "Old signatures remain") {
				t.Fatalf("old filesystem was not rejected before reread: %v", err)
			}
			after, err := plan.writeWholeDiskGPT(ctx, file)
			if err != nil {
				t.Fatal(err)
			}
			if after.Partitions[0].Start != part.Start || after.Partitions[0].Size != part.Size {
				t.Fatalf("the new partition moved away from the test signature: %+v", after)
			}
		})
	}
}

func TestFormatRejectsUnidentifiedSwap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "detached") + `\040(deleted)`
	data := []byte("Filename Type Size Used Priority\n" + path + " partition 939452 0 -1\n")
	if err := checkFormatSwap(data, "/sys/block/sdn", nil); !errors.Is(err, errUnknownSwap) {
		t.Fatalf("deleted swap must prevent formatting, got %v", err)
	}
	if err := checkFormatSwap([]byte("Filename Type Size Used Priority\n"), "/sys/block/sdn", nil); err != nil {
		t.Fatalf("empty swap table must allow checking the remaining protections, got %v", err)
	}
}

func TestFormatTargetScope(t *testing.T) {
	disk := usbDisk{
		usbBlock: usbBlock{USBDevice: USBDevice{Name: "sda", ID: "disk-a", Size: 1024 * 1024}},
		partitions: []usbBlock{
			{USBDevice: USBDevice{Name: "sda1", ID: "part-one", Size: 4 * 1024}, number: "1"},
			{USBDevice: USBDevice{Name: "sda2", ID: "part-two", Size: 4 * 1024}, number: "2"},
		},
	}
	_, selected, affected, err := findFormatTarget([]usbDisk{disk}, FormatTarget{Disk: "sda", DiskID: "disk-a", Partition: "sda2", PartitionID: "part-two"})
	if err != nil || selected.Name != "sda2" || len(affected) != 1 || affected[0].Name != "sda2" {
		t.Fatalf("partition selection returned %+v, %+v, %v", selected, affected, err)
	}
	_, selected, affected, err = findFormatTarget([]usbDisk{disk}, FormatTarget{Disk: "sda", DiskID: "disk-a"})
	if err != nil || selected.Name != "sda" || len(affected) != 3 {
		t.Fatalf("whole disk selection returned %+v, %+v, %v", selected, affected, err)
	}
	_, _, _, err = findFormatTarget([]usbDisk{disk}, FormatTarget{Disk: "sda", DiskID: "disk-a", Partition: "sdb1", PartitionID: "part-two"})
	if !errors.Is(err, errFormatTarget) {
		t.Fatalf("partition belonging to another device returned %v", err)
	}
	_, _, _, err = findFormatTarget([]usbDisk{disk}, FormatTarget{Disk: "sda", DiskID: "previous-disk"})
	if !errors.Is(err, errFormatTarget) {
		t.Fatalf("changed media under the same name returned %v", err)
	}
}

func TestKeeneticWritableFormatDrivers(t *testing.T) {
	if !formatDriverAvailable([]string{"ext4"}, "ext4", false) ||
		!formatDriverAvailable([]string{"thfsplus"}, "hfsplus", false) ||
		!formatDriverAvailable([]string{"tntfs"}, "ntfs", false) ||
		!formatDriverAvailable([]string{"fuseblk"}, "ntfs", true) {
		t.Fatal("an installed driver was not recognized")
	}
	if formatDriverAvailable([]string{"ntfs", "fuseblk"}, "ntfs", false) {
		t.Fatal("legacy read-only NTFS or generic FUSE enabled formatting")
	}
}

func TestFormatConfirmationTracksMediaAndMounts(t *testing.T) {
	confirmed := FormatPlan{identity: "USB port and media A", confirmed: "101:/tmp/mnt/A"}
	unmounted := FormatPlan{identity: confirmed.identity}
	replacement := FormatPlan{identity: "USB port and media B", confirmed: confirmed.confirmed}
	if !confirmed.SameTarget(unmounted) || confirmed.SameConfirmation(unmounted) {
		t.Fatal("unmount must require a fresh confirmation but preserve the target")
	}
	if confirmed.SameTarget(replacement) || confirmed.SameConfirmation(replacement) {
		t.Fatal("new media inherited the old confirmation")
	}
}

// Exercise the real tools with an inherited descriptor on a disposable
// regular file. No host block devices are needed.
func TestFormatPartitionTableCommands(t *testing.T) {
	sfdisk, err := exec.LookPath("sfdisk")
	if err != nil {
		t.Skip("sfdisk is unavailable")
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "usb.img"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(64 << 20); err != nil {
		t.Fatal(err)
	}
	run := func(input string, args ...string) []byte {
		t.Helper()
		out, err := blockCommand(context.Background(), sfdisk, file, input, args...)
		if err != nil {
			t.Fatalf("sfdisk %v: %v\n%s", args, err, out)
		}
		return out
	}
	inspect := func() diskTable {
		t.Helper()
		var result struct{ PartitionTable diskTable }
		out := run("", "--json", blockArgument)
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("invalid partition table: %v\n%s", err, out)
		}
		return result.PartitionTable
	}
	ext4, ntfs := formatSpecs[0], formatSpecs[2]
	run("label: gpt\n\nsize=16MiB, type="+ext4.gpt+"\ntype="+ext4.gpt+"\n",
		"--no-reread", "--no-tell-kernel", "--wipe", "always", blockArgument)
	before := inspect()
	if before.Label != "gpt" || len(before.Partitions) != 2 {
		t.Fatalf("test disk was not initialized: %+v", before)
	}
	part := usbBlock{USBDevice: USBDevice{Name: "sda1", Size: 16 << 20}, number: "1", start: 2048}
	change, err := partitionType(before, part, ntfs)
	if err != nil || change != ntfs.gpt {
		t.Fatalf("expected an NTFS partition type change for %+v, got %q, %v", before, change, err)
	}
	stale := part
	stale.start++
	if _, err := partitionType(before, stale, ntfs); err == nil {
		t.Fatal("partition with stale kernel geometry was accepted")
	}
	payload := []byte("retain the contents of the other partition")
	const otherPartition = (16 << 20) + (1 << 20)
	if _, err := file.WriteAt(payload, otherPartition); err != nil {
		t.Fatal(err)
	}
	beforeDump := run("", "--dump", blockArgument)
	run("", "--no-reread", "--no-tell-kernel", "--part-type", blockArgument, "1", change)
	afterDump := run("", "--dump", blockArgument)
	if !bytes.Equal(bytes.Replace(bytes.ToLower(beforeDump), []byte(ext4.gpt), []byte(ntfs.gpt), 1), bytes.ToLower(afterDump)) {
		t.Fatalf("partition type update changed other data:\n%s\n%s", beforeDump, afterDump)
	}
	got := make([]byte, len(payload))
	if _, err := file.ReadAt(got, otherPartition); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("the neighboring partition changed: %q, %v", got, err)
	}
	run("label: gpt\n\ntype="+ext4.gpt+"\n", "--no-reread", "--no-tell-kernel", "--wipe", "always", blockArgument)
	after := inspect()
	if after.Label != "gpt" || len(after.Partitions) != 1 {
		t.Fatalf("the whole disk did not become a single GPT partition: %+v", after)
	}
}

func TestFormatFilesystemTools(t *testing.T) {
	blkid, err := exec.LookPath("blkid")
	if err != nil {
		t.Skip("blkid is unavailable")
	}
	for _, spec := range formatSpecs {
		t.Run(spec.name, func(t *testing.T) {
			tool, err := exec.LookPath(spec.tool)
			if err != nil {
				t.Skipf("%s is unavailable", spec.tool)
			}
			file, err := os.Create(filepath.Join(t.TempDir(), "filesystem.img"))
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := file.Truncate(96 << 20); err != nil {
				t.Fatal(err)
			}
			var args []string
			if spec.name == "ext4" || spec.name == "ntfs" {
				// These tools require explicit approval to format a regular
				// file. Production passes a validated Linux block device.
				args = append(args, "-F")
			}
			args = append(args, spec.args...)
			args = append(args, blockArgument)
			out, err := blockCommand(context.Background(), tool, file, "", args...)
			if err != nil {
				t.Fatalf("%s: %v\n%s", spec.tool, err, out)
			}
			metadata, err := probeBlock(context.Background(), blkid, file)
			if err != nil || !bytes.Contains([]byte(metadata), []byte("TYPE="+spec.name)) ||
				!bytes.Contains([]byte(metadata), []byte("UUID=")) {
				t.Fatalf("unexpected signature %q: %v", metadata, err)
			}
			if spec.name == "hfsplus" {
				var header [8]byte
				const journaled = 1 << 13
				if _, err := file.ReadAt(header[:], 1024); err != nil || binary.BigEndian.Uint32(header[4:])&journaled != 0 {
					t.Fatalf("expected an unjournaled HFS+ volume header: %x, %v", header, err)
				}
			}
		})
	}
}
