#!/bin/sh
# vm-disk.sh NAME SIZE — create the Lima disk NAME unless it already exists
# (left over from an earlier VM). Used by `make vm-linux-start` and
# `make vm-freebsd-start`. A real failure exits non-zero: the recipes used to
# run `limactl disk create … || true`, which swallowed it, so the VM came up
# without its scratch disks and CI stayed green with the pool tests
# unexercised (#283).
set -eu
name=$1
size=$2
if limactl disk list --json 2>/dev/null | grep -q "\"name\":\"$name\""; then
  exit 0
fi
limactl disk create "$name" --size "$size"
