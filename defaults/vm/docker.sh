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
# Images and build steps of another CPU than the VM's (docker build
# --platform linux/amd64 on an arm64 machine, and the reverse): the
# kernel is told to run their programs through QEMU's user emulation.
# The package that tells it changed its name between releases.
if apt-cache show qemu-user-binfmt >/dev/null 2>&1; then
  apt-get install -y -q --no-install-recommends qemu-user qemu-user-binfmt
else
  apt-get install -y -q --no-install-recommends qemu-user-static binfmt-support
fi
apt-get clean
# The VM's user reaches the daemon's socket, which Lima forwards to the host.
[ -n "${SUDO_USER:-}" ] && usermod -aG docker "$SUDO_USER"
systemctl enable --now docker
