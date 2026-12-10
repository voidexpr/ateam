#!/bin/sh
# Built-in `vm "base"`: what every ateam VM has. Run as root in the VM
# while its image is built, with the block's build_domains as its only
# network.
set -eu
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q --no-install-recommends ca-certificates curl git make
apt-get clean
