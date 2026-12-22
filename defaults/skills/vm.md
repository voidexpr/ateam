---
name: ateam-vm
description: A Linux VM of this session's own, reached with the command ateam-vm-exec. Use it when a task needs Linux, root, a system package, a service or Docker that this sandbox does not have. Only applies when `command -v ateam-vm-exec` finds the command.
---

# A Linux VM for this session

ateam gave this session a Linux VM of its own. Check first that it
applies: `command -v ateam-vm-exec`. If the command is not found, this
session has no VM, and nothing below holds.

## What you can do

- `ateam-vm-exec CMD ARGS...` runs a command in the VM, as its user, and
  returns its output and its exit code. Example: `ateam-vm-exec uname -a`.
- `ateam-vm-exec sudo CMD ARGS...` runs it as root. You are free to
  install packages, start services and change the system: it is the VM's,
  not this machine's.
- A shell line needs a shell: `ateam-vm-exec sh -c 'cd /tmp && ls | wc -l'`.
- `ateam-vm-up` starts the VM again when a command says it is stopped or
  cannot be reached.
- `ateam-vm-ls` says whether the VM runs, which folders of this machine
  it mounts, and which of its ports are reachable from this machine.
- `ateam-vm-stop` stops the VM. With `ateam-vm-up` after it, that is a
  restart: for a VM that no longer answers, or a clean start of its
  services. Its disk is kept. Other sessions of this folder share the VM:
  a stop ends their commands and containers too.
- These commands take no argument and reach this session's VM alone.
  Cloning or removing a VM is the user's to do, in their own terminal.
- If the `docker` command works in this session, it already talks to the
  Docker daemon of this VM.

## A process that keeps running

A server, a database, a watcher: anything that must outlive the command
that starts it.

- Prefer a systemd unit. It has a status, logs and a stop, and an enabled
  unit comes back when the VM is started again.
  - Made on the spot:
    `ateam-vm-exec sudo systemd-run --unit NAME --working-directory "$PWD" CMD ARGS...`
    (it runs as root; `--uid USER` for another user)
  - Then: `ateam-vm-exec systemctl status NAME`,
    `ateam-vm-exec journalctl -u NAME -n 50 --no-pager`,
    `ateam-vm-exec sudo systemctl stop NAME`.
  - A unit made by `systemd-run` is gone at a restart of the VM. One that
    must come back is a unit file in `/etc/systemd/system`, then
    `sudo systemctl enable --now NAME`.
- A process put in the background with its output redirected
  (`ateam-vm-exec sh -c 'nohup CMD > /tmp/CMD.log 2>&1 &'`) also outlives
  the command, with no status and no stop but `kill`.
- **A VM that was started again has lost its background processes**, and
  the units that are not enabled. After `ateam-vm-up` (`ateam-vm-ls`
  says whether the VM runs), or when a service no longer answers, check
  what runs before going on, and start it again.

## What the VM sees and reaches

- **Folders:** only the folders its profile mounts, at the same path as
  on this machine. When the working folder is mounted, a command starts
  in it. Otherwise it starts in the VM's home, and files must be passed
  another way. `docker run -v "$PWD":...` shows a container the folder
  only when the VM mounts it: when it does not, the container gets an
  empty folder, with no error. Tell the user (the profile
  `capability/docker-project` mounts the working folder). The command gets no input (`< file` and a pipe into
  `ateam-vm-exec` pass nothing), so a small text file goes as an argument:
  `ateam-vm-exec sh -c 'printf %s "$1" > /tmp/in.txt' sh "$(cat in.txt)"`.
- **Network:** only the hosts its profile lists, through a proxy. A host
  that is not listed is refused (HTTP status 403 from the proxy, or a
  failed connection). Do not try to work around a refusal: tell the user
  which host and port were refused. They add it to the `domains` of the
  profile's `vm` block.
  - A tool needs no proxy setting. The VM's variables (`HTTP_PROXY`,
    `HTTPS_PROXY`, `ALL_PROXY`) name a proxy on the VM's own loopback,
    `127.0.0.1:61078`, that asks no user and no password: a browser
    (Chromium, Playwright) works with them as they are. Do not pass
    `--no-proxy-server` or proxy credentials. If `echo $HTTPS_PROXY` in
    the VM shows a user and a password, the VM has no such proxy (its
    image lacks `socat`): tell the user.
  - A container needs no proxy variable either, and must not be given
    the VM's (`-e HTTP_PROXY`, `--build-arg`): `127.0.0.1` in a
    container is the container itself.
- **What stays:** the VM's disk is kept between sessions of this folder.
  What you install is there next time. Other sessions of this folder
  share the VM.

- **Ports:** nothing that listens in the VM is reachable from this
  machine, unless a section "Ports of the VM reachable from this machine"
  ends this file. Without it, reach a server in the VM from inside the VM:
  `ateam-vm-exec curl -s http://localhost:PORT/`. For a published port,
  the variable `ATEAM_VM_PORT_<port of the VM>` holds the port of this
  machine: give the user that number, not the VM's.

## What it is not

- Not a place for secrets: whatever is in the VM can be read by anything
  that runs in it.
- Not this machine: a file written outside a mounted folder is not on
  this machine.
