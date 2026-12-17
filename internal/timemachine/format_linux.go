package timemachine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"
)

type usbBlock struct {
	USBDevice
	sysfs, device, stamp, signature, number string
	start                                   uint64
}

type usbDisk struct {
	usbBlock
	partitions []usbBlock
	smart      SMARTDevice
}

type formatSpec struct {
	name, tool, gpt, mbr string
	args                 []string
}

var formatSpecs = []formatSpec{
	{"ext4", "mke2fs", "0fc63daf-8483-4772-8e79-3d69d8477de4", "83", []string{"-t", "ext4", "-O", "^metadata_csum,^metadata_csum_seed,^orphan_file", "-L", "TimeMachine"}},
	{"hfsplus", "mkfs.hfsplus", "48465300-0000-11aa-aa11-00306543ecac", "af", []string{"-v", "TimeMachine"}},
	{"ntfs", "mkntfs", "ebd0a0a2-b9e5-4433-87c0-68b6b72699c7", "7", []string{"-Q", "-L", "TimeMachine"}},
}

func formatTools() ([]DiskFormat, map[string]string) {
	tools := make(map[string]string)
	for _, name := range []string{"blkid", "wipefs", "sfdisk", "blockdev", "ndmc", "mke2fs", "mkfs.hfsplus", "mkntfs", "ntfs-3g"} {
		for _, dir := range []string{"/opt/sbin", "/opt/bin", "/opt/usr/sbin", "/opt/usr/bin", "/sbin", "/bin", "/usr/sbin", "/usr/bin"} {
			path := filepath.Join(dir, name)
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
				tools[name] = path
				break
			}
		}
	}
	filesystems, _ := os.ReadFile("/proc/filesystems")
	drivers := strings.Fields(string(filesystems))
	formats := make([]DiskFormat, 0, len(formatSpecs))
	for _, spec := range formatSpecs {
		format := DiskFormat{Name: spec.name}
		switch {
		case tools["blkid"] == "" || tools["wipefs"] == "" || tools["sfdisk"] == "" || tools["blockdev"] == "" || tools["ndmc"] == "":
			format.Reason = "Formatting requires blkid, wipefs, sfdisk, blockdev and ndmc"
		case tools[spec.tool] == "":
			format.Reason = "Filesystem formatting utility is unavailable"
		case !formatDriverAvailable(drivers, spec.name, tools["ntfs-3g"] != ""):
			format.Reason = "Filesystem driver is not active on the router"
		}
		formats = append(formats, format)
	}
	return formats, tools
}

func formatDriverAvailable(drivers []string, format string, ntfs3g bool) bool {
	switch format {
	case "ext4":
		return slices.Contains(drivers, "ext4")
	case "hfsplus":
		return slices.Contains(drivers, "hfsplus") || slices.Contains(drivers, "thfsplus")
	case "ntfs":
		return slices.Contains(drivers, "ntfs3") || slices.Contains(drivers, "tntfs") ||
			slices.Contains(drivers, "ufsd") || ntfs3g && slices.Contains(drivers, "fuseblk")
	}
	return false
}

func sysValue(path, name string) string {
	value, _ := os.ReadFile(filepath.Join(path, name))
	return strings.TrimSpace(string(value))
}

func loadUSBBlock(ctx context.Context, path, blkid string) usbBlock {
	block := usbBlock{USBDevice: USBDevice{Name: filepath.Base(path)}, sysfs: path}
	majorMinor := sysValue(path, "dev")
	sectors, sizeErr := strconv.ParseUint(sysValue(path, "size"), 10, 64)
	block.device = majorMinor
	block.Size = sectors * 512
	block.number = sysValue(path, "partition")
	start := sysValue(path, "start")
	if block.number != "" {
		var err error
		block.start, err = strconv.ParseUint(start, 10, 64)
		if err != nil {
			block.Reason = errFormatTarget.Error()
			return block
		}
	}
	info, statErr := os.Stat(path)
	if statErr != nil || sizeErr != nil || majorMinor == "" || sectors == 0 {
		block.Reason = errFormatTarget.Error()
		return block
	}
	block.stamp = fmt.Sprintf("%d:%s:%s:%s:%s", info.Sys().(*syscall.Stat_t).Ino, majorMinor,
		sysValue(path, "diskseq"), start, sysValue(path, "size"))
	if blkid == "" {
		return block
	}
	file, err := block.open(syscall.O_RDONLY)
	if err != nil {
		block.Reason = err.Error()
		return block
	}
	defer file.Close()
	data, err := probeBlock(ctx, blkid, file)
	if err != nil {
		block.Reason = err.Error()
		return block
	}
	block.signature = data
	block.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(path+"\x00"+block.stamp+"\x00"+data)))
	for _, line := range strings.Split(data, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "UUID":
			block.UUID = strings.ToLower(value)
		case "TYPE":
			block.Filesystem = value
		case "LABEL":
			block.Label = decodeBlockLabel(value)
		}
	}
	return block
}

