# Outside commands from a container or a VM, and how the caller is identified

Status: discussed 2026-12-11, nothing built. A summary of the discussion, to
decide from when a concrete command needs it.

Related: [OUTSIDE_COMMANDS.md](../OUTSIDE_COMMANDS.md) (the command broker),
[VM_DOCKER_PROXY_DESIGN.md](../VM_DOCKER_PROXY_DESIGN.md) (the proxies, the
forwarder in the VM).

## 1. Today

- An outside command is served by the broker: a part of the ateam process
  that started the sandbox, listening on a Unix socket in `state/PID.N/`.
- The sandboxed command gets the socket's path in `ATEAM_BROKER`. The shims
  beside the socket are links to the ateam binary.
- The broker identifies the caller by the peer PID of the connection and the
  chain of its parent processes, up to the sandboxed command ateam started
  (`internal/broker/identity_*.go`). It trusts nothing the caller says.
- A launch whose agent runs in a Docker container serves no outside command
  (OUTSIDE_COMMANDS.md, "By the rules").

## 2. The question

Can an agent that runs in a Docker container, or tomorrow in a full VM
(Lima), ask for an outside command? Docker goes through a Lima VM in ateam,
so the two cases are close.

Yes, with three changes: the transport, the caller's identity, and the
shims. A fourth point is not a change but a matter of meaning: where the
command runs.

## 3. What has to change

### 3.1 Transport

- On macOS, a Unix socket bind-mounted from the host cannot be connected to
  from a container: Docker's VM is in between.
- On native Linux, a bind-mounted socket works.
- Lima can forward a host Unix socket into the guest over its ssh
  connection (`portForwards` with `reverse: true`). **Not checked**, neither
  under vz nor under QEMU.
- The broker's protocol is JSON frames over a stream
  (`internal/broker/broker.go`), with no file descriptor passed. It runs
  unchanged over TCP or over a forwarded socket.

### 3.2 Identity

- The parent chain does not cross a VM. Over TCP there is no peer
  credential at all. On native Linux Docker the PID arrives, but its parent
  chain ends at containerd's shim, not at a child of ateam.
- So a container or a VM needs another proof. Section 4 compares them.
- Whatever the proof, it identifies **the VM or the container, not a
  process in it**. VM_DOCKER_PROXY_DESIGN.md section 3 applies: a command
  that has Docker in the VM is root there and reads anything in it. The
  broker's list is granted to the whole VM.

### 3.3 Shims

- The shims are links to the ateam binary. A Linux guest needs the Linux
  companion binary (`build/ateam-linux-<arch>`) and the shim folder mounted
  or copied in.

### 3.4 Where the command runs

- The outside command runs where the broker is: on the host. From a Linux
  container on a Mac it is a macOS command. It never has to be valid in
  Linux.
- **Paths**: the guest's working folder and any path among the arguments
  must be mapped to host paths. The check "asked from inside the launch's
  working folder" must be made on the mapped path.
- **Mixed artifacts**: a macOS `make build` writes darwin binaries and
  caches (`node_modules`, object files) into a project the guest reads as
  Linux.
- **Meaning**: `"make test"` asked from a Linux container becomes a macOS
  test run, without saying so. This suits commands that exist only on the
  host (`xcodebuild`, `swift`), and is confusing for the others.
- `@ PROFILE` places are unchanged: they start on the host.

## 4. Ways to identify the caller

| Way | What proves the caller | Secret on the host | Cost |
|---|---|---|---|
| Parent chain (today, sandboxes) | The system: peer PID and its parents | None | Built. Does not cross a VM |
| Shared secret in a file | A per-launch value, in a file mounted in the VM | A file no other sandbox or VM reads | A check in the broker and the shim |
| The VM's proxy password | The password the VM's proxy already checks | The one that exists (`proxy.json`) | A reserved CONNECT target for the broker |
| A private channel per VM | The transport: one host socket per VM | None | Depends on what the VM technology gives |
| A key made at boot | A private key that never leaves the guest | None (a public key) | Mutual TLS in the broker and the shim |
| Attestation (vTPM, SEV, TDX) | The hardware | None | Not for this problem |

