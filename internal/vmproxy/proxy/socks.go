package proxy

// SOCKS5 on the proxy's own port. A client that speaks SOCKS (ssh through ALL_PROXY, a database
// driver, git over ssh) connects to the same address as one that speaks HTTP: a SOCKS5 connection
// starts with the byte 5, which no HTTP request starts with. Its request, CONNECT to a host and a
// port, is handed to the HTTP server as the CONNECT request it means, so one code judges, limits,
// logs and carries both (handleConnect), its events marked ViaSOCKS.
//
// What it takes: version 5, the CONNECT command, a name (which the proxy resolves: "socks5h") or an
// address, and the proxy's user and password (RFC 1929) when the proxy has a password. Not BIND,
// not UDP, not GSSAPI.

import (
	"bufio"
	"bytes"
	"crypto/subtle"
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
	"sync"

	"github.com/ateam/internal/vmproxy/redact"
)

// ViaSOCKS is Event.Via for a connection asked for by SOCKS.
const ViaSOCKS = "socks"

// viaHeader marks the CONNECT request a SOCKS connection is handed on as. A client of the HTTP
// proxy may send it too: it changes one word of its own events, and nothing of how it is judged.
const viaHeader = "X-Proxy-Via"

// SOCKS5's numbers (RFC 1928, RFC 1929).
const (
	socksVersion     = 5
	socksNoAuth      = 0
	socksUserPass    = 2
	socksNoMethod    = 0xff
	socksConnect     = 1
	socksIPv4        = 1
	socksName        = 3
	socksIPv6        = 4
	socksOK          = 0
	socksFailure     = 1
	socksNotAllowed  = 2
	socksUnreachable = 4
	socksBadCommand  = 7
	socksBadAddress  = 8
	userPassVersion  = 1
)

// socksListener is the proxy's listener, each of its connections able to speak SOCKS5 or HTTP.
type socksListener struct {
	net.Listener
	s *server
}

// withSOCKS is ln, its connections taken as SOCKS5 when they start as SOCKS5 does, and as HTTP
// otherwise.
func (s *server) withSOCKS(ln net.Listener) net.Listener { return socksListener{ln, s} }

func (l socksListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	// Nothing is read here: the first read is the HTTP server's, in the connection's own
	// goroutine and under its deadline for a request's headers.
	return &socksConn{Conn: c, r: bufio.NewReader(c), s: l.s}, nil
}

// socksConn is a connection to the proxy. One that starts with SOCKS5's version is answered as
// SOCKS5, then reads as the CONNECT request its request means; the HTTP server's answer to that
// request is turned into SOCKS5's, and what follows passes as it is. Any other connection passes
// as it is from its first byte.
type socksConn struct {
	net.Conn
	r *bufio.Reader
	s *server
	// checked: the proxy's password was given already (a relay's connection), so SOCKS5 asks none.
	checked bool

	// Of the reading side: whether the first byte was looked at, and the CONNECT request still to
	// hand to the HTTP server.
	looked  bool
	request []byte

	// Of the writing side: the HTTP server's answer so far while it is awaited (reply nil
	// otherwise), and whether the client was refused, the rest of the answer being dropped.
	mu      sync.Mutex
	socks   bool
	reply   []byte
	refused bool
}

func (c *socksConn) Read(p []byte) (int, error) {
	if !c.looked {
		c.looked = true
		first, err := c.r.Peek(1)
		if err != nil {
			return 0, err
		}
		if first[0] == socksVersion {
			if err := c.greet(); err != nil {
				_ = c.Conn.Close()
				return 0, err
			}
		}
	}
	if len(c.request) > 0 {
		n := copy(p, c.request)
		c.request = c.request[n:]
		return n, nil
	}
	return c.r.Read(p)
}

// CloseWrite closes the writing side of the connection underneath, or the connection when it has
// none to close. The HTTP server needs it after an answer that ends the connection (a 407): it
// then waits for the client to read the answer, where a whole close may reset the connection.
func (c *socksConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return c.Conn.Close()
}

// greet answers a SOCKS5 client up to its request, which it leaves in c.request as a CONNECT
// request for the HTTP server. An error is a client that was answered no, or that isn't SOCKS5.
func (c *socksConn) greet() error {
	password := c.s.password
	if c.checked {
		password = redact.Secret{}
	}
	var head [2]byte
	if _, err := io.ReadFull(c.r, head[:]); err != nil {
		return err
	}
	methods := make([]byte, head[1])
	if _, err := io.ReadFull(c.r, methods); err != nil {
		return err
	}
	want := byte(socksUserPass)
	if password.Empty() && !bytes.Contains(methods, []byte{socksUserPass}) {
		want = socksNoAuth
	}
	if !bytes.Contains(methods, []byte{want}) {
		_, _ = c.Conn.Write([]byte{socksVersion, socksNoMethod})
		return errors.New("socks: the client offers no user and password")
	}
	if _, err := c.Conn.Write([]byte{socksVersion, want}); err != nil {
		return err
	}
	auth := ""
	if want == socksUserPass {
		user, pass, err := c.userPass()
		if err != nil {
			return err
		}
		ok := subtle.ConstantTimeCompare([]byte(user+":"+pass), []byte(ProxyUser+":"+password.Reveal())) == 1 //nolint:forbidigo // the password check itself
		if !password.Empty() && !ok {
			_, _ = c.Conn.Write([]byte{userPassVersion, 1})
			return errors.New("socks: not this proxy's user and password")
		}
		if _, err := c.Conn.Write([]byte{userPassVersion, 0}); err != nil {
			return err
		}
		// Handed on as the HTTP server checks it, which checks it again.
		auth = "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass)) + "\r\n"
	}
	target, code, err := c.target()
	if err != nil {
		c.answer(code)
		return err
	}
	c.mu.Lock()
	c.socks, c.reply = true, []byte{}
	c.mu.Unlock()
	c.request = []byte("CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n" + auth + viaHeader + ": " + ViaSOCKS + "\r\n\r\n")
	return nil
}