func scanUSB(ctx context.Context, blkid string) ([]usbDisk, error) {
	items, err := os.ReadDir("/sys/block")
	if err != nil {
		return nil, err
	}
	disks := make([]usbDisk, 0)
	for _, item := range items {
		path, err := filepath.EvalSymlinks(filepath.Join("/sys/block", item.Name()))
		if err != nil {
			continue
		}
		dev := physicalDevice(sysValue(path, "dev"))
		if !dev.usb || dev.name != path || dev.composite {
			continue
		}
		smart := smartDevice(filepath.Join("/dev", item.Name()))
		disk := usbDisk{usbBlock: loadUSBBlock(ctx, path, blkid), smart: smart}
		children, err := os.ReadDir(path)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			childPath := filepath.Join(path, child.Name())
			if sysValue(childPath, "partition") != "" {
				disk.partitions = append(disk.partitions, loadUSBBlock(ctx, childPath, blkid))
			}
		}
		disks = append(disks, disk)
	}
	return disks, ctx.Err()
}

func (USBFormatter) Inventory(ctx context.Context) (FormatInventory, error) {
	formats, tools := formatTools()
	result := FormatInventory{Disks: []USBDisk{}, Formats: formats, UUIDProbeUnavailable: tools["blkid"] == ""}
	mounts, err := currentMounts()
	if err != nil {
		return result, err
	}
	entware, err := entwareDevice(mounts, "/opt")
	if err != nil {
		return result, err
	}
	disks, err := scanUSB(ctx, tools["blkid"])
	for _, disk := range disks {
		entry := USBDisk{USBDevice: disk.USBDevice, Partitions: []USBDevice{}}
		for _, partition := range disk.partitions {
			entry.Partitions = append(entry.Partitions, partition.USBDevice)
		}
		if disk.sysfs == entware.name {
			result.ExcludedDisks = append(result.ExcludedDisks, entry)
		} else {
			entry.SMART = disk.smart
			result.Disks = append(result.Disks, entry)
		}
	}
	return result, err
}

func (b usbBlock) open(flags int) (*os.File, error) {
	path := filepath.Join("/dev", b.Name)
	fd, err := syscall.Open(path, flags|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", b.Name, err)
	}
	file := os.NewFile(uintptr(fd), path)
	var st syscall.Stat_t
	var sys syscall.Stat_t
	err = syscall.Fstat(fd, &st)
	if err == nil {
		err = syscall.Stat(b.sysfs, &sys)
	}
	stamp := fmt.Sprintf("%d:%s:%s:%s:%s", sys.Ino, sysValue(b.sysfs, "dev"),
		sysValue(b.sysfs, "diskseq"), sysValue(b.sysfs, "start"), sysValue(b.sysfs, "size"))
	if err != nil || st.Mode&syscall.S_IFMT != syscall.S_IFBLK || linuxDevice(uint64(st.Rdev)) != b.device || stamp != b.stamp {
		file.Close()
		return nil, errFormatTarget
	}
	return file, nil
}

func linuxDevice(dev uint64) string {
	major := (dev>>8)&0xfff | (dev>>32)&0xfffff000
	minor := dev&0xff | (dev>>12)&0xffffff00
	return fmt.Sprintf("%d:%d", major, minor)
}

func blockCommand(ctx context.Context, tool string, file *os.File, input string, args ...string) ([]byte, error) {
	for i, arg := range args {
		if arg == blockArgument {
			args[i] = "/proc/self/fd/3"
		}
	}
	cmd := exec.CommandContext(ctx, tool, args...)
	cmd.ExtraFiles = []*os.File{file}
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.CombinedOutput()
}

const blockArgument = "<block device>"