### 4.1 Shared secret in a file

- The model the owner described: the parent chain for sandboxes, a secret
  for VMs.
- The secret goes in a file. Never on a command line, and not in the
  environment, which is public for all practical purposes (same rules as
  VM_DOCKER_PROXY_DESIGN.md section 4).
- The file is mounted in the one VM, and is in a folder that the profiles
  of other sandboxes and VMs do not read. One VM cannot ask as another.
- Needed with TCP in every case: a port is open to every local process,
  where a Unix socket is protected by its folder.
- Bind address: `127.0.0.1` for Docker Desktop and Lima, reached through
  their name for the host. Native Linux Docker needs the bridge's address,
  which other containers reach too: the secret carries the whole check.
- A VM held to a profile's hosts needs the broker's address allowed, apart
  from the filtering proxy.

### 4.2 Through the VM's proxy

- The forwarder built on 2026-12-11 (VM_DOCKER_PROXY_DESIGN.md section 12)
  carries the VM's web traffic to its proxy, and adds the VM's password. It
  does not carry the broker as it is.
- The proxy has a reserved CONNECT target already
  (`transparent.devvm.proxy`). A second one for the broker would give: no
  new port, no new secret, no new rule in the VM's allow list. The VM's
  identity is its proxy password.
- Catch: `internal/vmproxy/` is DevVM's code, copied by
  `scripts/sync-devvm-proxy.sh`. The reserved target has to be added
  upstream, or in ateam's code around the proxy.

### 4.3 A private channel per VM

- The broker opens one socket per VM. A request that arrives on it comes
  from that VM: nothing to steal, nothing written on the host.
- Lima's ssh forwarding of a host Unix socket into the guest (3.1). Not
  checked.
- virtio-vsock: Apple's Virtualization framework and Firecracker give the
  host an endpoint per VM. Whether Lima lets a user reach it is not known.
- QEMU's pipe for one VM: noted for Linux in VM_DOCKER_PROXY_DESIGN.md
  section 5.

### 4.4 A key made at boot

- The guest makes a key pair when it starts. ateam reads the public key
  through `limactl shell`. The broker asks for mutual TLS and accepts that
  key for that VM.
- Gain over a shared secret: no secret file on the host, and nothing secret
  travels.
- No gain against root in the VM: it reads the private key as it reads a
  password.
- Cost: TLS and keys in the broker and in the shim.

### 4.5 Attestation

- It proves a VM to someone who does not trust the host. Here the host is
  what is trusted and the VM is not: the opposite problem.

## 5. Direction proposed

1. Sandboxed launches keep the Unix socket and the parent chain. It is the
   stronger check and is not replaced.
2. For a VM: one broker socket per VM, forwarded by Lima (4.3). The first
   thing to do is to check that Lima's reverse forwarding of a Unix socket
   works under vz and under QEMU.
3. If it does not: the reserved target of the VM's proxy (4.2).
4. A shared secret over TCP (4.1) only where neither applies, for example a
   container on native Linux Docker with no VM.
5. In every case: a path map between guest and host (3.4), and an explicit
   list of outside commands per profile, as today.

Not to build before a concrete command needs it.

## 6. Open questions

- Does Lima forward a host Unix socket into the guest, under vz and QEMU?
  What does the host see as the peer?
- Does Lima give access to virtio-vsock?
- Which commands would be asked for from a container? The answer decides
  whether the silent change of platform (3.4) is acceptable, or whether such
  an entry must say that it runs on the host.
- How is the path map declared: from the mounts of the launch, or in the
  profile?
- Where does the reserved target for the broker go: upstream in DevVM, or
  around the copied proxy?
