#!/bin/bash
# Install only in disposable Linux templates. Never accept device arguments.
set -euo pipefail
export PATH=/usr/sbin:/usr/bin:/sbin:/bin LC_ALL=C
[[ $# == 0 && $EUID == 0 ]] || exit 1
case "$(systemd-detect-virt --vm)" in kvm|qemu) ;; *) exit 1 ;; esac
[[ $(findmnt -rn -o FSTYPE --target /) == ext4 ]] || exit 1
dev=$(findmnt -rn -o MAJ:MIN --target /)
[[ $dev =~ ^[0-9]+:[0-9]+$ ]] || exit 1
[[ $(findmnt -rn -o MAJ:MIN --target /opt/runrs-runr/runner) == "$dev" ]] || exit 1
part=$(readlink -e "/sys/dev/block/$dev")
disk=$(dirname "$part")
name=$(basename "$disk")
[[ $name =~ ^(sd|vd)[a-z]+$ ]] || exit 1
number=$(cat "$part/partition")
[[ $number =~ ^[1-9][0-9]*$ && $part == "$disk/$name$number" ]] || exit 1
device="/dev/$name"
root="$device$number"
[[ -b $root && -b $device && $(lsblk -dnro MAJ:MIN "$root") == "$dev" ]] || exit 1
[[ $(blockdev --getss "$device") == 512 ]] || exit 1
for tool in growpart udevadm resize2fs dumpe2fs awk; do command -v "$tool" >/dev/null; done
start=$(cat "$part/start")
# No following partitions or stacked devices, even on a partially grown image.
for other in "$disk"/*/start; do
    [[ $other == "$part/start" ]] && continue
    previous=$(cat "$other")
    [[ $previous =~ ^[0-9]+$ ]] || exit 1
    (( previous < start )) || exit 1
done
holders=$(ls -A "$part/holders")
[[ -z $holders ]] || exit 1
total=$(cat "$disk/size")
size=$(cat "$part/size")
(( start > 0 && size > 0 && total >= start + size )) || exit 1
if (( total - start - size > 32768 )); then
    growpart "$device" "$number"
    udevadm settle --timeout=15
fi
grown=$(cat "$part/size")
(( $(cat "$part/start") == start && grown >= size && start + grown <= total && total - start - grown <= 32768 )) || exit 1
resize2fs "$root"
header=$(dumpe2fs -h "$root")
blocks=$(awk '/^Block count:/ {print $3}' <<<"$header")
unit=$(awk '/^Block size:/ {print $3}' <<<"$header")
[[ $blocks =~ ^[0-9]+$ && $unit =~ ^[0-9]+$ ]] || exit 1
(( unit >= 1024 && unit <= 65536 && blocks == grown * 512 / unit )) || exit 1
printf '%s %s %s %s %s\n' "$dev" "$((total * 512))" "$((start * 512))" "$((grown * 512))" "$((blocks * unit))" > /run/runrs-root/geometry
