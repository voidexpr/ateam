# Per-agent Linux VM shortlist

Research refreshed December 8, 2026; DevVM added December 9, 2026. Documentation and relevant source reviewed; complete configurations were not deployed or security-audited.

## Target architecture

- Keep agents in native host sandboxes, preserving macOS execution and existing login state.
- Give each agent its own Linux VM with real Docker Engine and a dedicated Unix socket through `DOCKER_HOST`.
- Assume the agent can become root in its VM. Keep VM configuration, filesystem shares, network policy and management sockets outside its authority.

## 1. smolvm: first proof of concept

- Closest integrated fit on Apple Silicon macOS and Linux: real Docker inside a VM, with `--docker-socket` forwarding its API to a host Unix socket. Use this guest-Docker mode. [Docker guide](https://smolmachines.com/docs/guides/docker-in-a-machine).
- Host-side hostname/CIDR filtering, explicit private/host-address blocking, and controlled port publication. Advanced destination-port rules exist through the API. Explicitly use `--block-private` and leave automatic port publication disabled. [Network policy](https://www.smolmachines.com/docs/introduction/concepts/isolation-networking-credentials), [configuration](https://smolmachines.com/docs/introduction/concepts/smolfile), [advanced egress](https://github.com/smol-machines/smolvm/blob/main/docs/mediated-egress.md).
- Evidence includes nested Docker tests on macOS/Linux and a merged fix tested with a host Docker client. Still validate real Makefiles, Compose and Testcontainers workloads; the Docker smoke-test packet does not exercise all of them. [Verification](https://smolmachines.com/docs/guides/skills/docker-in-machine), [socket regression fix](https://github.com/smol-machines/smolvm/pull/1998).

## 2. DevVM: strong Lima-based option; Docker socket adapter needed

- **Fit:** macOS and Linux, real Docker Engine/BuildKit/Compose through `--layers docker`, and guest root explicitly allowed. Use `--agents none` to keep the agent native. Isolation is per project folder; separate agent worktrees can have separate VMs. The project mounts at the same absolute path. [Overview](https://github.com/devvmhq/devvm), [Docker layer](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/assets/layers/docker.sh), [security model](https://devvm.dev/docs/internals/security/).
- **External network enforcement:** macOS Seatbelt confines Lima's host process; Linux QEMU restricted networking confines the worker to its own host proxy. Guest root cannot remove that boundary. Domain/IP/port policies block host/LAN access unless explicitly allowed, including individual host-local services through the proxy. [Confinement](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/docs/content/docs/internals/lima.md), [network policy](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/docs/content/docs/safety/network.md).
- **Docker socket gap:** no built-in host Unix `DOCKER_HOST` export found. Add a host-owned SSH streamlocal relay from guest `/var/run/docker.sock` to a private per-agent socket. Local Unix-socket forwarding is enabled; this adaptation was not tested end to end. Keep DevVM management, state and host SSH credentials outside the agent sandbox. [SSH configuration](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/assets/layers/base.sh).
- **Version and compatibility:** stable **0.1.0** requires proxy-aware clients; **0.2.0-rc.1** adds transparent HTTP/HTTPS, including Docker bridge/Compose networks without proxy environment variables. Arbitrary protocols, raw-IP clients and UDP/QUIC still need separate handling. `open` also restores host/LAN reachability. Host Docker clients do not inherit guest Docker-client proxy configuration. [Stable package](https://github.com/devvmhq/homebrew-tap/blob/main/Formula/devvm.rb), [RC networking](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/docs/content/docs/safety/network.md), [Docker network tests](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/tests/e2e/transparent_test.go), [client proxy settings](https://docs.docker.com/engine/cli/proxy/).
- **Port controls:** forwards selected TCP ports to host localhost only; arbitrary interfaces need another relay. Default is `all`, so set `--ports none` or a list. Use `--no-devcontainer` when project-controlled `forwardPorts` must not expand it. [Ports](https://devvm.dev/docs/using/ports-size/), [project configuration](https://devvm.dev/docs/internals/security/#a-projects-devcontainerjson).
- **Provisioning caveat:** on Linux, DevVM's own image/layer builds with Internet access can reach host localhost. Prebuild trusted images under your controller. This is separate from `docker build` inside an already confined worker. [Build confinement](https://github.com/devvmhq/devvm/blob/v0.2.0-rc.1/docs/content/docs/internals/lima.md).
- **Bonus:** host-side secret injection and a separate SSH agent with selected keys already exist. Strong candidate before building a custom gateway, with a Docker socket/lifecycle adapter still required. [Secrets](https://devvm.dev/docs/safety/network/#secrets), [SSH agent](https://devvm.dev/docs/using/ssh/).

## 3. Docker VM + trusted gateway VM: strongest general custom design

- Give the Docker VM exactly one private link to a Linux gateway. Only the gateway has an external network attachment. Enforce destination/port rules, host/LAN restrictions and inter-agent isolation there with nftables; add a proxy when domain-level policy is needed.
- macOS: **vfkit** supports a private datagram socket connection between VMs and host Unix/vsock forwarding. **QEMU** supports private Unix-socket network links on both macOS and Linux. [vfkit](https://github.com/crc-org/vfkit/blob/main/doc/usage.md), [QEMU](https://www.qemu.org/docs/master/system/invocation.html).
- Best fit for transparent Linux networking and future policy flexibility. Requires your own image/lifecycle management, Docker socket relay and port forwarding. A shared gateway needs a separate private link and policy per worker VM; never retain an alternate unrestricted worker NIC.

## 4. Incus or libvirt/KVM: strongest managed Linux option

- Ordinary Linux VMs give full Docker and general Linux experimentation. Enforce policy on each VM's host-side interface.
- **Incus 7.7+ routed-NIC ACLs** apply nftables rules to both host-directed and forwarded traffic. **libvirt nwfilter** is the established alternative for host-enforced per-VM filtering. [Incus release](https://discuss.linuxcontainers.org/t/incus-7-7-has-been-released/27595/1), [ACLs](https://linuxcontainers.org/incus/docs/main/howto/network_acls/), [libvirt](https://libvirt.org/formatnwfilter.html).
- Add a host-controlled Unix Docker socket relay, for example an SSH streamlocal tunnel. Incus's built-in Unix proxy support does not apply to VMs. [Proxy limitations](https://linuxcontainers.org/incus/docs/main/reference/devices_proxy/).

## 5. QEMU + restricted networking + proxy: simpler custom variant

- One VM with `restrict=on,ipv6=off`; expose its Docker API through Unix `hostfwd`, and permit only an explicit `guestfwd` connection to a trusted egress proxy. [QEMU networking](https://www.qemu.org/docs/master/system/invocation.html).
- Avoids the second VM on either OS. Best when HTTP(S) and selected TCP services suffice; requires proxy configuration for Docker and relevant build tools. Less convenient for arbitrary network experiments. [Docker proxy configuration](https://docs.docker.com/engine/daemon/proxy/).

## 6. OpenShell: strong policy platform, weak fit for unrestricted Docker

- **Pro: real VM isolation on both platforms.** Select its opt-in `vm` driver: Apple Hypervisor on macOS, KVM on Linux. The guest has no NIC; networking goes through a host supervisor over vsock. [Runtimes](https://docs.nvidia.com/openshell/latest/how-it-works/sandboxes/runtimes), [architecture](https://docs.nvidia.com/openshell/latest/about/architecture).
- **Pro: the agent can stay native.** Use the sandbox as a command backend through `sandbox exec` or SSH, with access scoped to its assigned sandbox. Running an agent inside it is optional. [Command execution](https://docs.nvidia.com/openshell/latest/how-it-works/sandboxes/overview).
- **Pro: rich policy and secrets.** Default-deny egress, executable/host/port rules, optional HTTP method/path enforcement, approvals, and endpoint-bound credential substitution. HTTP inspection and credential substitution use TLS interception; L7 request restrictions need `enforcement: enforce`. [Controls](https://docs.nvidia.com/openshell/latest/security/best-practices), [providers](https://docs.nvidia.com/openshell/latest/how-it-works/providers/overview).
- **Con: standard Docker-in-Docker conflicts with its runtime.** Workloads must be non-root with no capabilities; mount, namespace and related operations are blocked. I found no supported recipe for a full guest Docker daemon exposed as a per-agent host Unix `DOCKER_HOST` socket. Its `docker` compute driver uses an existing daemon to host sandboxes. [Process controls](https://docs.nvidia.com/openshell/latest/security/best-practices), [drivers](https://docs.nvidia.com/openshell/latest/how-it-works/sandboxes/runtimes).
- **Con: documented mount limitation.** With libkrun bind mounts, a compromised guest kernel may access host files outside the configured share, subject to the gateway user's permissions. This needs resolution for the intended filesystem boundary. [MicroVM mounts](https://docs.nvidia.com/openshell/latest/how-it-works/sandboxes/runtimes#microvm-mounts).
- **Verdict:** retain as a secondary candidate for constrained Linux commands and future HTTP credential handling. Prefer smolvm, DevVM or an ordinary Docker VM with an external gateway for the current Docker-first requirement. Outbound SSH credential brokering remains separate work.

## Lower priority

- **Stock Lima/Colima plus a gateway:** insufficient unless the default outbound attachment is removed or independently constrained. Lima's host-only setup retains user-mode networking and changes routing preference, which guest root can reverse. [Lima networking](https://lima-vm.io/docs/config/network/managed/macos/).
- **Apple Container + dockerd:** upstream reports Docker working, but network control remains the weak point; internal networks still expose the host gateway. [Docker report](https://github.com/apple/container/discussions/2203), [host-isolation issue](https://github.com/apple/container/issues/1320).

## Compatibility points that affect every choice

- Share approved project directories at matching absolute guest paths: Docker bind mounts resolve on the daemon's machine. [Docker bind mounts](https://docs.docker.com/engine/storage/bind-mounts/).
- A working Docker socket does not expose container service ports on the native host. Handle approved host interfaces/ports explicitly, including dynamic Testcontainers ports; avoid unrestricted automatic publication. [Testcontainers networking](https://java.testcontainers.org/features/networking/).
- Later, a trusted proxy/gateway can hold credentials; SSH should use a separately constrained broker. This does not require moving the agent into its Linux VM.

## Recommendation

- **Evaluate smolvm and DevVM before building custom infrastructure.** smolvm already exports the guest Docker API to a host Unix socket; DevVM packages Lima with host-enforced policy and needs that socket adapter. Evaluate **DevVM 0.2.0-rc.1** when transparent HTTP/HTTPS support matters, recognizing that it is a prerelease.
- Choose the **two-VM design** for arbitrary protocols and Linux-controlled routing across platforms. Choose **Incus on Linux** if separate implementations are acceptable.
