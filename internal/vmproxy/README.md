# internal/vmproxy

The network policy proxy of [DevVM](https://github.com/devvmhq/devvm)
(MIT, see `LICENSE`), copied as it is. `UPSTREAM` names the commit.

It is the proxy ateam puts in front of a VM: the VM reaches nothing but
this proxy, which allows or refuses each connection by the rules it was
given and logs the decision. The design, and why this code and not
another: `plans/feature_vm_lima_build_spec.md` and
`plans/feature_vm_docker_capability.md`.

## The rule: this code is not edited here

`scripts/sync-devvm-proxy.sh` makes this folder from a DevVM checkout
and is the only thing that writes it. A fix or a change goes into ateam's
own code around these packages, or upstream. That keeps a refresh from a
newer DevVM a matter of running the script and the tests.

What the script changes, and nothing else:

- the import paths (`github.com/devvmhq/devvm/internal/` becomes
  `github.com/ateam/internal/vmproxy/`);
- DevVM's fixture tests are left out (`fixture_test.go`,
  `fixture_v010_test.go`): they read the state folders of DevVM's own
  releases. `proxy/fixture_ateam_test.go`, written by the script, gives
  the one remaining test that walks them an empty list.
- `daemon`'s `TestDetach` gets a skip at its start for where `ps` cannot
  run: macOS refuses that program to every sandboxed process, and ateam's
  tests run in sandboxes, an agent's included.

`README.md` (this file) is ateam's and the script leaves it.

## What is here

| Folder | What |
|---|---|
| `proxy` | The proxy: a broker and a sandboxed child. Its own `README.md` describes it; the links in it point into DevVM's docs, which are not copied |
| `daemon`, `landlock`, `redact`, `safefile`, `vmname` | What `proxy` imports |
| `leaktest`, `memnet` | For its tests |

No dependency outside Go's standard library.

Parts of `proxy` ateam does not configure: the Nix cache, Cursor's
parts, the company upstream proxy. Kept to try later: the capture of
agents' logins, the links between VMs, the ssh agent relay, secret
substitution. None is stripped: a stripped copy could not be refreshed.

## Checks that leave it out

- `make deadcode`: DevVM's code has functions only DevVM calls.
- `make lint`: it is held to DevVM's own lint rules upstream, not ateam's.

`go build`, `go vet`, `gofmt` and its tests (`make test`) do cover it.
