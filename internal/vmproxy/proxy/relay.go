package proxy

// The relay: tools that are told a proxy and send no password (a browser takes a proxy's host and
// port from the variables and drops the rest). In a VM, a listener on the VM's own loopback, which
// the variables name, opens for each of its connections an ordinary CONNECT to the reserved target,
// RelayHost, with the VM's password, and passes the tool's bytes. What follows that CONNECT is a
// proxy connection of its own, whose password was checked: HTTP requests in absolute form, CONNECT,
// SOCKS5. It is judged, limited and logged as one on the proxy's own port.

import (
	"net/http"
	"time"
)

// RelayHost is the CONNECT target of a VM's relay: under ProxyDomain, which no rule, link or
// resolver ever sees. Its port says nothing.
const RelayHost = "relay." + ProxyDomain

// relayed reports whether r is a CONNECT to RelayHost.
func relayed(r *http.Request) bool {
	if r.Method != http.MethodConnect {
		return false
	}
	host, _ := splitHostPort(r.Host, 443)
	return host == RelayHost
}

// relay takes a CONNECT to RelayHost, which carried the password: it answers 200, then serves what
// follows as the proxy's listener serves a connection (withSOCKS, serve), with no password asked
// again. It holds none of the CONNECT slots itself: each CONNECT inside takes its own. RelayHost
// inside is refused as any name under ProxyDomain is (reservedRefusal).
func (s *server) relay(w http.ResponseWriter) {
	c, err := hijack(w)
	if err != nil {
		return
	}
	defer func() { _ = c.Close() }()
	serveOne(&socksConn{Conn: c.Conn, r: c.r, s: s, checked: true}, http.HandlerFunc(s.serve),
		connServing{header: 30 * time.Second, idle: idleTimeout}, s.log)
}
