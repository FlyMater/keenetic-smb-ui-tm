# Connecting Proxmox disks to the aggregated share

[Русский](proxmox-disks.ru.md) · [README](../README.md)

The router mounts Proxmox SMB shares over CIFS and publishes them as folders
in its aggregate share. Substitute your own addresses, share names and accounts
throughout the examples.

## Example inventory

| Role | Placeholder host | Placeholder share | Account | Mode |
|---|---|---|---|---|
| 24 TB HDD on host **A** | `10.20.0.11` | `hddshare24tb-a` | `svc-smb` | read-only |
| 24 TB USB disk on host **B** | `10.20.0.12` | `hdd24tb-b` | `svc-smb` | read-only |
| 5 TB HDD on host **C** | `10.20.0.13` | `hddshare5tb-c` | `svc-smb` | read-write |

The router publishes these folders under the aggregate share.

```
\\10.30.0.2\all
├── hddshare24tb-a     → //10.20.0.11/hddshare24tb-a
├── hdd24tb-b          → //10.20.0.12/hdd24tb-b
├── hddshare5tb-c      → //10.20.0.13/hddshare5tb-c
└── local-<disk>       → USB volumes selected in SMB server → USB disks
```

`10.30.0.2` is the example SMB address for this app. The router's built-in
SMB uses its own address.

## 1. Prepare the SMB share on each Proxmox host

Add the share to `/etc/samba/smb.conf` on the Proxmox node.

```ini
[hddshare24tb-a]
   path = /mnt/hddshare24tb-a
   browseable = yes
   guest ok = no
   read only = yes
   valid users = svc-smb
```

Use a local Linux account named `svc-smb` with access to the directory
and set its Samba password. Validate the configuration before restarting
the service.

```sh
smbpasswd -a svc-smb
testparm -s && systemctl restart smbd
```

For a writable share such as `hddshare5tb-c`, add `write list = svc-smb` to
its section and grant that account filesystem write access on Proxmox.

Check access and SMB 2.1 negotiation from a Linux machine with `smbclient`.
Enter the password when prompted.

```sh
smbclient //10.20.0.11/hddshare24tb-a -U svc-smb \
  --option='client min protocol=SMB2_10' -m SMB2_10 -c 'ls'
```

## 2. Add the disk in the web panel

Open **Disks → Add disk** and fill in the row.

| Field | Example value | Meaning |
|---|---|---|
| name | `hddshare24tb-a` | folder name inside `\\<smb-ip>\all` |
| host | `10.20.0.11` | Proxmox host with SMB |
| share | `hddshare24tb-a` | SMB share name (no leading slash) |
| **Subfolder** | `proxmox` | optional folder inside the share — limits the mount to that folder |
| user | `svc-smb` | SMB account on that host |
| password | `••••••` | its password |
| On | selected | mount on apply |
| RO | on/off | mount read-only |

`subpath` works like Proxmox's own **Subdirectory / Подкаталог** field when you add
SMB/CIFS storage. The app passes `//host/share/sub/path` to the kernel and
publishes that directory as its own folder. For example, `proxmox` might hold VM images, ISOs and dumps,
while `storage/llama/models` makes the models directory available.

Repeat for each share. Click **Save list**, then **Apply** in the toolbar.
The app mounts missing enabled shares, unmounts disabled shares, and updates
the Samba configuration. Check the **Status** column for the result. Missing
mounts are retried every 30 seconds.

To change the host, share, subpath, password, or RO mode of a mounted row,
clear **On**, save the list, and apply it. Once the share is unmounted, make
the changes, enable the row again, and apply the list. Before deleting a row,
disable it and apply the list to release the mount.

## 3. How mounts work

On Linux, the app uses the `mount(2)` system call with filesystem type `cifs`
and loads the router's `cifs.ko` module when needed. The default mount point for
the example is `/opt/var/keenetic-smb-ui/share/hddshare24tb-a`.

| Option | Purpose |
|---|---|
| `vers=2.1` | Default dialect for the router's CIFS client. The remote SMB server needs to allow SMB 2.1. |
| `uid=0,gid=0,file_mode=0775,dir_mode=0775` | File ownership and modes presented on the router. |
| `iocharset=utf8,nounix,serverino,actimeo=10,nomapposix` | Character encoding, CIFS options, and attribute caching. |
| `ro` | Added for rows marked **RO**. |

The remote mount dialect is configured independently of the Samba protocols
that clients use to connect to the router. On a compatible kernel, override
the dialect via `remotes[].options` in `config.json`, for example `vers=3.0`.
Disable the row and apply the list to unmount it first. Edit the file, restart
the panel service, then enable the row and apply the list again.

## 4. Verify

On the router, check the mount and test the aggregate share with an account
from **Users**. Substitute the SMB address and username shown in the panel.

```sh
mount | grep ' type cifs '
ls /opt/var/keenetic-smb-ui/share
smbclient '//10.30.0.2/all' -U smb-user -m SMB3 -c 'cd hddshare24tb-a; ls'
```

From a desktop, open `\\10.30.0.2\all` and check that you can browse the folders.
Use a test file in a writable share to check write access.

## 5. Troubleshooting

| Symptom | What to check |
|---|---|
| `NT_STATUS_ACCESS_DENIED` when connecting to Proxmox | Share name, Samba password, and `valid users` on the server. |
| `EINVAL` when mounting | SMB dialect and options supported by the router kernel. |
| `No such file or directory` | Share name and subpath. Connect to the share with `smbclient` and try `cd` into the subpath. |
| Reads work but writes fail | The **RO** flag, router Samba permissions, and Proxmox Samba and filesystem permissions. |
| A share is unavailable | Host and TCP port 445 reachability from the router, the **Status** column, and `/opt/var/keenetic-smb-ui/log/app.log`. |
| `umount: target is busy` | Close open files and disconnect SMB clients before applying again. |

If clients reach the same files directly on Proxmox and through the router,
avoid concurrent writes to those files via both paths.
