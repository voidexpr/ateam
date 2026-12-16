# Tests that use a random localhost port, in a sandbox on macOS

Written 2026-12-16. **Nothing here is built, and nothing is
planned.** What macOS can do is measured; the advice is in "What we
recommend".

## The problem

Many tests start a small server and connect to it, both in the same
test run: Go's `httptest`, Playwright against a dev server, a database
started for a test. Most ask the system for a free port (port 0), so the
port is different at each run and nobody can write it in a profile.

What we want to say is: *the command may talk to what it started
itself, and to nothing else on this machine's localhost.*

- **Linux: this works, with nothing to write.** Under ateam-fence the
  sandbox has its own network, with a localhost of its own. A test binds
  any port there and reaches it. The machine's localhost is another one,
  closed but for the ports the profile lists (`localhost:5432`).
- **macOS: this cannot be said.** A sandbox there shares the machine's
  localhost. Its rules can open one port or all of them. They cannot say
  who listens on a port. So a profile chooses between:
  - `localhost:PORT`: safe, and useless for a port picked at run time;
  - `localhost`: every port. The tests pass, and the command also
    reaches every other local service: a database, a dev server of
    another project, an MCP server, another sandbox's server.

Until 2026-12-16 ateam opened all of localhost on macOS as soon as a
profile had any host. It no longer does, under ateam-fence: a project
whose tests pick a port must write `domains = ["localhost"]`. That makes
the opening visible. It does not make it narrow. nono still opens all of
it with any host.

Why it matters: a local service that is meant for one sandbox (a broker,
an MCP server) is reachable by every macOS sandbox that has `localhost`
open. Today such a service needs a Unix socket of its own, or a
password, as ateam's command broker and proxy have.

## What can be done today

1. **Open localhost for the tests alone, not for the session.** The
   tests run in a place of their own, as an outside command:

   ```hcl
   profile "myproject-tests" {
     use     = ["sandbox", "dev/go"]
     domains = ["localhost", "proxy.golang.org"]
   }
   profile "myproject" {
     use              = ["sandbox", "dev/go"]
     outside_commands = ["make test @ myproject-tests"]
   }
   ```

   The agent itself reaches no local service. What it can still do: edit
   the tests, then have them run. Not tried yet for this use.
2. **Run the tests on Linux**: in the launch's VM
   (`ateam-vm-exec make test`) or in a container. They have their own
   localhost there. Costs: Linux only, the toolchain in the VM, the
   hosts of the VM.
3. **A fixed port where the tool has a setting for it** (dev servers,
   most databases): `listen = ["5173"]` opens that port both ways.

## Measured on macOS (2026-12-16)

With `sandbox-exec` alone, by a script that was not kept. 49152 to 65535
is the system's random range.

| Rule | Result |
|---|---|
| A range, `localhost:49152-65535` | Refused: "invalid port in network address" |
| All ports, then a deny of one port | **The deny has no effect.** Five ways to write it were tried: deny after, deny before, `*:PORT`, `tcp`, and `require-not` in the allow. The cause is not known |
| One allow a port, to connect (16,383 rules), serving on any port | Works, and the sandbox takes 4.1 s to start (4,000 rules: 0.27 s) |
| One allow a port for serving too (49,149 rules) | Refused: too many |

**Dropped (owner, 2026-12-16):** a `listen = ["random"]` made of 16,000
rules. And closing the ports in use at the launch cannot be written: it
is the deny that has no effect. Ideas A and B below are closed.

## Why localhost does not go through our proxy

The question (owner, 2026-12-16): the macOS sandbox is all of localhost or
single ports. Our proxy could apply any rule. Why not send localhost there?

| | The sandbox's rule | A rule in our proxy |
|---|---|---|
| Who is held by it | Every program, whatever it is | Only a program that uses a proxy for localhost |
| What it can say | One port, or all | Anything: ranges, ports in use, "only what this sandbox started" (by the process that listens), a log |
| When it is decided | At the start of the sandbox | At each connection |
| What a test must do | Nothing | Connect through a proxy |

**The proxy cannot see a connection that does not come to it.** For
internet hosts we have both halves: the sandbox closes every way out but
the proxy, and programs know how to use a proxy. For localhost the second
half is missing:

