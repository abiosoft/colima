#!/usr/bin/env sh
set -eu

NAME="$1"
BACKEND="$2"
SOURCE_DEVICE="$3"
NBD_PORT="$4"
MOUNT_POINT="$5"
FS_TYPE="$6"
WRITABLE="$7"
HOST_ACCESS="$8"
FS_UUID="${9:-}"

EXPORT_FILE="/etc/exports.d/colima-physical-${NAME}.exports"
EXPORT_ROOT="/mnt/colima/physical"
# The shared pseudo-root file uses a name no disk name can produce (disk names
# must start with a letter or digit), so it can never collide with a per-disk
# export file.
EXPORT_ROOT_FILE="/etc/exports.d/colima-physical-_root.exports"

install_packages() {
	if { [ "$HOST_ACCESS" != "true" ] || command -v exportfs >/dev/null 2>&1; } && { [ "$BACKEND" != "nbd" ] || command -v nbd-client >/dev/null 2>&1; }; then
		return
	fi

	export DEBIAN_FRONTEND=noninteractive
	if ! apt-get update; then
		echo "error: 'apt-get update' failed in the VM; network access is required to install nbd-client/nfs-kernel-server for physical disks" >&2
		return 1
	fi
	packages=
	if [ "$BACKEND" = "nbd" ]; then
		packages="$packages nbd-client"
	fi
	if [ "$HOST_ACCESS" = "true" ]; then
		packages="$packages nfs-kernel-server"
	fi
	if ! apt-get install -y $packages; then
		echo "error: failed to install required packages ($packages) in the VM; check its network connectivity" >&2
		return 1
	fi
}

mount_options() {
	if [ "$WRITABLE" = "true" ]; then
		echo "rw"
		return
	fi

	# Read-only mounts must not replay journals or logs, otherwise the
	# filesystem is modified even though it is mounted read-only.
	case "$FS_TYPE" in
	ext4) echo "ro,noload" ;;
	xfs) echo "ro,norecovery" ;;
	btrfs) echo "ro,nologreplay" ;;
	*) echo "ro" ;;
	esac
}

export_options() {
	if [ "$WRITABLE" = "true" ]; then
		echo "rw"
	else
		echo "ro"
	fi
}

install_packages

case "$BACKEND" in
nbd)
	modprobe nbd max_part=16 || true

	if nbd-client -c "$SOURCE_DEVICE" >/dev/null 2>&1; then
		nbd-client -d "$SOURCE_DEVICE" >/dev/null 2>&1 || true
	fi

	nbd-client 127.0.0.1 "$NBD_PORT" "$SOURCE_DEVICE"
	;;
vz)
	i=0
	while [ "$i" -lt 40 ]; do
		if [ -e "$SOURCE_DEVICE" ]; then
			break
		fi
		udevadm settle >/dev/null 2>&1 || true
		i=$((i + 1))
		sleep 0.25
	done
	if [ ! -e "$SOURCE_DEVICE" ]; then
		echo "Unable to find VZ block device $SOURCE_DEVICE" >&2
		exit 1
	fi
	;;
*)
	echo "Unsupported physical disk backend $BACKEND" >&2
	exit 1
	;;
esac

DETECTED_TYPE="$(blkid -o value -s TYPE "$SOURCE_DEVICE" 2>/dev/null || true)"
if [ -z "$DETECTED_TYPE" ]; then
	echo "Unable to detect filesystem type for $SOURCE_DEVICE" >&2
	exit 1
fi

# Verify the filesystem identity when requested. Device paths such as
# /dev/disk4s1 are not stable across reboots or external disk attachments, so
# a mismatch means the path now points at a different partition.
if [ -n "$FS_UUID" ]; then
	DETECTED_UUID="$(blkid -o value -s UUID "$SOURCE_DEVICE" 2>/dev/null || true)"
	if [ "$DETECTED_UUID" != "$FS_UUID" ]; then
		echo "error: $SOURCE_DEVICE has filesystem UUID '${DETECTED_UUID}', expected '${FS_UUID}' (fsUUID); the device path may point to a different partition" >&2
		exit 1
	fi
fi

if [ "$FS_TYPE" = "" ] || [ "$FS_TYPE" = "auto" ]; then
	FS_TYPE="$DETECTED_TYPE"
elif [ "$DETECTED_TYPE" != "$FS_TYPE" ]; then
	echo "Unexpected filesystem type for $SOURCE_DEVICE: got $DETECTED_TYPE, expected $FS_TYPE" >&2
	exit 1
fi

mkdir -p "$MOUNT_POINT"
if findmnt --noheadings --mountpoint "$MOUNT_POINT" >/dev/null 2>&1; then
	umount "$MOUNT_POINT"
fi

mount -t "$FS_TYPE" -o "$(mount_options)" "$SOURCE_DEVICE" "$MOUNT_POINT"

if [ "$HOST_ACCESS" = "true" ]; then
	mkdir -p "$(dirname "$EXPORT_FILE")"
	mkdir -p "$EXPORT_ROOT"
	# root_squash prevents a client connecting as root (including any local
	# process reaching the tunnel port) from getting unchecked root access.
	cat > "$EXPORT_ROOT_FILE" <<EOF
$EXPORT_ROOT 127.0.0.1(ro,fsid=0,crossmnt,sync,no_subtree_check,root_squash,insecure)
EOF
	cat > "$EXPORT_FILE" <<EOF
$MOUNT_POINT 127.0.0.1($(export_options),sync,no_subtree_check,root_squash,insecure)
EOF

	# restart (not enable) so the NFS server is not started permanently on
	# every guest boot when host access may have been turned off again.
	systemctl restart nfs-server >/dev/null 2>&1 || systemctl restart nfs-kernel-server >/dev/null 2>&1 || true
	exportfs -ra
	if [ -w /proc/fs/nfsd/v4_end_grace ]; then
		echo Y > /proc/fs/nfsd/v4_end_grace 2>/dev/null || true
	fi
fi
