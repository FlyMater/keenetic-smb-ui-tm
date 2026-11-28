<div align="center">

<img src="assets/banner.svg?v=2" alt="Keenetic SMB UI" width="100%"/>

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

Keenetic's built-in SMB server owns `192.168.1.1:445`. It cannot serve aggregated
storage, cannot be moved to another IP, and cannot export Proxmox disks. This project
adds a **second, independent SMB server** that co-exists with the native one:

```
native NDMS SMB   192.168.1.1:445   (untouched)
keenetic-smb-ui   10.30.0.2:445   (this app, Samba 4.24 from Entware)
```

Both run at the same time. The app manages its own `smbd`, its own `smb.conf`, its own
pid/state/private directories — the router's SMB keeps working exactly as before.

## Features

- **Private Samba instance** managed by the app: separate config, pid, state and
  passdb, so nothing collides with the NDMS server.
- **Dedicated IP and interface**: bind SMB to any address on any bridge
  (example: `10.30.0.2` on `br0`); the app assigns the `/32` alias itself. Address and
  interface are changed in **SMB server** settings.
- **Aggregated share**: mount any number of remote SMB shares (Proxmox disks) and
  selected local router USB disks into one tree exported as `\\IP\all`.
- **Per-disk switches**: add, edit, enable/disable and mark each remote read-only
  straight from the web UI.
- **Router users**: import accounts from NDMS (`ndmc -c "show user"`) and enable them
  for SMB with per-user passwords and read-only flags.
- **«Files and folders» dialog**: browse the real share tree, create folders and set
  per-user permissions with Keenetic-style inheritance.
- **Web panel** (Russian UI, dark theme): dashboard, SMB settings, disks, users,
  files and folders, live statistics with charts, Samba log, updates.
- **Statistics**: load average, memory, network throughput, SMB sessions, disk usage
  and history for charts, sampled from `/proc` and `smbstatus`.
- **Self-healing mounts**: a background loop retries missing disks every 30 s and
  mounts them as soon as the host answers; a broken remote is reported in the status
  column and never stops Samba or the other disks.
- **Self-update**: the panel checks GitHub Releases, downloads the matching `.ipk`,
  installs it with `opkg` and restarts the service.
- **One static binary**, no cgo, no runtime dependencies besides Samba and libc.

## Architecture

```
              ┌──────────────────────── router (Entware) ──────────────────────────┐
              │                                                                    │
10.30.0.2 │  keenetic-smb-ui (Go, static)                                      │
     :445     │    ├── smbd ────────────────► /opt/var/keenetic-smb-ui/share       │
 ─────────────┼──► │                                                               │
              │    ├── mounts:  //10.20.0.11/hddshare24tb-a (cifs, SMB 2.1)   │
              │    │            //10.20.0.12/hdd24tb-b       (ro)             │
              │    │            //10.20.0.13/hddshare5tb-c   (rw)             │
              │    │                                                               │
     :8099    │    └── web UI (embedded assets, cookie auth, JSON API)              │
 ◄────────────┼──                                                                   │
              │                                                                    │
192.168.1.1   │  native NDMS SMB (445) — untouched                                 │
              └────────────────────────────────────────────────────────────────────┘
```

No extra kernel modules: the app loads the stock `cifs.ko` on demand and mounts with
SMB 2.1, the newest dialect Keenetic's 4.9 kernel supports.

## Install

