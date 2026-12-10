#!/bin/sh
# Built-in `vm "base"`: what every ateam VM has. Run as root in the VM
# while its image is built, with the block's build_domains as its only
# network.
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
# sshfs: how Lima shares a folder of the host with a QEMU VM. Lima would
# install it at the start of a VM that has a mount, when the network is
# the project's and no longer holds the package mirrors.
apt-get install -y -q --no-install-recommends ca-certificates curl git make sshfs
apt-get clean
