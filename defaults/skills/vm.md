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
- If the `docker` command works in this session, it already talks to the
  Docker daemon of this VM.

## What the VM sees and reaches

- **Folders:** only the folders its profile mounts, at the same path as
  on this machine. When the working folder is mounted, a command starts
  in it. Otherwise it starts in the VM's home, and files must be passed
  another way. The command gets no input (`< file` and a pipe into
  `ateam-vm-exec` pass nothing), so a small text file goes as an argument:
  `ateam-vm-exec sh -c 'printf %s "$1" > /tmp/in.txt' sh "$(cat in.txt)"`.
- **Network:** only the hosts its profile lists, through a proxy. A host
  that is not listed is refused (HTTP status 403 from the proxy, or a
  failed connection). Do not try to work around a refusal: tell the user
  which host and port were refused. They add it to the `domains` of the
  profile's `vm` block.
- **What stays:** the VM's disk is kept between sessions of this folder.
  What you install is there next time. Other sessions of this folder
  share the VM.

## What it is not

- Not a place for secrets: whatever is in the VM can be read by anything
  that runs in it.
- Not this machine: a file written outside a mounted folder is not on
  this machine.