Open [GitHub Releases](https://github.com/FlyMater/keenetic-smb-ui-tm/releases/latest) and choose the `.ipk`
matching your Entware architecture (`opkg print-architecture`). The example
uses ARM64. Set `VERSION` to the version you selected, without the `v` prefix.

```sh
opkg update
opkg install samba4-server samba4-client blkid

VERSION=1.8.3
PACKAGE=keenetic-smb-ui_${VERSION}_aarch64-3.10.ipk
curl -fsSLO "https://github.com/FlyMater/keenetic-smb-ui-tm/releases/download/v${VERSION}/$PACKAGE" &&
  opkg install "./$PACKAGE"

/opt/etc/init.d/S99keenetic-smb-ui status
```

If you previously added a `keenetic-smb-ui` feed, remove its entry from
`/opt/etc/opkg.conf`. You can add the entry below when the latest release
provides `Packages.gz` and the corresponding `.ipk` files.

```text
src/gz keenetic-smb-ui https://github.com/FlyMater/keenetic-smb-ui-tm/releases/latest/download
```

<details>
<summary><b>Build from source</b></summary>

```sh
make tidy vet test build   # dist/keenetic-smb-ui_linux_<arch>
make ipk                   # dist/*.ipk for all Entware architectures
```

Requirements: Go 1.23+, `CGO_ENABLED=0`. Packaging uses `tar` and `gzip` only —
Entware expects the legacy ipkg layout, not a Debian `ar` archive.

</details>

## Web UI

Open `http://<router-ip>:8099` and sign in with `admin` / `1235467890`
(change it in **Settings**). All assets are embedded in the binary — no CDN, no
internet access required.

| Section | What it does |
|---|---|
| **Overview** | server state, share path, sessions, traffic, load/traffic charts, disk usage |
| **SMB server** | IP, bridge, workgroup, server name, share name/path, ports, protocols, guest, read-only, `force user`, extra `smb.conf` lines, start/stop/restart, config preview, USB disk selection and Time Machine targets |
| **Disks** | remote shares CRUD, enable/disable, read-only flag, live mount status |
| **Users** | SMB accounts, per-user password and read-only, one-click import from NDMS |
| **Folder access** | «Files and folders» dialog: folder tree with sizes, create folder, per-user read/write/deny with inheritance |
| **Statistics** | uptime, load, memory, network, SMB sessions, history chart |
| **Logs** | tail of the managed `samba.log` |
| **Settings** | panel credentials, listen address, read-only mode, stats sampling, updates |

UI details worth knowing:

- **Deep links**: every section has its own hash (`#overview`, `#smb`, `#shares`,
  `#users`, `#acl`, `#stats`, `#logs`, `#settings`), so a refresh keeps you where you
  were and links can be shared.
- **Contextual toolbar**: «Обновить» appears only on pages with live data, «Применить»
  only where settings are written to `smb.conf`.
- **Auto-refresh switch**: turn the 5-second polling on or off; the choice is stored in
  the browser.
- **Languages**: the UI ships Russian and English. Dictionaries are plain JSON files
  in `/opt/etc/keenetic-smb-ui/locales/` (`ru.json`, `en.json`); drop your own
  `xx.json` with a `_label` key and it appears in the switcher. Missing keys fall back
  to Russian, and new keys from updates are merged without overwriting your edits.
- **Links & support**: the Settings page links to the GitHub repo, releases, the
  Keenetic forum topic and GitHub Issues for bug reports.
- **Hover hints**: column headers and the `?` next to **RO** explain what each field
  does (RO = read-only mount: browse and copy yes, write no).

## Screenshots

All shots are from a live Keenetic Ultra (aarch64, Entware) running the panel on
`192.168.165.1:8099`.

| Overview | Disks |
|---|---|
| <img src="docs/screenshots/02-overview.png" width="440" alt="Overview"> | <img src="docs/screenshots/04-disks.png" width="440" alt="Disks"> |

| SMB server | Files and folders |
|---|---|
| <img src="docs/screenshots/03-smb-server.png" width="440" alt="SMB server settings"> | <img src="docs/screenshots/06-files-and-folders.png" width="440" alt="Files and folders"> |

| Users | Statistics |
|---|---|
| <img src="docs/screenshots/05-users.png" width="440" alt="Users"> | <img src="docs/screenshots/07-statistics.png" width="440" alt="Statistics"> |

| Settings (links, language, auto-refresh) | Login |
|---|---|
| <img src="docs/screenshots/08-settings.png" width="440" alt="Settings"> | <img src="docs/screenshots/01-login.png" width="440" alt="Login"> |

## Aggregated disks

Any SMB share reachable from the router can be mounted into the exported tree:

| Field | Example |
|---|---|
| name | `hddshare24tb-a` |
| host | `10.20.0.11` |
| share | `hddshare24tb-a` |
| subpath (optional) | `proxmox` |
| user / password | `admin` / `****` |
| read only | off / on |

The mount appears as `\\<smb-ip>\all\hddshare24tb-a`. In **SMB server**, select the
USB volumes to publish under the aggregate share as `local-…` directories.

`subpath` mounts only a folder inside the share — the same idea as Proxmox's
**Subdirectory** field for SMB/CIFS storage. Use it to publish, for example, only
`proxmox` (VM images, ISOs, dumps) or only `storage/llama/models` instead of the whole
disk.

**Read-only for foreign shares.** Proxmox hosts often expose disks where a plain
Samba user cannot write; mark those rows read-only and the app mounts them `ro`, so
clients get a predictable answer instead of a broken write.

The remote must speak SMB2.1 or lower (Keenetic's kernel CIFS client) and the
credentials must be valid SMB accounts on the remote side.

### Wiring several Proxmox hosts (worked example)

The setup this project was built for aggregates three disks from three different
Proxmox machines. Addresses below are placeholders — substitute your own:

| Role | Host | Share | Account | Mode |
|---|---|---|---|---|
| 24 TB HDD on host A | `10.20.0.11` | `hddshare24tb-a` | `svc-smb` | read-only |
| 24 TB USB disk on host B | `10.20.0.12` | `hdd24tb-b` | `svc-smb` | read-only |
| 5 TB HDD on host C | `10.20.0.13` | `hddshare5tb-c` | `svc-smb` | read-write |

Result on the router (`10.30.0.2` is the app's dedicated SMB address):

```
\\10.30.0.2\all
├── hddshare24tb-a   → //10.20.0.11/hddshare24tb-a
├── hdd24tb-b        → //10.20.0.12/hdd24tb-b
├── hddshare5tb-c    → //10.20.0.13/hddshare5tb-c
└── local-<uuid>     → selected router USB disks
```

Step-by-step instructions, the exact `smb.conf` snippet for the Proxmox side, mount
options the app uses and a troubleshooting table:
**[docs/proxmox-disks.md](docs/proxmox-disks.md)**

## Folder permissions

**Folder access** is a «Files and folders» dialog that mirrors the Keenetic web
configurator (NDMS 5.x, dark theme): 28 px title, 40×40 toolbar, `#2F3745` table
header, 55 px rows, `#2E3D57` active row.

- Left: a tree of the real share folders with per-level expansion, icons and sizes.
  Sizes are computed recursively for local disks; network CIFS disks show `—` so a
  recursive walk over 24 TB never hammers the Proxmox hosts.
- Right: «Permissions for the selected folder» — for every NDMS user a choice of
  **read + write**, **read only** or **denied**. A rule applies to subfolders until
  they define their own rule (Keenetic-style inheritance).
- «Create folder» makes a directory inside the selected folder, «Refresh» reloads
  the tree, «Save» applies the ACLs and restarts Samba.

Folder ACLs also publish each protected folder as its own SMB share with its own
user list.

- Access levels per user: **denied**, **read**, **read + write**.
- A rule applies to subfolders until a subfolder defines its own rule.
- Two users on the same folder: `admin` = read + write, `vms` = read → `admin` can
  copy files in, `vms` can only browse. Verified on a live Samba instance.
- The aggregate `all` share gets `read only = yes` plus a `write list` derived from
  the root folder ACL: users without write rights can browse but not modify the
  tree. Other users connect directly to their folder share
  (`\\<smb-ip>\disk-c`, `\\<smb-ip>\snippets`, …).
- Enforcement is pure Samba: generated sections use `read only = yes` plus an
  explicit `write list`, so no filesystem ACLs or xattrs are required on top of
  mounted CIFS disks.

Folder shares appear in `smb.conf` as regular sections and are visible in the share
list, for example:

```ini
[disk-c]
   path = /opt/var/keenetic-smb-ui/share/proxmox-100-5tb
   read only = yes
   valid users = admin vms
   write list = admin
   force user = root
```

## Users

Two ways to add SMB accounts:

1. **Manual** — login, password, read-only, enabled.
2. **Import from router** — reads `ndmc -c "show user"`, so accounts created in the
   Keenetic web UI appear in one click. NDMS users already exist in `/etc/passwd`,
   which is exactly what Samba's `tdbsam` backend needs.

Passwords are written with `smbpasswd`, so the router's own password store stays
untouched.

## Time Machine

In **SMB server**, select **Publish over SMB** for a USB volume and enable
**Time Machine** on its row. Several volumes can serve as backup destinations
at once. For each volume, pick a backup directory if needed, name the share, and
select an enabled SMB user with write access. Run **Check connection**, then
**Apply disk selection**. Use the selected account's existing password in Finder.

When the panel recognizes a manually configured Time Machine share, use
**Migrate existing share** to review its address, account and backup directory.
If the selected user needs ownership of an existing backup, choose its
sparsebundle and confirm the ownership change before applying.

Select the share in macOS Time Machine. If Bonjour discovery is unavailable,
connect in Finder using the SMB address shown in the panel's diagnostics.
A volume can serve regular SMB and Time Machine at the same time. Access to the
backup files through the aggregate share follows the regular SMB access settings.
Disk choices follow volume UUIDs. When a volume disconnects its shares are
withdrawn until it returns. Upgrades preserve a previously configured Time
Machine target. Select the USB volumes you want in the aggregate share.

In **USB disks**, partitions appear under their physical disk. Select the
**Time Machine** checkbox beside a partition to use it as-is or format that
partition. Select the physical disk to use its sole available volume or create
one GPT partition across the disk. A disk with multiple partitions, including
EFI and unmounted partitions, requires formatting when selected as a whole.
Click **Apply disk selection**. The formatting confirmation lists the volumes
to erase and their SMB publications.

Formatting requires the Entware packages `sfdisk`, `wipefs`, and `blockdev`,
plus the formatter for your chosen filesystem. Install `e2fsprogs` for ext4,
`mkhfs` for HFS+, or `ntfs-3g-utils` for NTFS. The corresponding filesystem
driver must be active on the router.

For USB recovery on a Mac, open the `.sparsebundle` in Finder on an HFS+ or
readable NTFS volume, then select its backup history in Migration Assistant.
Windows can copy the bundle files from an NTFS volume. If Keenetic does not mount
the new volume automatically, reconnect the disk and resume setup with
**Use without formatting**.

## Updates

Since version 1.8.1, **Settings → Check for updates** uses
[the FlyMater releases](https://github.com/FlyMater/keenetic-smb-ui-tm/releases). For
older installations, download the current package and install it manually.

- **Check** compares the running version with the latest tag and picks the asset for
  the device architecture (`opkg status keenetic-smb-ui` first, `uname -m` fallback).
- **Install** downloads the `.ipk` with `curl`, runs `opkg install --force-reinstall`
  and restarts the service in the background. The configuration is a `conffile`, so it
  survives upgrades. Installation errors appear in
  `/opt/var/keenetic-smb-ui/log/app.log`.

See [the release process](CONTRIBUTING.md#release-process) for publishing updates.

## Configuration

`/opt/etc/keenetic-smb-ui/config.json` (mode `0600`), every field editable via the UI:

```jsonc
{
  "web": { "listen": "0.0.0.0:8099", "user": "admin", "password": "…", "readonly": false },
  "smb": {
    "enabled": true,
    "listen_ip": "10.30.0.2",
    "bind_device": "br0",
    "workgroup": "WORKGROUP",
    "server_string": "keenetic-smb-ui",
    "share_name": "all",
    "share_path": "/opt/var/keenetic-smb-ui/share",
    "share_readonly": false,
    "force_user": true,
    "ports": "445",
    "min_protocol": "SMB2",
    "max_protocol": "SMB3_11",
    "users": [ { "name": "admin", "password": "…", "readonly": false, "enabled": true } ],
    "guest_ok": false,
    "extra_options": []
  },
  "remotes": [
    { "id": "nas-a", "name": "hddshare24tb-a", "host": "10.20.0.11",
      "share": "hddshare24tb-a", "user": "admin", "password": "…",
      "enabled": true, "readonly": true }
  ],
  "stats": { "interval_sec": 5, "history_len": 120 }
}
```

`force_user: true` makes Samba act as root inside the share. It is required because the
aggregated tree mixes root-owned CIFS mounts with router disks.

## Supported platforms

| Entware arch | Binary | Status |
|---|---|---|
| `aarch64-3.10` | 6.9 MB | tested on Keenetic (aarch64, NDMS 4.9-ndm-5) |
| `armv7-3.2` | 7.4 MB | built, not run on hardware |
| `mipsel-3.4` | 8.3 MB | built, not run on hardware |
| `mips-3.4` | 8.3 MB | built, not run on hardware |
| `x64-3.2` | 7.5 MB | built, runs under Entware x86_64 |
| `x86-2.6` | 7.3 MB | built, runs under Entware i386 |

## Security notes

- Panel: HTTP basic credentials plus an `HttpOnly` session cookie, optional read-only
  mode. Put it behind the router's own access rules if it is exposed.
- SMB: generated `smb.conf` uses `map to guest = never`, explicit `valid users` and
  the ports you choose; the share is exported only on the configured IP.
- Secrets live in `config.json` (mode `0600`) on the router only.
- The app runs `smbd` as root because it must read and write the aggregated mounts —
  treat the panel as an administrative surface.

## Contributing

Issues and pull requests are welcome — see [CONTRIBUTING.md](CONTRIBUTING.md) and
[SECURITY.md](SECURITY.md) for vulnerability reports. The router-facing scripts used
for manual QA live in [`scripts/`](scripts) (`qa-final.sh`, `qa-selfupdate.sh`,
`install-release.sh`).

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
