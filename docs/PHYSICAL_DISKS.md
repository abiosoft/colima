# Physical Disks

Colima can attach macOS physical disk partitions to the VM and mount them as Linux filesystems. The mounted filesystem can also be exposed back to macOS through NFS, so host tools and containers can use the same files.

This is intended for Linux filesystems such as `ext4`, `xfs`, or `btrfs` that macOS does not mount natively.

A physical partition is useful for source trees and other working data that should outlive the Colima VM. The VM disk can be deleted, recreated, or corrupted during troubleshooting; keeping code on a separate host partition lets the VM stay disposable while new changes remain outside the VM image. This is not a replacement for backups, but it reduces the blast radius of VM lifecycle mistakes.

> **Warning**
>
> Writable physical disks are dangerous. Do not mount or write to the same filesystem from another OS while Colima is using it. Colima refuses to start a writable disk when macOS reports that the partition is mounted, but it cannot detect every external writer.

## Example

```yaml
physicalDisks:
  - name: src
    device: /dev/disk0s6
    rawDevice: /dev/rdisk0s6
    fsType: ext4
    writable: true
    mountPoint: /mnt/colima/physical/src
    backend: nbd
    hostAccess:
      enabled: true
      driver: nfs
      mountPoint: /Volumes/Colima/src
```

For native Virtualization.Framework block attachment, use `vmType: vz` and `backend: vz`:

```yaml
vmType: vz
physicalDisks:
  - name: src
    device: /dev/disk0s6
    fsType: ext4
    writable: true
    mountPoint: /mnt/colima/physical/src
    backend: vz
    hostAccess:
      enabled: true
      driver: nfs
      mountPoint: /Volumes/Colima/src
```

Start or restart Colima after editing the profile config:

```sh
colima start --edit
colima restart
```

The disk is mounted in the VM at `mountPoint`. When `hostAccess.enabled` is true, Colima also mounts the VM export on macOS at `hostAccess.mountPoint`.

Colima uses `sudo` on macOS only for operations that require host root privileges. With `backend: nbd`, Colima uses host `sudo` to open the raw partition through `qemu-nbd`, mount the NFS export on macOS, and clean those resources up. With `backend: vz`, Colima does not open the host disk itself; Lima's VZ block-device helper handles the privileged disk open during VM startup, and Colima still uses host `sudo` only for the optional macOS NFS mount. Guest setup uses `sudo` inside the VM to mount the filesystem and manage the optional NFS export.

## Configuration

| Field | Required | Description |
| --- | --- | --- |
| `name` | yes | Stable disk name. Use letters, numbers, `.`, `_`, or `-`. |
| `device` | yes | macOS partition device, for example `/dev/disk0s6`. Whole disks are rejected. |
| `rawDevice` | no | Raw device path. Defaults from `device`, for example `/dev/rdisk0s6`. |
| `fsType` | no | `auto`, `ext4`, `xfs`, or `btrfs`. Defaults to `auto`. |
| `fsUUID` | no | Expected filesystem UUID (as reported by `blkid -s UUID`). Verified in the VM before mounting; a mismatch (for example after `/dev/diskNsM` was reused by another disk) aborts startup instead of mounting the wrong partition. |
| `writable` | no | Mount read-write when true. Defaults to read-only. |
| `mountPoint` | no | VM mount point. Must be under `/mnt/`. Defaults to `/mnt/colima/physical/<name>`. |
| `backend` | no | `auto`, `nbd`, or `vz`. Defaults to `auto`, currently resolved to `nbd`. |
| `hostAccess.enabled` | no | Mount the VM filesystem back on macOS. |
| `hostAccess.driver` | no | `nfs`. |
| `hostAccess.mountPoint` | no | macOS mount point. Must be under `/Volumes/`. Defaults to `/Volumes/Colima/<name>`. |

When `hostAccess.enabled` is true, keep `mountPoint` under `/mnt/colima/physical`. Colima exports `/mnt/colima/physical` as the NFSv4 pseudo-root and mounts the disk on macOS as `localhost:/<name>`.

A device can only be attached by one Colima profile at a time. Colima keeps a global reservation per device under the Colima home directory (`_locks/physical-disks`); starting a second profile with the same device fails instead of risking writable-filesystem corruption.

## Backends

### NBD

Colima uses `qemu-nbd` on macOS to expose the raw partition to the VM. The NBD service listens on a root-owned unix socket (under `/private/var/run`, cleared on reboot) and is reachable from the VM through an SSH reverse tunnel that forwards the guest port to that socket — never through a TCP port or the LAN. The socket is restricted to the current user, so no other local process can read or write the raw partition.

Inside the VM, Colima connects the export to `/dev/nbdN`, verifies the filesystem type (and `fsUUID`, when set) with `blkid`, and mounts it at `mountPoint`. Read-only mounts use `noload`/`norecovery`/`nologreplay` for ext4/xfs/btrfs so a dirty journal is never replayed onto the disk.

`nbd-client` is installed in the VM on demand, which requires VM network access.

### VZ