// userPass reads the client's user and password (RFC 1929).
func (c *socksConn) userPass() (user, pass string, err error) {
	field := func() (string, error) {
		n, err := c.r.ReadByte()
		if err != nil {
			return "", err
		}
		b := make([]byte, n)
		_, err = io.ReadFull(c.r, b)
		return string(b), err
	}
	v, err := c.r.ReadByte()
	if err != nil {
		return "", "", err
	}
	if v != userPassVersion {
		return "", "", fmt.Errorf("socks: user and password of version %d", v)
	}
	if user, err = field(); err != nil {
		return "", "", err
	}
	pass, err = field()
	return user, pass, err
}

// target reads the client's request and returns where it asks to connect, as host:port. With an
// error, code is SOCKS5's answer for it.
func (c *socksConn) target() (target string, code byte, err error) {
	var head [4]byte
	if _, err := io.ReadFull(c.r, head[:]); err != nil {
		return "", socksFailure, err
	}
	if head[0] != socksVersion {
		return "", socksFailure, fmt.Errorf("socks: a request of version %d", head[0])
	}
	var host string
	switch head[3] {
	case socksIPv4, socksIPv6:
		b := make([]byte, 4)
		if head[3] == socksIPv6 {
			b = make([]byte, 16)
		}
		if _, err := io.ReadFull(c.r, b); err != nil {
			return "", socksFailure, err
		}
		a, _ := netip.AddrFromSlice(b)
		host = a.Unmap().String()
	case socksName:
		n, err := c.r.ReadByte()
		if err != nil {
			return "", socksFailure, err
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(c.r, b); err != nil {
			return "", socksFailure, err
		}
		// It goes into a request line: a name is a name, or the connection is refused here.
		if host = strings.ToLower(string(b)); !HostOK(host) {
			return "", socksUnreachable, fmt.Errorf("socks: %q is not a host name", host)
		}
	default:
		return "", socksBadAddress, fmt.Errorf("socks: an address of type %d", head[3])
	}
	var port [2]byte
	if _, err := io.ReadFull(c.r, port[:]); err != nil {
		return "", socksFailure, err
	}
	if head[1] != socksConnect {
		return "", socksBadCommand, fmt.Errorf("socks: command %d: CONNECT is the one carried", head[1])
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port[:])))), socksOK, nil
}

// answer sends SOCKS5's answer to the client's request: code, and no address of the proxy's own.
func (c *socksConn) answer(code byte) {
	_, _ = c.Conn.Write([]byte{socksVersion, code, 0, socksIPv4, 0, 0, 0, 0, 0, 0})
}

// socksCode is SOCKS5's answer for the HTTP server's answer to a CONNECT: the tunnel is open, the
// proxy does not allow it (blocked, and a connection that failed, which the proxy answers alike:
// its log tells them apart), or it is refused for now.
func socksCode(status int) byte {
	switch status {
	case http.StatusOK:
		return socksOK
	case http.StatusForbidden:
		return socksNotAllowed
	}
	return socksFailure
}

func (c *socksConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case !c.socks:
		return c.Conn.Write(p)
	case c.refused:
		return len(p), nil
	case c.reply == nil:
		return c.Conn.Write(p)
	}
	// The HTTP server's answer to the CONNECT: its status line decides, its headers are dropped.
	c.reply = append(c.reply, p...)
	end := bytes.Index(c.reply, []byte("\r\n\r\n"))
	if end < 0 {
		if len(c.reply) > maxHeaderBytes {
			return 0, errors.New("socks: no end to the proxy's answer")
		}
		return len(p), nil
	}
	rest := c.reply[end+4:]
	code := socksCode(statusOf(c.reply))
	c.reply = nil
	c.answer(code)
	if code != socksOK {
		// SOCKS5 has no place for the page that says why: the proxy's log has it.
		c.refused = true
		_ = c.Conn.Close()
		return len(p), nil
	}
	if len(rest) > 0 {
		if _, err := c.Conn.Write(rest); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// statusOf is the status of an HTTP answer, 0 when its first line has none.
func statusOf(answer []byte) int {
	line, _, _ := bytes.Cut(answer, []byte("\r\n"))
	fields := bytes.Fields(line)
	if len(fields) < 2 {
		return 0
	}
	n, _ := strconv.Atoi(string(fields[1]))
	return n
}
