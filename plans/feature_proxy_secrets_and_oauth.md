# Proxy: secret injection and OAuth login capture

## Current state

As of 2026-12-22, commit `0bc41b2`. The proxy is `internal/vmproxy/`, first
copied from DevVM (commit in `internal/vmproxy/UPSTREAM`).

Both features are still in the proxy's code. Neither is wired up, and the
host-side half of each was never copied.

### What ateam configures today

- `vmProxyIO()` (`cmd/vm.go`) sets no `Secret` and no `Capture`.
- The config ateam writes (`WriteProxy`, `internal/vm/proxy.go`) sets only
  listen, name, password, policies, lifeline and logs: no `CA`, `Secrets` or
  `Captures`.
- Without a CA the proxy never terminates TLS, so it only allows or blocks by
  host and port.
- A config with `Secrets` or `Captures` set makes the proxy refuse to start,
  since `IO.Secret` and `IO.Capture` are nil (`proxy/process.go`).

### OAuth login capture (Claude, Codex)

- Proxy side: present, in `proxy/capture.go`.
- Host side: absent. The `Capturer` interface has no implementation. DevVM's
  `internal/agentlogin` was not copied. That package held:
    - the per-agent token endpoints (host, path, method, guard, token keys)
    - the reading and writing of each agent's login file
    - the token refresh
- Nothing in the copy knows Claude's or Codex's endpoints or file formats.
  Comments only name codex, opencode and claude as agents.
- Exception: Cursor is hardcoded in `proxy/cursor.go` (its hosts and refused
  RPCs). It is inert without a CA.

What the proxy side does when given a `Capturer`:

- Intercepts the agent's token endpoint on :443 (POST or GET).
- The broker process does the exchange itself, so real tokens never enter the
  sandboxed child.
- The store saves the real tokens on the host. The VM gets placeholders and no
  refresh token.
- Any other 2xx reply from that host (web pages excepted) is refused if it
  contains `access_token`, `refresh_token`, `id_token` or extra configured
  keys. So is a redirect whose `Location` does.
- 1xx replies and upgrades from that host are dropped or refused.

### Secret injection

- Proxy side: present, in `proxy/secrets.go`.
- Host side: absent:
    - no `Lookup` implementation (DevVM's Keychain and secrets folder store)
    - no writer of the bindings file
    - no CA creation or install in the VM (DevVM's `trust.InitCA`)

Protocol:

- HTTPS on port 443 only (`interceptPorts` is hardcoded to 443 in
  `proxy/child.go`).
- TLS is terminated with a leaf minted from a per-VM CA, then re-established
  upstream. HTTP/1.1 and HTTP/2 inside.
- Never on plain HTTP, SSH or any other port: those are tunnelled untouched.
- Substitution is in request headers only, not in the body, URL or query.

Abilities:

- A binding is: name, kind (`secret` or `login`), host patterns, optional path
  pattern and methods, header, placeholder.
- Accepted header shapes for a secret:
    - the placeholder alone, in any header
    - `Authorization: Bearer|Token|<custom scheme> <placeholder>`
    - Basic auth with the placeholder as password (git's `x-access-token:TOKEN`)
    - Basic auth with the placeholder as username (`basic_user`, Stripe style)
- A login accepts only the placeholder alone or `Bearer <placeholder>`.
- The bindings file is re-read on change, so removing a binding applies to
  open connections.
- Values are looked up in the broker on demand and cached 5 min (30 s for
  logins, 5 s for failures).

Restrictions:

- The placeholder must appear in exactly one value of the header, in one of
  the shapes above. Otherwise it is left as is and logged.
- Each request in an intercepted tunnel must be for the bound host, else 421.
- Each request is still judged by the policy rules.
- GitHub credential-minting calls are refused with 403: SSH/GPG keys, deploy
  keys, runner registration, webhooks.
- Custom schemes cannot be Basic, Digest, Bearer or Token.
- Values are never logged. The event log only records the secret names used.
- The bindings file must be private to its owner, version 1 or 2, max 1 MiB.

### What enabling either would need

- a per-VM or per-sandbox CA, and its install into the client's trust store
- a `Lookup` backed by `ateam secret`
- a writer of the bindings file
- for logins: a `Capturer`, plus the per-agent endpoints and login file formats
