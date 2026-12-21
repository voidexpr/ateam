# internal/vmproxy

The proxy of ateam: every sandboxed command and every VM reaches the
network through one instance of it, which allows or refuses each
connection by the rules it was given and logs the decision. It takes
HTTP and SOCKS5 on one port (`proxy/socks.go`). The design:
`VM_DOCKER_PROXY_DESIGN.md`.

## Where it comes from

It was first copied from the network policy proxy of
[DevVM](https://github.com/devvmhq/devvm) (MIT, see `LICENSE`, which
stays with the code; `UPSTREAM` names the commit copied). It is ateam's
own code now, edited like any other: there is no upstream to follow, and
a feature of a later DevVM is written again here if it is wanted.

Still to do: the names. Messages a user reads say "ateam proxy". Inside
the code "devvm" remains in comments, in reserved host names
(`devvm.proxy`, `transparent.devvm.proxy`, also in `guest/transparent.sh`)
and in test data. A later cleanup renames them to plain "proxy"
(`plans/feature_vm_remaining_work.md`, phase 4).

## What is here

| Folder | What |
|---|---|
| `proxy` | The proxy: a broker and a sandboxed child. Its own `README.md` describes it; the links in it point into DevVM's docs, which are not here |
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
