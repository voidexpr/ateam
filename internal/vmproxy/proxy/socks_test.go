package proxy

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ateam/internal/vmproxy/redact"
)

// socksProxy is a proxy with the password "k3y", served as the proxy serves itself: SOCKS5 and
// HTTP on one port. It returns the proxy, its events and its address.
func socksProxy(t *testing.T) (*server, *syncBuffer, string) {
	t.Helper()
	s := testServer(t, Config{Password: redact.NewSecret("k3y")}, "")
	events := &syncBuffer{}
	s.events.out = events
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	must(t, err)
	srv := httpServer(s)
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = srv.Serve(s.conns.track(s.withSOCKS(ln)))
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		s.closeConns()
		<-served
	})
	return s, events, ln.Addr().String()
}

// socksDial opens a connection to the proxy at addr and offers SOCKS5 with a user and a password.
// It returns the connection once the proxy took them, or the proxy's answer to them.
func socksDial(t *testing.T, addr, user, pass string) (net.Conn, byte) {
	t.Helper()
	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
	must(t, err)
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	_, err = c.Write([]byte{5, 1, 2})
	must(t, err)
	var method [2]byte
	_, err = io.ReadFull(c, method[:])
	must(t, err)
	if method != [2]byte{5, 2} {
		t.Fatalf("the method the proxy chose: %v", method)
	}
	hello := append([]byte{1, byte(len(user))}, user...)
	hello = append(append(hello, byte(len(pass))), pass...)
	_, err = c.Write(hello)
	must(t, err)
	var status [2]byte
	_, err = io.ReadFull(c, status[:])
	must(t, err)
	return c, status[1]
}

// socksAsk sends SOCKS5's request on c, cmd to host:port (a name, or an IPv4 address), and returns
// the code of the proxy's answer.
func socksAsk(t *testing.T, c net.Conn, cmd byte, host string, port int) byte {
	t.Helper()
	req := []byte{5, cmd, 0}
	if ip := net.ParseIP(host).To4(); ip != nil {
		req = append(append(req, 1), ip...)
	} else {
		req = append(append(req, 3, byte(len(host))), host...)
	}
	req = binary.BigEndian.AppendUint16(req, uint16(port))
	_, err := c.Write(req)
	must(t, err)
	var answer [10]byte
	if _, err := io.ReadFull(c, answer[:]); err != nil {
		t.Fatalf("the proxy's answer: %v", err)
	}
	if answer[0] != 5 || answer[3] != 1 {
		t.Fatalf("the proxy's answer: %v", answer)
	}
	return answer[1]
}

// A SOCKS5 client on the proxy's port, with the proxy's user and password: a host the policy
// allows is carried, its event marked as asked by SOCKS, and one it doesn't allow is answered "not
// allowed" and logged as any other block.
func TestSOCKSConnect(t *testing.T) {
	t.Parallel()
	s, events, addr := socksProxy(t)
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = c.Close() }()
		// The far end speaks first, as ssh's server does.
		_, _ = io.WriteString(c, "SSH-2.0-far\r\n")
		b := make([]byte, 2)
		if _, err := io.ReadFull(c, b); err == nil {
			_, _ = c.Write(append([]byte("got:"), b...))
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	s.egress.pol = writePolicy(t, "127.0.0.1:"+strconv.Itoa(port)+"\n")

	c, auth := socksDial(t, addr, ProxyUser, "k3y")
	if auth != 0 {
		t.Fatalf("the proxy's own user and password were refused: %d", auth)
	}
	if code := socksAsk(t, c, socksConnect, "127.0.0.1", port); code != socksOK {
		t.Fatalf("an allowed address: code %d", code)
	}
	greeting := make([]byte, len("SSH-2.0-far\r\n"))
	if _, err := io.ReadFull(c, greeting); err != nil || string(greeting) != "SSH-2.0-far\r\n" {
		t.Fatalf("the far end's greeting: %q, %v", greeting, err)
	}
	_, _ = c.Write([]byte("hi"))
	answer := make([]byte, len("got:hi"))
	if _, err := io.ReadFull(c, answer); err != nil || string(answer) != "got:hi" {
		t.Errorf("the far end's answer: %q, %v", answer, err)
	}

	blocked, _ := socksDial(t, addr, ProxyUser, "k3y")
	if code := socksAsk(t, blocked, socksConnect, "Not-Listed.example", 22); code != socksNotAllowed {
		t.Errorf("a host on no list: code %d", code)
	}
	// Nothing follows the answer: the page that says why is the HTTP client's.
	if rest, _ := io.ReadAll(blocked); len(rest) != 0 {
		t.Errorf("after a refusal: %q", rest)
	}
	var tunnel, block bool
	for _, e := range eventsOf(events) {
		tunnel = tunnel || (e.Event == "tunnel" && e.Port == port && e.Via == ViaSOCKS)
		block = block || (e.Event == "blocked" && e.Host == "not-listed.example" && e.Port == 22 && e.Via == ViaSOCKS)
	}
	if !tunnel || !block {
		t.Errorf("events: tunnel by SOCKS %v, block by SOCKS %v: %+v", tunnel, block, eventsOf(events))
	}
}