func probeBlock(ctx context.Context, blkid string, file *os.File, options ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	args := append([]string{"-p", "-o", "export"}, options...)
	out, err := blockCommand(ctx, blkid, file, "", append(args, blockArgument)...)
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 2 && len(out) == 0 {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("Cannot verify filesystem signatures: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

func deviceMajorMinor(path string) string {
	info, err := os.Stat(path)
	if err != nil || info.Mode()&os.ModeDevice == 0 || info.Mode()&os.ModeCharDevice != 0 {
		return ""
	}
	return linuxDevice(uint64(info.Sys().(*syscall.Stat_t).Rdev))
}

func mountBlock(m mount) string {
	if _, err := os.Stat(filepath.Join("/sys/dev/block", m.device)); err == nil {
		return m.device
	}
	if strings.HasPrefix(m.source, "/dev/") {
		return deviceMajorMinor(m.source)
	}
	return ""
}

func findFormatTarget(disks []usbDisk, target FormatTarget) (usbDisk, usbBlock, []usbBlock, error) {
	for _, disk := range disks {
		if disk.Name != target.Disk || disk.ID != target.DiskID {
			continue
		}
		if target.Partition == "" {
			return disk, disk.usbBlock, append([]usbBlock{disk.usbBlock}, disk.partitions...), nil
		}
		for _, part := range disk.partitions {
			if part.Name == target.Partition && part.ID == target.PartitionID && part.Size > 1024 {
				return disk, part, []usbBlock{part}, nil
			}
		}
	}
	return usbDisk{}, usbBlock{}, nil, errFormatTarget
}

func containsFold(values []string, needle string) bool {
	return slices.ContainsFunc(values, func(value string) bool { return strings.EqualFold(value, needle) })
}

func checkFormatUse(disk usbDisk, affected []usbBlock, mounts []mount, guard FormatProtection) ([]string, []string, error) {
	onDisk := func(m mount) bool { return mountDevice(m).name == disk.sysfs }
	for _, path := range append([]string{"/"}, guard.Paths...) {
		if path == "" {
			continue
		}
		resolved, err := resolvePath(path)
		if err != nil {
			return nil, nil, errFormatUnavailable
		}
		if owner := coveringMount(mounts, resolved); owner.id == "" || onDisk(owner) {
			return nil, nil, errProtectedDisk
		}
	}
	// Mounted loop images, including a loop-backed /opt, may sit on a disk
	// without creating a sysfs holder on its partition.
	loops, err := filepath.Glob("/sys/block/loop*/loop/backing_file")
	if err != nil {
		return nil, nil, errFormatUnavailable
	}
	for _, loop := range loops {
		path := sysValue(filepath.Dir(loop), filepath.Base(loop))
		if path == "" || !filepath.IsAbs(path) || onDisk(coveringMount(mounts, path)) {
			return nil, nil, errProtectedDisk
		}
	}
	swapData, err := os.ReadFile("/proc/swaps")
	if err != nil {
		return nil, nil, errFormatUnavailable
	}
	if err := checkFormatSwap(swapData, disk.sysfs, mounts); err != nil {
		return nil, nil, err
	}
	all := append([]usbBlock{disk.usbBlock}, disk.partitions...)
	for _, block := range all {
		holders, err := os.ReadDir(filepath.Join(block.sysfs, "holders"))
		if err != nil {
			return nil, nil, errFormatUnavailable
		}
		if len(holders) > 0 {
			return nil, nil, errProtectedDisk
		}
	}
	return checkFormatMounts(disk, affected, mounts, guard)
}

func checkFormatSwap(data []byte, diskPath string, mounts []mount) error {
	_, entries, _ := strings.Cut(string(data), "\n")
	for _, line := range strings.Split(strings.TrimSpace(entries), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			return errFormatUnavailable
		}
		path := unescape(fields[0])
		switch fields[1] {
		case "partition":
			device := deviceMajorMinor(path)
			if device == "" {
				return errUnknownSwap
			}
			if physicalDevice(device).name == diskPath {
				return errProtectedDisk
			}
		case "file":
			if mountDevice(coveringMount(mounts, path)).name == diskPath {
				return errProtectedDisk
			}
		default:
			return errFormatUnavailable
		}
	}
	return nil
}

func checkFormatMounts(disk usbDisk, affected []usbBlock, mounts []mount, guard FormatProtection) ([]string, []string, error) {
	byDevice := make(map[string]usbBlock, len(affected))
	for _, block := range affected {
		if block.Reason != "" {
			return nil, nil, errors.New(block.Reason)
		}
		if (block.UUID != "" && containsFold(guard.BackupUUIDs, block.UUID)) || sysValue(block.sysfs, "ro") != "0" {
			return nil, nil, errProtectedDisk
		}
		// A multi-device Btrfs mount can report only its primary source.
		if block.Filesystem == "btrfs" && slices.ContainsFunc(mounts, func(m mount) bool {
			return m.filesystem == "btrfs" && mountBlock(m) != block.device
		}) {
			return nil, nil, errProtectedDisk
		}
		byDevice[block.device] = block
	}
	var uuids, stamps []string
	for _, m := range mounts {
		device := mountBlock(m)
		block, found := byDevice[device]
		if !found {
			if device == "" && mountDevice(m).name == disk.sysfs {
				return nil, nil, errBusyDisk
			}
			if device == disk.device && len(affected) == 1 && affected[0].device != disk.device {
				return nil, nil, errBusyDisk
			}
			continue
		}
		stamps = append(stamps, m.id+":"+m.path)
		if slices.Contains(guard.ManagedMounts, m.path) {
			continue
		}
		managed := isFormattedMount(m.path) && filepath.Base(m.path) == block.UUID
		if (!managed && filepath.Dir(m.path) != "/tmp/mnt") || (m.root != "/" && m.filesystem != "btrfs") ||
			block.UUID == "" || slices.Contains(uuids, block.UUID) {
			return nil, nil, errBusyDisk
		}
		for _, child := range mounts {
			if child.id != m.id && Contains(m.path, child.path) {
				return nil, nil, errBusyDisk
			}
		}
		if !managed {
			uuids = append(uuids, block.UUID)
		}
	}
	return uuids, stamps, nil
}

type preparedFormat struct {
	FormatPlan
	disk       usbDisk
	selected   usbBlock
	spec       formatSpec
	tools      map[string]string
	changeType string
}

func prepareFormat(ctx context.Context, target FormatTarget, guard FormatProtection) (preparedFormat, error) {
	formats, tools := formatTools()
	index := slices.IndexFunc(formats, func(format DiskFormat) bool { return target.Format == format.Name })
	if index < 0 {
		return preparedFormat{}, errors.New("Unsupported Time Machine filesystem")
	}
	if reason := formats[index].Reason; reason != "" {
		return preparedFormat{}, errors.New(reason)
	}
	if target.Partition == "" {
		if err := checkPartitionWipeSupport(ctx, tools["sfdisk"]); err != nil {
			return preparedFormat{}, err
		}
	}
	mounts, err := currentMounts()
	if err != nil {
		return preparedFormat{}, err
	}
	entware, err := entwareDevice(mounts, "/opt")
	if err != nil {
		return preparedFormat{}, err
	}
	disks, err := scanUSB(ctx, tools["blkid"])
	if err != nil {
		return preparedFormat{}, err
	}
	disk, selected, affected, err := findFormatTarget(disks, target)
	if err != nil {
		return preparedFormat{}, err
	}
	if disk.sysfs == entware.name {
		return preparedFormat{}, errProtectedDisk
	}
	uuids, mountStamps, err := checkFormatUse(disk, affected, mounts, guard)
	if err != nil {
		return preparedFormat{}, err
	}
	for _, block := range affected {
		if block.UUID == "" {
			continue
		}
		count := 0
		for _, candidate := range disks {
			for _, part := range append([]usbBlock{candidate.usbBlock}, candidate.partitions...) {
				if part.UUID == block.UUID {
					count++
				}
			}
		}
		if count != 1 {
			return preparedFormat{}, errors.New("USB volume UUID is ambiguous")
		}
	}
	plan := preparedFormat{disk: disk, selected: selected, spec: formatSpecs[index], tools: tools}
	plan.Disk = disk.USBDevice
	plan.MountedUUID = uuids
	fingerprint := []string{target.Format, disk.stamp, disk.signature}
	for _, block := range affected {
		fingerprint = append(fingerprint, block.Name, block.stamp, block.signature)
		for _, m := range mounts {
			if isFormattedMount(m.path) && filepath.Base(m.path) == block.UUID && mountBlock(m) == block.device {
				plan.managed = append(plan.managed, formattedMount{result: block.formattedResult(), id: m.id})
			}
		}
		if block.number != "" || len(disk.partitions) == 0 {
			plan.Devices = append(plan.Devices, block.USBDevice)
		}
	}
	if target.Partition != "" {
		file, err := disk.open(syscall.O_RDONLY)
		if err != nil {
			return preparedFormat{}, err
		}
		table, err := partitionTable(ctx, tools["sfdisk"], file, disk.Name, disk.logicalSectorSize())
		file.Close()
		if err != nil {
			return preparedFormat{}, err
		}
		fingerprint = append(fingerprint, table.raw)
		plan.changeType, err = partitionType(table, selected, plan.spec)
		if err != nil {
			return preparedFormat{}, err
		}
	}
	slices.Sort(mountStamps)
	plan.identity = strings.Join(fingerprint, "\x00")
	plan.confirmed = strings.Join(mountStamps, "\x00")
	return plan, nil
}

type diskTable struct {
	Label      string
	SectorSize uint64
	FirstLBA   uint64
	LastLBA    uint64
	Partitions []struct {
		Node  string
		Type  string
		Start uint64
		Size  uint64
	}
	raw string
}

func (b usbBlock) logicalSectorSize() uint64 {
	size, _ := strconv.ParseUint(sysValue(filepath.Join(b.sysfs, "queue"), "logical_block_size"), 10, 64)
	return size
}

func partitionTable(ctx context.Context, sfdisk string, file *os.File, diskName string, logicalSectorSize uint64) (diskTable, error) {
	out, err := blockCommand(ctx, sfdisk, file, "", "--json", blockArgument)
	var result struct{ PartitionTable diskTable }
	if err != nil || json.Unmarshal(out, &result) != nil {
		return diskTable{}, errors.New("Cannot verify the USB partition table")
	}
	table := result.PartitionTable
	if table.SectorSize == 0 {
		table.SectorSize = logicalSectorSize
	}
	table.raw = string(out)
	// sfdisk may include the inherited descriptor's process-specific path.
	table.raw = strings.ReplaceAll(table.raw, "/proc/self/fd/3", "/dev/"+diskName)
	return table, nil
}

func checkPartitionWipeSupport(ctx context.Context, sfdisk string) error {
	cmd := exec.CommandContext(ctx, sfdisk, "--help")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil || !slices.Contains(strings.Fields(string(out)), "--wipe-partitions") {
		return errors.New("Whole disk formatting requires sfdisk with --wipe-partitions support")
	}
	return nil
}

func (plan preparedFormat) writeWholeDiskGPT(ctx context.Context, file *os.File) (diskTable, error) {
	if err := plan.run(ctx, "sfdisk", file, "label: gpt\n\ntype="+plan.spec.gpt+"\n",
		"--no-reread", "--no-tell-kernel", "--wipe", "always", "--wipe-partitions", "always", blockArgument); err != nil {
		return diskTable{}, err
	}
	if err := file.Sync(); err != nil {
		return diskTable{}, err
	}
	return verifyWholeDiskGPT(ctx, plan.tools, file, plan.disk.Name, plan.disk.Size, plan.disk.logicalSectorSize(), plan.spec)
}

func verifyWholeDiskGPT(ctx context.Context, tools map[string]string, file *os.File, diskName string, diskSize, sectorSize uint64, spec formatSpec) (diskTable, error) {
	badTable := errors.New("Cannot verify the USB partition table")
	table, err := partitionTable(ctx, tools["sfdisk"], file, diskName, sectorSize)
	if err != nil {
		return diskTable{}, err
	}
	if table.Label != "gpt" || len(table.Partitions) != 1 || sectorSize == 0 || sectorSize%512 != 0 ||
		table.SectorSize != sectorSize || diskSize%sectorSize != 0 || table.FirstLBA < 2 ||
		table.LastLBA >= diskSize/sectorSize || table.FirstLBA > table.LastLBA {
		return diskTable{}, badTable
	}
	part := table.Partitions[0]
	if !strings.EqualFold(part.Type, spec.gpt) || part.Size == 0 ||
		part.Start < table.FirstLBA || part.Start > table.LastLBA || part.Size-1 > table.LastLBA-part.Start {
		return diskTable{}, badTable
	}
	// Probe the new range on the still-claimed disk before Keenetic can mount it.
	signature, err := probeBlock(ctx, tools["blkid"], file,
		"--offset", strconv.FormatUint(part.Start*sectorSize, 10),
		"--size", strconv.FormatUint(part.Size*sectorSize, 10))
	if err != nil {
		return diskTable{}, err
	}
	if signature != "" {
		return diskTable{}, errors.New("Old signatures remain on the new USB partition")
	}
	return table, nil
}

func partitionType(table diskTable, part usbBlock, spec formatSpec) (string, error) {
	var wanted string
	switch table.Label {
	case "gpt":
		wanted = spec.gpt
	case "dos":
		wanted = spec.mbr
	default:
		return "", errors.New("Only GPT and MBR partitions can be formatted individually")
	}
	n, err := strconv.Atoi(part.number)
	if err != nil || n <= 0 {
		return "", errFormatTarget
	}
	for _, entry := range table.Partitions {
		// libfdisk uses the original block name when available. On older
		// builds it composes the partition node from the inherited fd path.
		if filepath.Base(entry.Node) != part.Name &&
			entry.Node != fmt.Sprintf("/proc/self/fd/3p%d", n) {
			continue
		}
		if table.Label == "dos" && containsFold([]string{"5", "f", "85"}, strings.TrimPrefix(entry.Type, "0x")) {
			return "", errors.New("An extended MBR partition cannot be formatted individually")
		}
		sectorRatio := table.SectorSize / 512
		if sectorRatio == 0 || table.SectorSize%512 != 0 ||
			part.start%sectorRatio != 0 || part.start/sectorRatio != entry.Start ||
			part.Size%table.SectorSize != 0 || part.Size/table.SectorSize != entry.Size {
			return "", errors.New("The kernel and disk report different partition boundaries")
		}
		if strings.EqualFold(strings.TrimPrefix(entry.Type, "0x"), wanted) {
			return "", nil
		}
		return wanted, nil
	}
	return "", errFormatTarget
}

func (USBFormatter) Prepare(ctx context.Context, target FormatTarget, guard FormatProtection) (FormatPlan, error) {
	plan, err := prepareFormat(ctx, target, guard)
	return plan.FormatPlan, err
}

func (USBFormatter) Format(ctx context.Context, target FormatTarget, guard FormatProtection,
	confirmed FormatPlan, progress FormatProgress) (FormatResult, error) {
	result := FormatResult{Stage: "checking"}
	advance := func(stage string, writing bool) {
		result.Stage = stage
		progress(stage, writing)
	}
	advance("checking", false)
	plan, err := prepareFormat(ctx, target, guard)
	if err != nil {
		return result, err
	}
	if !confirmed.SameTarget(plan.FormatPlan) {
		return result, errFormatTarget
	}
	if plan.confirmed != "" {
		return result, errBusyDisk
	}
	file, err := plan.selected.open(syscall.O_RDWR | syscall.O_EXCL)
	if err != nil {
		return result, err
	}
	defer func() {
		if file != nil {
			_ = file.Close()
		}
	}()
	formatted := plan.selected
	if target.Partition == "" {
		parent, err := plan.disk.open(syscall.O_RDONLY)
		if err != nil {
			return result, err
		}
		defer parent.Close()
		advance("partitioning", true)
		table, err := plan.writeWholeDiskGPT(ctx, file)
		if err != nil {
			return result, err
		}
		file.Close()
		// The kernel must claim the device itself to reread the table.
		if err := plan.run(ctx, "blockdev", parent, "", "--rereadpt", blockArgument); err != nil {
			return result, err
		}
		part, err := waitForNewPartition(ctx, plan.disk, table, plan.spec)
		if err != nil {
			return result, err
		}
		file, err = part.open(syscall.O_RDWR | syscall.O_EXCL)
		if err != nil {
			return result, err
		}
		formatted = part
	} else if plan.changeType != "" {
		parent, err := plan.disk.open(syscall.O_RDWR)
		if err != nil {
			return result, err
		}
		defer parent.Close()
		advance("partitioning", true)
		if err := plan.run(ctx, "sfdisk", parent, "", "--no-reread", "--no-tell-kernel",
			"--part-type", blockArgument, plan.selected.number, plan.changeType); err != nil {
			return result, err
		}
	}
	advance("formatting", true)
	// wipefs would try to take a second exclusive claim without --force.
	// The selected partition is already held exclusively by this process.
	if err := plan.run(ctx, "wipefs", file, "", "--all", "--force", blockArgument); err != nil {
		return result, err
	}
	if plan.spec.name == "ext4" {
		// mke2fs takes its own exclusive claim. Keep the verified device
		// pinned while transferring the claim to mke2fs after the wipe.
		pinned, err := formatted.open(syscall.O_RDWR)
		if err != nil {
			return result, err
		}
		file.Close()
		file = pinned
	}
	if err := plan.run(ctx, plan.spec.tool, file, "", append(slices.Clone(plan.spec.args), blockArgument)...); err != nil {
		return result, err
	}
	if err := file.Sync(); err != nil {
		return result, err
	}
	advance("identifying", true)
	signature, err := probeBlock(ctx, plan.tools["blkid"], file)
	if err != nil {
		return result, err
	}
	if !slices.Contains(strings.Split(signature, "\n"), "TYPE="+target.Format) {
		return result, errors.New("Cannot verify the new filesystem")
	}
	for _, line := range strings.Split(signature, "\n") {
		if uuid, ok := strings.CutPrefix(line, "UUID="); ok && uuid != "" {
			formatted.UUID, formatted.Filesystem = strings.ToLower(uuid), target.Format
			result = formatted.formattedResult()
			result.Stage = "identifying"
			return result, nil
		}
	}
	return result, errors.New("The formatted USB volume has no UUID")
}

func (r FormatResult) Matches(volume Volume) bool {
	if r.UUID == "" || volume.ReadOnly || !strings.EqualFold(r.UUID, volume.UUID) || mountBlock(volume.mount) != r.device {
		return false
	}
	block := usbBlock{USBDevice: r.partition, sysfs: r.sysfs, device: r.device, stamp: r.stamp}
	file, err := block.open(syscall.O_RDONLY)
	if err != nil {
		return false
	}
	return file.Close() == nil
}

// NotifyMountManager requests fresh discovery for the one partition whose
// filesystem signature changed, including when its partition table did not.
func (r FormatResult) NotifyMountManager() error {
	if r.UUID == "" {
		return errFormatTarget
	}
	block := usbBlock{USBDevice: r.partition, sysfs: r.sysfs, device: r.device, stamp: r.stamp}
	dir, err := os.Open(r.sysfs)
	if err != nil {
		return err
	}
	defer dir.Close()
	file, err := block.open(syscall.O_RDONLY)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := dir.Stat()
	current, currentErr := os.Stat(r.sysfs)
	if err != nil || currentErr != nil || !os.SameFile(info, current) {
		return errFormatTarget
	}
	fd, err := syscall.Openat(int(dir.Fd()), "uevent", syscall.O_WRONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer syscall.Close(fd)
	_, err = syscall.Write(fd, []byte("change\n"))
	return err
}

func (plan preparedFormat) run(ctx context.Context, tool string, file *os.File, input string, args ...string) error {
	out, err := blockCommand(ctx, plan.tools[tool], file, input, args...)
	if err != nil {
		message := strings.TrimSpace(string(out))
		if len(message) > 1024 {
			message = message[:1024]
		}
		return fmt.Errorf("%s: %w %s", tool, err, message)
	}
	return nil
}

func waitForNewPartition(ctx context.Context, disk usbDisk, table diskTable, spec formatSpec) (usbBlock, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		probe, err := disk.open(syscall.O_RDONLY)
		if err != nil {
			return usbBlock{}, err
		}
		probe.Close()
		children, err := os.ReadDir(disk.sysfs)
		if err != nil {
			return usbBlock{}, err
		}
		var partitions []string
		for _, child := range children {
			path := filepath.Join(disk.sysfs, child.Name())
			if sysValue(path, "partition") != "" {
				partitions = append(partitions, path)
			}
		}
		if len(partitions) == 1 && sysValue(partitions[0], "partition") == "1" {
			part := loadUSBBlock(ctx, partitions[0], "")
			change, err := partitionType(table, part, spec)
			if err == nil && change == "" && part.Reason == "" && sysValue(part.sysfs, "ro") == "0" {
				return part, nil
			}
		}
		select {
		case <-ctx.Done():
			return usbBlock{}, errors.New("The new USB partition did not appear")
		case <-ticker.C:
		}
	}
}
