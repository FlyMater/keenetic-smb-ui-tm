<div align="center">

<img src="assets/banner.svg?v=3" alt="Keenetic SMB UI-TM" width="100%"/>

<br/>

**English** · [Русский](README.ru.md)

[Overview](#why) · [Features](#features) · [Install](#install) · [Web UI](#web-ui) · [Disks](#aggregated-disks) · [Proxmox example](#wiring-several-proxmox-hosts-worked-example) · [Folder ACL](#folder-permissions) · [Users](#users) · [Time Machine](#time-machine) · [Updates](#updates) · [Configuration](#configuration) · [Releases](https://github.com/FlyMater/keenetic-smb-ui-tm/releases) · [Issues](https://github.com/FlyMater/keenetic-smb-ui-tm/issues)

[![release](https://img.shields.io/github/v/release/FlyMater/keenetic-smb-ui-tm?style=flat-square&label=release&color=4ea1ff)](https://github.com/FlyMater/keenetic-smb-ui-tm/releases)
[![license](https://img.shields.io/badge/license-AGPL--3.0-3ddc97?style=flat-square)](LICENSE)
[![go](https://img.shields.io/badge/go-1.23%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![platform](https://img.shields.io/badge/platform-Keenetic%20%2F%20Entware-7b5cff?style=flat-square)](https://entware.net)
[![arch](https://img.shields.io/badge/arch-aarch64%20%7C%20armv7%20%7C%20mips%20%7C%20mipsle%20%7C%20x86-ffb454?style=flat-square)](#supported-platforms)
[![opkg](https://img.shields.io/badge/package-.ipk-ff6b6b?style=flat-square)](#install)

</div>

The project is maintained in [FlyMater/keenetic-smb-ui-tm](https://github.com/FlyMater/keenetic-smb-ui-tm).

## Why

The app runs a separate Entware Samba instance on a spare IPv4 address on your
LAN. It has its own `smb.conf`, Samba account database, and runtime directories.
Keenetic's built-in SMB can serve its own address alongside it.

Open the panel at `http://<router-ip>:8099`. SMB clients use the dedicated
address in **SMB server**. The initial settings are `192.168.160.2` on `br0`,
with the aggregate share at `\\192.168.160.2\all`.

## Features

- Separate Samba instance on a dedicated `/32` IPv4 address on the selected LAN interface.
- An aggregate share for remote SMB shares and selected USB volumes, with
  optional subpaths and read-only mounts for remotes.
- Multiple Time Machine destinations with individual share names, SMB accounts,
  size limits, and Bonjour announcements.
- SMB accounts, NDMS user import, and folder permissions.
- Russian and English web UI, live statistics, Samba logs, and GitHub release updates.

## Install

Connect over SSH as root on a router with Entware installed. Check the architecture
with `opkg print-architecture` and select its `.ipk` from
[GitHub Releases](https://github.com/FlyMater/keenetic-smb-ui-tm/releases).
The example uses the ARM64 package for 1.9.1. Substitute the version and
architecture suffix from your chosen filename.

```sh
opkg update
opkg install samba4-server samba4-client samba4-utils blkid curl
VERSION=1.9.1
ARCH=aarch64-3.10
PACKAGE="keenetic-smb-ui_${VERSION}_${ARCH}.ipk"
curl -fL -o "$PACKAGE" "https://github.com/FlyMater/keenetic-smb-ui-tm/releases/download/v${VERSION}/${PACKAGE}" &&
  opkg install "./$PACKAGE" &&
  /opt/etc/init.d/S99keenetic-smb-ui status
```

If `/opt/etc/opkg.conf` contains a project feed entry, keep it enabled only if
the URL provides `Packages.gz` and the packages listed in the index. Local
`.ipk` installation uses the standard Entware repositories for dependencies.

1. Open `http://<router-ip>:8099` and sign in with `admin` / `1235467890`.
2. Set separate panel and SMB passwords in **Settings** and **Users**.
3. Open **SMB server → Advanced settings**, set a spare IPv4 address on your
   LAN and select the corresponding interface. Click **Save and apply**.
4. Connect to `\\<smb-ip>\all` with your SMB account.

<details>
<summary><b>Build from source</b></summary>

```sh
make test
make ipk VERSION=1.9.1
make ipk ARCH=arm64 VERSION=1.9.1
```

Go 1.23+ is required. The Makefile builds static Linux binaries with
`CGO_ENABLED=0` and produces Entware packages in `dist/*.ipk`.

</details>

## Web UI

The panel serves its embedded UI assets over the local network.

| Section | What it does |
|---|---|
| **Overview** | SMB status and share path, sessions, traffic, disk usage, temperature and SMART health, router uptime, memory, load averages, and load/traffic charts |
| **SMB server** | IP, bridge, workgroup, server name, share name/path, ports, protocols, guest, read-only, `force user`, extra `smb.conf` lines, start/stop/restart, config preview, USB disk selection and Time Machine targets |
| **Disks** | add or edit remote shares, enable them, set read-only mode, and check mount status |
| **Users** | SMB accounts, per-user password and read-only, one-click import from NDMS |
| **Folder access** | «Files and folders» dialog: folder tree with sizes, create folder, per-user read/write/deny with inheritance |
| **Logs** | tail of the managed `samba.log` |
| **Settings** | panel credentials, listen address, read-only mode, stats sampling, updates |

- **Deep links**: every section has its own hash (`#overview`, `#smb`, `#shares`,
  `#users`, `#acl`, `#logs`, `#settings`), so a refresh keeps you where you
  were and links can be shared. Existing `#stats` links open Overview.
- **Auto-refresh switch**: turn the 5-second polling on or off; the choice is stored in
  the browser.
- **SMART**: the package installs `smartmontools` and its USB adapter database
  to read local disk temperature and health. A dash marks unavailable readings
  and network shares. In **SMB server → USB disks**, click **Check** on a physical
  disk to read its SMART data before mounting it. A manual check may wake the disk.
- **Languages**: the UI ships Russian and English. Dictionaries are plain JSON files
  in `/opt/etc/keenetic-smb-ui/locales/` (`ru.json`, `en.json`); drop your own
  `xx.json` with a `_label` key and it appears in the switcher. Missing keys fall back
  to Russian, and new keys from updates are merged without overwriting your edits.
- **Links & support**: the Settings page links to the GitHub repo, releases, the
  Keenetic forum topic and GitHub Issues for bug reports.
- **Hover hints**: column headers and the `?` next to **RO** explain what each field
  does (RO = read-only mount: browse and copy yes, write no).

Saving panel settings writes the web and statistics configuration. To change
the listening address, restart the panel service with
`/opt/etc/init.d/S99keenetic-smb-ui restart`.

## Screenshots

The web panel is shown in Russian with demo data.

| Overview | Disks |
|---|---|
| <img src="docs/screenshots/02-overview.png" width="440" alt="Overview with SMB sessions, statistics, and SMART status"> | <img src="docs/screenshots/04-disks.png" width="440" alt="Remote disks and their mount status"> |

| SMB server | Folder permissions |
|---|---|
| <img src="docs/screenshots/03-smb-server.png" width="440" alt="SMB server settings and USB disk table"> | <img src="docs/screenshots/06-files-and-folders.png" width="440" alt="Folder tree and per-user permissions"> |

| Users | Time Machine |
|---|---|
| <img src="docs/screenshots/05-users.png" width="440" alt="SMB users and read-only access settings"> | <img src="docs/screenshots/07-time-machine.png" width="440" alt="Time Machine backup folder, user, and quota settings"> |

| Settings (links, language, auto-refresh) | Login |
|---|---|
| <img src="docs/screenshots/08-settings.png" width="440" alt="Settings"> | <img src="docs/screenshots/01-login.png" width="440" alt="Login"> |

## Aggregated disks

For a remote share, open **Disks → Add disk**. Enter the host, share, optional
subpath and remote SMB credentials. Set the folder name, select **On**, set
**RO** as needed, then click **Save list** and **Apply**. The router mounts
remote shares over CIFS with SMB 2.1 by default and retries missing mounts
every 30 seconds.

For a local volume, open **SMB server → USB disks**, select **Publish over SMB**,
and click **Apply disk selection**. The volume appears under
`\\<smb-ip>\all` as a `local-…` folder. The physical disk hosting Entware is
excluded. A volume needs a unique, readable filesystem UUID.

### Wiring several Proxmox hosts (worked example)

See the [Proxmox disk guide](docs/proxmox-disks.md) for the example inventory,
remote Samba configuration, and CIFS troubleshooting.

## Folder permissions

In **Folder access**, select a folder and give enabled SMB users read, read
and write, or denied access. Inherited rules apply to child folders until a
closer rule overrides them. Click **Save** to write the rules and restart Samba.

Each enabled folder with permitted users gets its own SMB share, for example
`\\<smb-ip>\folder-disk-c`. Samba applies `valid users` and `write list` to
that share. Access through `all` follows the aggregate share's own permissions.
If a folder must be hidden from a user, verify their access through both
the folder share and `all`.

## Users

In **Users**, add an account manually or click **Import from router** if the
NDMS command `ndmc -c "show user"` is available. Set an SMB password, enable the
account, set read-only access as needed, and click **Save**. Import brings over
usernames. SMB passwords are stored in the Samba account database via `smbpasswd`.

## Time Machine

Time Machine requires a dedicated Samba IPv4 address, TCP port 445, and
a writable USB volume. Each volume can have its own Time Machine share.

1. In **SMB server → USB disks**, select **Publish over SMB** and enable
   **Time Machine** on the volume's row.
2. Set a unique share name, choose an enabled SMB user with write access, and
   keep **Allow writing** selected. A blank folder uses the volume root.
   To create a directory, enter its path and select **Create the folder when applying**.
3. Set a limit in GiB or enter `0` for no limit. Samba estimates the
   `sparsebundle` size, and other files on the volume also consume free space.
4. Click **Check connection**, then **Apply disk selection**. Select the share
   in macOS Time Machine. If Bonjour discovery is unavailable, use
   Finder → **Go → Connect to Server** and enter the SMB address shown in
   **Diagnostics**. Use the selected SMB account's password. The panel uses
   Avahi for announcements and falls back to direct mDNS if the system D-Bus
   is unavailable.

**Migrate existing share** appears for a recognized manual Time Machine
configuration. Review the address, account and directory. If ownership needs
to change, select the existing `sparsebundle` and confirm before applying.

Disk choices are saved by filesystem UUID. When a volume disconnects, its shares
are withdrawn until it returns. Turning off **Publish over SMB** for a published
volume also disables its Time Machine share. Upgrades preserve the previous
Time Machine profile. Access to backup files through `all` follows the
aggregate share's permissions.

### USB disk for Time Machine

In **SMB server → USB disks**, partitions appear under their physical disk. Select the
**Time Machine** checkbox beside a partition to use it as-is or format that
partition. Select the physical disk to use its sole available volume or create
one GPT partition across the disk. A disk with multiple partitions, including
EFI and unmounted partitions, requires formatting when selected as a whole.
Click **Apply disk selection**. The formatting confirmation lists the volumes
to erase and their SMB publications.

Formatting requires `blkid`, `sfdisk`, `wipefs` and `blockdev` from Entware,
the Keenetic `ndmc` command, and the formatter for the selected filesystem.
Install `e2fsprogs` for ext4, `mkhfs` for HFS+, or `ntfs-3g-utils` for NTFS.
The router needs support for the selected filesystem.

For USB recovery on a Mac, open the `.sparsebundle` in Finder on an HFS+ or
readable NTFS volume, then select its backup history in Migration Assistant.
Windows can copy the bundle files from an NTFS volume. If Keenetic does not mount
the new volume automatically, reconnect the disk, refresh the list, and
select **Use without formatting**.

## Updates

Open **Settings → Check for updates → Install**. The panel compares the running
version with the latest FlyMater release and uses the installed architecture
from `opkg status keenetic-smb-ui` to select the `.ipk`. It falls back to
`uname -m` if the architecture is unavailable. The panel downloads the file over
HTTPS, checks its size and any SHA-256 digest supplied by the release, then runs
`opkg install` in the background. Package scripts stop and start the service
while preserving its configuration. See `/opt/var/keenetic-smb-ui/log/app.log`
for installation output. [FlyMater releases](https://github.com/FlyMater/keenetic-smb-ui-tm/releases)

### Manual upgrade and rollback

If the panel cannot find or install a matching package, download the `.ipk`
for your architecture. Keep the new package and the previous working package
in a persistent local directory outside the SMB shares. Run these commands
from that directory over SSH as root.

```sh
# Use the filename of the downloaded package.
NEW_PACKAGE=keenetic-smb-ui_1.9.1_aarch64-3.10.ipk
umask 077
/opt/etc/init.d/S99keenetic-smb-ui stop &&
  tar -czf keenetic-smb-ui-before-update.tar.gz -C /opt \
    etc/keenetic-smb-ui etc/samba/private &&
  opkg install "./$NEW_PACKAGE"
```

The archive contains the configuration and Samba account database. After the
upgrade, open the panel and check the version, login and existing shares.
To roll back, restore the archive and install the previous package.

```sh
# Use the filename of the previous working package.
OLD_PACKAGE=keenetic-smb-ui_1.9.0_aarch64-3.10.ipk
/opt/etc/init.d/S99keenetic-smb-ui stop &&
  tar -xzf keenetic-smb-ui-before-update.tar.gz -C /opt &&
  opkg --force-downgrade install "./$OLD_PACKAGE"
/opt/etc/init.d/S99keenetic-smb-ui status
```

See [the release process](CONTRIBUTING.md#release-process) for publishing packages.

## Configuration

The main file is `/opt/etc/keenetic-smb-ui/config.json` with permissions `0600`.
On first install the package creates it from
[`config.default.json`](packaging/config.default.json).

| Key | Purpose |
|---|---|
| `web`, `stats` | Panel address, account and mode, sampling interval and statistics history length. |
| `smb` | Samba address and interface, aggregate share and users. `force_user` enables writes as root. |
| `remotes`, `folders` | Remote CIFS mounts and folder permissions. |
| `local_disks` | USB volume choices by UUID, SMB publication and each volume's Time Machine profile. |
| `paths` | Samba runtime paths. |

In **SMB server**, click **Save and apply** to write and apply the Samba
settings. Disable all Time Machine destinations before changing the IP,
interface, or ports. The panel displays the aggregate share path from
`config.json`. If you edit that file directly, restart the service with
`/opt/etc/init.d/S99keenetic-smb-ui restart`. The panel generates
`/opt/etc/keenetic-smb-ui/smb.conf` from the saved settings.

## Supported platforms

The build produces packages for the architectures below. Check the selected
release for available downloads. Router operation has been verified on ARM64.

| Entware package suffix | GOARCH |
|---|---|
| `aarch64-3.10` | `arm64` |
| `armv7-3.2` | `arm` |
| `mipsel-3.4` | `mipsle` |
| `mips-3.4` | `mips` |
| `mips64el-3.4` | `mips64le` |
| `x64-3.2` | `amd64` |
| `x86-2.6` | `386` |

## Security notes

- Panel: HTTP basic credentials plus an `HttpOnly` session cookie, optional read-only
  mode. Put it behind the router's own access rules if it is exposed.
- SMB: generated `smb.conf` uses `map to guest = never`, explicit `valid users` and
  the ports you choose; the share is exported only on the configured IP.
- `config.json` (mode `0600`) and its backups contain passwords. Samba keeps its
  account database in `/opt/etc/samba/private`.
- The app runs `smbd` as root because it must read and write the aggregated mounts —
  treat the panel as an administrative surface.

## Contributing

Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) and
[SECURITY.md](SECURITY.md) for vulnerability reports. The router-facing scripts used
for manual QA live in [`scripts/`](scripts) (`qa-final.sh`, `qa-selfupdate.sh`,
`install-release.sh`).

[Router validation checklist (Russian)](docs/PLAN.md)

## License & attribution

**AGPL-3.0-or-later** — see [LICENSE](LICENSE) and [NOTICE](NOTICE).

If you copy, fork, modify, distribute or run this project as a network service, you
must keep visible attribution:

```
Based on keenetic-smb-ui by tommilevs
https://github.com/tommilevs/keenetic-smb-ui
```

---

<div align="center">
<sub>Built for Keenetic routers running Entware. Not affiliated with Keenetic Ltd.</sub>
</div>
