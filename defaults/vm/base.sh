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
# dnsmasq-base, socat, nftables: transparent mode, which ateam starts in
# every VM. Tools that are told no proxy (a container, a build step) are
# then carried to the VM's proxy all the same. dnsmasq-base is the
# program alone: the dnsmasq package would start a service of its own.
apt-get install -y -q --no-install-recommends ca-certificates curl git make sshfs dnsmasq-base socat nftables
# snapd asks its store for updates for as long as the VM runs, which the
# VM's proxy refuses and logs each time. Nothing here is installed by snap.
apt-get purge -y -q snapd >/dev/null 2>&1 || true
apt-mark hold snapd >/dev/null 2>&1 || true
apt-get clean