With `backend: vz`, Colima writes the partition path to Lima's `blockDevices` YAML field. Lima attaches the host partition to the VM through macOS Virtualization.Framework before the guest boots. Inside Linux, Colima mounts the stable virtio device path `/dev/disk/by-id/virtio-<device>`, for example `/dev/disk/by-id/virtio-disk0s6`.

This backend requires:

- `vmType: vz`
- macOS 14 or newer
- Lima 2.3.0 or newer with `libexec/lima/privileged/lima-privileged-block-device` installed under a root-owned, non-user-writable prefix (for example `/opt/lima`; see Lima's [block-device sudoers setup](https://lima-vm.io/docs/config/disk/#sudoers-setup))
- an installed Lima sudoers file generated with an explicit per-device `--block-device=/dev/diskNsM` grant for the current user

Example Lima sudoers setup:

```sh
limactl sudoers --block-device=/dev/disk0s6 >etc_sudoers.d_lima
less etc_sudoers.d_lima
visudo -cf etc_sudoers.d_lima
sudo install -o root -g wheel -m 0440 etc_sudoers.d_lima /etc/sudoers.d/lima
rm etc_sudoers.d_lima
```

Include every current-user `--block-device` grant you want to keep when regenerating `/etc/sudoers.d/lima`.

`backend: vz` is faster for VM-side workloads because the guest sees a native virtio block device instead of a network block device. Host access from macOS still uses NFS because macOS does not mount Linux filesystems such as ext4 natively.

For read-only configurations, Colima mounts the filesystem read-only in the guest. The current Lima VZ block-device contract does not provide a host-enforced read-only flag, so use `backend: nbd` if host-enforced read-only block access is required.

## E2E Smoke Test

Contributors can run the native VZ physical disk smoke test on macOS with Lima 2.3.0 or newer:

```sh
COLIMA_BINARY=/path/to/colima \
LIMA_BIN=/path/to/lima/bin/limactl \
scripts/physical_disk_vz_e2e.sh
```

The script creates a temporary ext4 disk image, attaches it as a macOS disk image, installs a temporary root-owned Lima prefix and `lima-privileged-block-device` helper under `/opt/colima-vz-e2e`, authorizes the attached partition with `limactl sudoers --block-device=/dev/diskNs1`, starts a disposable Colima profile with `backend: vz`, verifies guest and host read/write through the NFS host-access path, and removes the VM, sudoers fragment, helper, and disk image during cleanup.

## Host Access

When host access is enabled, Colima starts an NFS server in the VM and mounts it on macOS through an SSH local tunnel. macOS sees an NFS mount; the Linux VM remains the only machine mounting the physical filesystem directly.

The NFS export uses `root_squash`, and the macOS mount uses `nosuid,nodev`. This prevents a local process that reaches the tunneled NFS port (for example through a userspace NFS client) from obtaining unchecked root access, and from executing setuid binaries or device nodes stored on the shared filesystem. Note that NFS `sec=sys` authentication still trusts the uid a client presents: on a multi-user Mac another local user could impersonate the uid that owns the mount. This is acceptable for single-user setups; do not rely on host access for isolation between untrusted local users.

## Autostart

Physical disks and their macOS host access are set up by `colima start`. To keep them available without a manual start after every login, register the profile with launchd:

```sh
colima -p ssd autostart enable    # start this profile at login (and now)
colima -p ssd autostart status    # check whether it is registered
colima -p ssd autostart disable   # remove the login agent
```

`enable` installs a launchd LaunchAgent at `~/Library/LaunchAgents/dev.colima.autostart.<profile>.plist` that runs `colima -p <profile> start` at user login; because the agent has `RunAtLoad`, enabling it also starts the profile immediately. The agent's output goes to `<profile config dir>/autostart.log`. Autostart runs at login (not before login), and `colima delete` removes the agent for the deleted profile. This is macOS-only.

## Troubleshooting

Check the partition identity on macOS:

```sh
diskutil info /dev/disk0s6
```

Check the mounted filesystem in the VM:

```sh
colima ssh -- findmnt /mnt/colima/physical/src
colima ssh -- blkid /dev/nbd0 # backend: nbd
colima ssh -- blkid /dev/disk/by-id/virtio-disk0s6 # backend: vz
```

If Colima reports that a writable disk is mounted on macOS, unmount it first:

```sh
diskutil unmount /dev/disk0s6
```

If host access remains mounted after an interrupted shutdown:

```sh
sudo umount /Volumes/Colima/src
colima stop --force
```

## Limitations

- Physical disks are currently macOS-only.
- `backend: vz` requires `vmType: vz` and Lima 2.3.0 or newer with secure VZ block-device support.
- Writable mode requires the filesystem to be mounted by Colima only.
- Host access requires the macOS NFS client and the VM NFS server.
- A device can be used by only one Colima profile at a time (enforced by a global reservation).
- The host SSH tunnels used for NBD and NFS host access are not supervised. After a sleep/wake cycle or a network change a tunnel can drop; the guest may see I/O errors (a read-write ext4 filesystem is remounted read-only) and the macOS NFS mount can hang. Recover with `colima restart`. The tunnels keep themselves alive with SSH keepalives, but a dead tunnel is not re-established automatically.
- `nbd-client` and `nfs-kernel-server` are installed in the VM on first use, which requires VM network access.