// What the proxy refuses of SOCKS5: another user or password, a client that offers none, a
// command that isn't CONNECT, a name that isn't one.
func TestSOCKSRefuses(t *testing.T) {
	t.Parallel()
	_, _, addr := socksProxy(t)
	for _, c := range []struct{ user, pass string }{{ProxyUser, "other"}, {"other", "k3y"}, {"", ""}} {
		if _, auth := socksDial(t, addr, c.user, c.pass); auth == 0 {
			t.Errorf("user %q, password %q: taken", c.user, c.pass)
		}
	}
	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
	must(t, err)
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	_, _ = c.Write([]byte{5, 1, 0})
	var method [2]byte
	if _, err := io.ReadFull(c, method[:]); err != nil || method != [2]byte{5, 0xff} {
		t.Errorf("a client with no user and password to offer: %v, %v", method, err)
	}
	bind, _ := socksDial(t, addr, ProxyUser, "k3y")
	if code := socksAsk(t, bind, 2, "example.com", 22); code != socksBadCommand {
		t.Errorf("BIND: code %d", code)
	}
	name, _ := socksDial(t, addr, ProxyUser, "k3y")
	if code := socksAsk(t, name, socksConnect, "a b\r\nHost: x", 22); code != socksUnreachable {
		t.Errorf("a name with a line break: code %d", code)
	}
}

// The same port still takes HTTP: a CONNECT with the proxy's password, and one without.
func TestSOCKSPortTakesHTTP(t *testing.T) {
	t.Parallel()
	_, _, addr := socksProxy(t)
	for auth, want := range map[string]int{
		"Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(ProxyUser+":k3y")) + "\r\n": http.StatusForbidden,
		"": http.StatusProxyAuthRequired,
	} {
		c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
		must(t, err)
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		fmt.Fprintf(c, "CONNECT not-listed.example:443 HTTP/1.1\r\nHost: not-listed.example:443\r\n%s\r\n", auth)
		resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: http.MethodConnect})
		must(t, err)
		_ = resp.Body.Close()
		_ = c.Close()
		if resp.StatusCode != want {
			t.Errorf("CONNECT with %q: %d, want %d", auth, resp.StatusCode, want)
		}
	}
}

// A name that resolves to an internal address is not carried there, whether or not a rule names
// the address: the address is reached as itself. Its refusal says why, and what to write.
func TestNameToInternalAddress(t *testing.T) {
	t.Parallel()
	s := testServer(t, Config{}, "db.test:5432\n10.0.0.5:5432\n127.0.0.1:5432\n")
	s.egress.namesToInternal = false
	s.egress.lookup = func(_ context.Context, _, host string) ([]netip.Addr, error) {
		return map[string][]netip.Addr{
			"db.test":    {netip.MustParseAddr("10.0.0.5")},
			"local.test": {netip.MustParseAddr("127.0.0.1")},
			"mixed.test": {netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("93.184.216.34")},
		}[strings.TrimSuffix(host, ".")], nil
	}
	for _, name := range []string{"db.test", "local.test"} {
		if got, err := s.egress.resolve(t.Context(), name, 5432); !errors.Is(err, errFloor) {
			t.Errorf("%s, whose address is listed: %v, %v", name, got, err)
		}
	}
	// Of a name's addresses, the internal ones are left out.
	if got, err := s.egress.resolve(t.Context(), "mixed.test", 5432); err != nil || len(got) != 1 || got[0].String() != "93.184.216.34" {
		t.Errorf("a name with an internal and a public address: %v, %v", got, err)
	}
	// Sent through a company proxy, which may connect to any of them, such a name is refused too.
	for _, name := range []string{"db.test", "local.test", "mixed.test"} {
		if err := s.egress.floorUpstream(t.Context(), name, 5432); !errors.Is(err, errFloor) {
			t.Errorf("%s, through an upstream: %v", name, err)
		}
	}
	// The addresses themselves, listed, are reached.
	for _, addr := range []string{"10.0.0.5", "127.0.0.1"} {
		if got, err := s.egress.resolve(t.Context(), addr, 5432); err != nil || len(got) != 1 {
			t.Errorf("%s, listed: %v, %v", addr, got, err)
		}
	}
	if why, _ := s.egress.floorCheck(t.Context(), "db.test", 5432, false); !strings.Contains(why, "a name is never carried there") || !strings.Contains(why, "list the address itself") {
		t.Errorf("the refusal's reason: %q", why)
	}
}

// An accepted connection keeps its half-close: the HTTP server closes the writing side after an
// answer that ends the connection (a 407), then waits for the client to read it. A connection
// closed whole there may reset before the client has the answer.
func TestSOCKSListenerHalfClose(t *testing.T) {
	t.Parallel()
	s := testServer(t, Config{}, "")
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	client, err := new(net.Dialer).DialContext(t.Context(), "tcp", ln.Addr().String())
	must(t, err)
	t.Cleanup(func() { _ = client.Close() })
	accepted, err := s.conns.track(s.withSOCKS(ln)).Accept()
	must(t, err)
	t.Cleanup(func() { _ = accepted.Close() })
	_ = accepted.SetDeadline(time.Now().Add(20 * time.Second))

	closeWrite(accepted)
	_, err = io.WriteString(client, "GET")
	must(t, err)
	b := make([]byte, 3)
	if _, err := io.ReadFull(accepted, b); err != nil || string(b) != "GET" {
		t.Errorf("reading after the writing side closed: %q, %v", b, err)
	}
}