- Go's HTTP client never uses a proxy for localhost, whatever the
  variables say (`ProxyFromEnvironment`). That is `httptest`.
- Other clients skip it because of `NO_PROXY`, which ateam and fence set
  for localhost. Without it some would come (curl), others not. Browsers
  skip a proxy for localhost by default (Chrome has an option for it).
- Databases, Redis and anything not HTTP connect directly.

So with localhost closed in the sandbox and open in the proxy, most tests
would fail. With localhost open in the sandbox, the proxy's rule would hold
nobody. Sending connections to the proxy without the program's help takes
root on macOS (`pf`), or a system extension. In a VM it is what ateam does
already: transparent mode, where root is the VM's own.

What the sandbox's rule gives, then: it holds for every program and cannot
be gone around. It is coarse, and it is the only part that is enforced.

Where the proxy could still help, not planned: a person or an agent
reaching one dev server with curl or a browser set up for it, with
localhost closed. A listed port (`domains = ["localhost:5173"]`) does that
today.

## What we recommend

1. Server code is tested in a VM or in Docker: a localhost of its own.
2. Tests that need macOS or iOS: `"make test @ current --domain localhost"`
   as an outside command. The tests get localhost, the session does not.
3. A fixed port where the tool has a setting for it.

## Ideas to look into

None was tried. "Guess" marks what is not known.

| # | Idea | For | Against, or to check |
|---|---|---|---|
| A | **Closed: the deny has no effect.** All of localhost, but for some ports: `localhost` with `deny_domains = ["localhost:5432"]`, and ateam denying by itself the ports it knows (its proxies, its VMs) | Small. The last matching rule wins in a macOS profile, so a deny after the allow should hold (guess) | A list of what is closed, so it misses what it does not know. The rules are fixed at launch: a service started later is not in them |
| B | **Closed: 16,000 rules, 4 s.** Open only the range random ports come from (49152 to 65535 by default) | Closes the usual services, which sit on low ports (5432, 6379, 8080). No change to the tests | Other tests' servers, and ateam's own proxies, are in that range too. Whether a macOS rule takes a range is not known; one rule a port is 16,384 rules (guess: slow) |
| C | **Give the tests their port**: ateam reserves a few free ports, opens them alone, and names them in the environment (`PORT`, a list) | Exact. Works for any tool that takes a port | Tools that ask for port 0 ignore it: Go's `httptest` is one |
| D | **Change what port 0 returns**: a library loaded into the programs (`DYLD_INSERT_LIBRARIES`) that binds in the reserved ports of C | No change to the tests | Fragile. macOS removes the variable for its own programs, fence removes it for all, and it may not act on Go programs (guess) |
| E | **An address of its own**: each sandbox on its own loopback address (127.0.0.2, ...) | Close to what Linux has | Needs root to add the address. Tests write 127.0.0.1. A macOS rule only takes `localhost` or any host, not an address (to check) |
| F | **Another user for the sandbox**, with firewall rules by user (`pf`) | Enforced by the system, whatever the port | Needs root, and a second user's files and keychain: a large change |
| G | **Protect the services, not the port**: everything ateam starts uses a Unix socket or a password, and the docs say how to do the same for an MCP server | Right in any case, and done for ateam's own | Does nothing for the owner's other services (a database with no password) |
| H | **Make the Linux way easy on macOS**: the tests in the launch's VM by one word in the profile | The only one that gives the real thing | Linux only: no use for a macOS or iOS project |

## To find out first

1. Does a deny of one port after an allow of all hold on macOS? (A)
2. Does a macOS rule take a port range? Else, what do thousands of port
   rules cost at launch? (B)
3. Which tools of the owner's projects really use port 0, and which take
   a port? Count them before building anything. Known: ateam's own Go
   tests (21 test files mention `httptest` or port 0). (C)
4. Does the place of "What can be done today", 1, work well enough in
   daily use? If so, A and G may be all that is needed.
5. What nono does with a single port on macOS. Its documentation has
   `open_port`; ateam has not run it.

Questions 1 and 2 are answered above, and the order is now the one of
"What we recommend". C to G are only worth a look if it is not enough.
