#!/bin/sh
# Copies DevVM's network proxy into internal/vmproxy/, as it is.
#
#   scripts/sync-devvm-proxy.sh [DEVVM_CHECKOUT]     (default: ~/imports/devvm)
#
# The copy is never edited by hand: run this again on a newer checkout to
# refresh it. What it changes, and nothing else:
#   - the import paths (github.com/devvmhq/devvm/internal/ becomes
#     github.com/ateam/internal/vmproxy/);
#   - the fixture tests are left out: they read the state folders of
#     DevVM's own releases (its testdata/, 2 MB), to check its users'
#     upgrades. A stub gives the one remaining test that walks them an
#     empty list.
#   - daemon's TestDetach gets a skip where ps cannot run (a macOS sandbox).
#   - the user of a proxy URL is "ateam", in the proxy, in what keeps its
#     key out of logs, and in their tests;
#   - assets/guest/transparent.sh is copied too, as the package guest.
# See internal/vmproxy/README.md and plans/feature_vm_lima_build_spec.md.
set -eu

SRC=${1:-$HOME/imports/devvm}
DST=internal/vmproxy
# proxy and what it imports; leaktest and memnet are for its tests.
PKGS="proxy daemon landlock redact safefile vmname leaktest memnet"
FROM=github.com/devvmhq/devvm/internal/
TO=github.com/ateam/internal/vmproxy/

grep -q '^module github.com/ateam$' go.mod 2>/dev/null || { echo "run from the root of the ateam checkout" >&2; exit 1; }
[ -d "$SRC/internal/proxy" ] || { echo "$SRC is not a DevVM checkout" >&2; exit 1; }

mkdir -p "$DST"
for p in $PKGS; do
  [ -d "$SRC/internal/$p" ] || { echo "$SRC/internal/$p is missing" >&2; exit 1; }
  rm -rf "${DST:?}/$p"
  cp -R "$SRC/internal/$p" "$DST/$p"
done

# A package the copy imports and this list lacks would not build: say it here.
missing=$(grep -rhoE "\"${FROM}[a-z0-9/]+\"" "$DST" --include='*.go' | tr -d '"' | sed "s#^$FROM##" | sort -u | while read -r p; do
  [ -d "$DST/$p" ] || echo "$p"
done)
[ -z "$missing" ] || { echo "the copy imports packages that are not copied: $missing (add them to PKGS)" >&2; exit 1; }

find "$DST" -name '*.go' -exec perl -pi -e "s#\Q$FROM\E#$TO#g" {} +

rm -f "$DST/proxy/fixture_test.go" "$DST/proxy/fixture_v010_test.go"
cat > "$DST/proxy/fixture_ateam_test.go" <<'EOF'
package proxy

import "testing"

// Written by scripts/sync-devvm-proxy.sh, in place of DevVM's fixture tests:
// ateam has no frozen state of DevVM's releases to read.

// fixtureFile is a file in a VM's run folder of a release's frozen state.
type fixtureFile struct{ path, release, goos string }

// fixtureFiles returns none.
func fixtureFiles(*testing.T, string) []fixtureFile { return nil }
EOF

# daemon's TestDetach runs ps, which macOS refuses to every sandboxed process
# (it is setuid): the test is skipped there, not failed. ateam's own tests
# run in sandboxes, an agent's included.
perl -0pi -e 's#(func TestDetach\(t \*testing\.T\) \{\n)#$1\t// Added by scripts/sync-devvm-proxy.sh: see that script.\n\tif p, err := os.StartProcess("/bin/ps", []string{"ps"}, &os.ProcAttr{}); err != nil {\n\t\tt.Skip("ps cannot run here (a macOS sandbox refuses it):", err)\n\t} else {\n\t\t_, _ = p.Wait()\n\t}\n#' "$DST/daemon/daemon_test.go"
grep -q 'Added by scripts/sync-devvm-proxy.sh' "$DST/daemon/daemon_test.go" || { echo "TestDetach was not found in daemon_test.go: the skip was not added" >&2; exit 1; }

# The user of a proxy URL is ateam's, not devvm's: http://ateam:KEY@host.
# The name is in the check of a request's password (proxy) and in what
# keeps a key out of the logs (redact), and in their tests. The copy's own
# tests of both are what shows the change is whole.
find "$DST/proxy" "$DST/redact" -name '*.go' -exec perl -pi -e '
  s#^const ProxyUser = "devvm"#const ProxyUser = "ateam"#;
  s#authOf\("devvm", #authOf(ProxyUser, #g;
  s#devvm:(?=k3y|wrong|<key>|0123abcd|\*{8}|\(\[0-9a-f\]|"\s*\+|",\s*"\@)#ateam:#g;
  s#ZGV2dm06azN5#YXRlYW06azN5#g;
  s#// devvm:k3y#// ateam:k3y#' {} +
grep -q 'const ProxyUser = "ateam"' "$DST/proxy/proxy.go" || { echo "ProxyUser was not found in proxy.go" >&2; exit 1; }
grep -q 'ateam:(\[0-9a-f\]{32,64})@' "$DST/redact/redact.go" || { echo "the proxy key pattern was not found in redact.go" >&2; exit 1; }

# The guest's side of transparent mode, for tools that are told no proxy:
# one script DevVM runs in a VM as root (assets/guest/transparent.sh). It
# is copied as a file and embedded by a small package written here.
mkdir -p "$DST/guest"
cp "$SRC/assets/guest/transparent.sh" "$DST/guest/transparent.sh"
cat > "$DST/guest/guest.go" <<'EOF'
// Package guest holds what DevVM runs inside a VM, as files.
//
// Written by scripts/sync-devvm-proxy.sh; transparent.sh is DevVM's
// assets/guest/transparent.sh, unedited.
package guest

import _ "embed"

// Transparent is devvm-transparent: in a VM, it gives every name one
// stand-in address and sends what connects there to the VM's proxy, for
// tools that are told no proxy. Run as root: `setup ADDR HOST`, the
// proxy's URL on its input.
//
//go:embed transparent.sh
var Transparent []byte
EOF

cp "$SRC/LICENSE" "$DST/LICENSE"
commit=$(cd "$SRC" && git rev-parse HEAD)
when=$(cd "$SRC" && git log -1 --format=%ad --date=short)
dirty=$(cd "$SRC" && git status --porcelain -- internal | head -1)
{
  echo "source: https://github.com/devvmhq/devvm"
  echo "commit: $commit"
  echo "date:   $when"
  [ -z "$dirty" ] || echo "note:   the checkout had uncommitted changes under internal/"
  echo "copied: $PKGS; assets/guest/transparent.sh as guest/"
} > "$DST/UPSTREAM"

unformatted=$(gofmt -l "$DST")
[ -z "$unformatted" ] || { echo "not gofmt-formatted after the copy: $unformatted" >&2; exit 1; }
go build "./$DST/..."
go vet "./$DST/..."
echo "copied DevVM $commit ($when) to $DST; now: go test ./$DST/..."
