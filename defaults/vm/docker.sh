#!/bin/sh
# Built-in `vm "docker"`: Docker's engine and buildx from Docker's own
# repository, for the VM's user. Run as root in the VM while its image
# is built.
set -eu
export DEBIAN_FRONTEND=noninteractive
. /etc/os-release
install -m 0755 -d /etc/apt/keyrings
curl -fsSL "https://download.docker.com/linux/$ID/gpg" -o /etc/apt/keyrings/docker.asc
chmod a+r /etc/apt/keyrings/docker.asc
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$ID $VERSION_CODENAME stable" \
  > /etc/apt/sources.list.d/docker.list
apt-get update -q
apt-get install -y -q --no-install-recommends docker-ce docker-ce-cli containerd.io docker-buildx-plugin
apt-get clean
# The VM's user reaches the daemon's socket, which Lima forwards to the host.
[ -n "${SUDO_USER:-}" ] && usermod -aG docker "$SUDO_USER"
systemctl enable --now docker
