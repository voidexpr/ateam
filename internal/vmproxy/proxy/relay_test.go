package proxy

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// relayDial opens a relay's connection to the proxy at addr: a CONNECT to RelayHost with the
// password "k3y", as the VM's listener sends it. What a tool sends follows on the connection.
func relayDial(t *testing.T, addr string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
	must(t, err)
	t.Cleanup(func() { _ = c.Close() })
	_ = c.SetDeadline(time.Now().Add(20 * time.Second))
	// HTTP/1.0 and no Host, as socat writes it.
	fmt.Fprintf(c, "CONNECT %s:61078 HTTP/1.0\r\nProxy-Authorization: Basic %s\r\n\r\n", RelayHost,
		base64.StdEncoding.EncodeToString([]byte(ProxyUser+":k3y")))
	r := bufio.NewReader(c)
	resp, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	must(t, err)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the relay's CONNECT: %d", resp.StatusCode)
	}
	return c, r
}

// A tool that sends no password, through a VM's relay: plain HTTP and CONNECT are judged by the
// VM's list, a listed host answers and another gets the proxy's 403, never a 407.
func TestRelayHTTP(t *testing.T) {
	t.Parallel()
	s, events, addr := socksProxy(t)
	far := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "far") }))
	t.Cleanup(far.Close)
	farAddr := far.Listener.Addr().String()
	s.egress.pol = writePolicy(t, farAddr+"\n")

	// Two requests on one connection: the relay's connection is kept open as a proxy's is.
	c, r := relayDial(t, addr)
	for _, tc := range []struct {
		url  string
		want int
	}{{"http://" + farAddr + "/", http.StatusOK}, {"http://not-listed.example/", http.StatusForbidden}} {
		fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: x\r\n\r\n", tc.url)
		resp, err := http.ReadResponse(r, nil)
		must(t, err)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("GET %s through the relay: %d, want %d (%s)", tc.url, resp.StatusCode, tc.want, body)
		}
		if tc.want == http.StatusOK && string(body) != "far" {
			t.Errorf("the far end's answer: %q", body)
		}
	}

	c, r = relayDial(t, addr)
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", farAddr, farAddr)
	resp, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	must(t, err)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("CONNECT to a listed host through the relay: %d", resp.StatusCode)
	}
	fmt.Fprintf(c, "GET / HTTP/1.0\r\n\r\n")
	if resp, err = http.ReadResponse(r, nil); err != nil {
		t.Fatalf("through the tunnel: %v", err)
	}
	if body, _ := io.ReadAll(resp.Body); string(body) != "far" {
		t.Errorf("through the tunnel: %q", body)
	}

	for _, target := range []string{"not-listed.example:443", RelayHost + ":61078"} {
		c, r = relayDial(t, addr)
		fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
		resp, err = http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
		must(t, err)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("CONNECT %s through the relay: %d, want 403", target, resp.StatusCode)
		}
	}
	var block bool
	for _, e := range eventsOf(events) {
		block = block || (e.Event == "blocked" && e.Host == "not-listed.example" && e.Port == 443)
	}
	if !block {
		t.Errorf("a block through the relay is not in the events: %+v", eventsOf(events))
	}
}

// SOCKS5 through a VM's relay asks no user and password: a client that offers none is taken, and
// one that sends any is too.
func TestRelaySOCKS(t *testing.T) {
	t.Parallel()
	s, events, addr := socksProxy(t)
	ln, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	must(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = io.WriteString(c, "far\n")
			_ = c.Close()
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port
	s.egress.pol = writePolicy(t, "127.0.0.1:"+strconv.Itoa(port)+"\n")

	for _, hello := range [][]byte{{5, 1, 0}, append([]byte{5, 2, 0, 2, 1, 1, 'u', 1}, 'p')} {
		c, r := relayDial(t, addr)
		_, _ = c.Write(hello)
		var method [2]byte
		_, err := io.ReadFull(r, method[:])
		must(t, err)
		if method[1] == socksUserPass {
			var status [2]byte
			if _, err := io.ReadFull(r, status[:]); err != nil || status[1] != 0 {
				t.Fatalf("a user and password through the relay: %v, %v", status, err)
			}
		} else if method != [2]byte{5, socksNoAuth} {
			t.Fatalf("a client with nothing to offer, through the relay: %v", method)
		}
		_, _ = c.Write([]byte{5, socksConnect, 0, 1, 127, 0, 0, 1, byte(port >> 8), byte(port)})
		var answer [10]byte
		if _, err := io.ReadFull(r, answer[:]); err != nil || answer[1] != socksOK {
			t.Fatalf("a listed address by SOCKS through the relay: %v, %v", answer, err)
		}
		if line, _ := r.ReadString('\n'); line != "far\n" {
			t.Errorf("the far end through the relay: %q", line)
		}
	}

	c, r := relayDial(t, addr)
	_, _ = c.Write([]byte{5, 1, 0})
	var method [2]byte
	_, err = io.ReadFull(r, method[:])
	must(t, err)
	host := "not-listed.example"
	_, _ = c.Write(append(append([]byte{5, socksConnect, 0, 3, byte(len(host))}, host...), 0, 22))
	var answer [10]byte
	if _, err := io.ReadFull(r, answer[:]); err != nil || answer[1] != socksNotAllowed {
		t.Errorf("a host on no list by SOCKS through the relay: %v, %v", answer, err)
	}
	var block bool
	for _, e := range eventsOf(events) {
		block = block || (e.Event == "blocked" && e.Host == host && e.Port == 22 && e.Via == ViaSOCKS)
	}
	if !block {
		t.Errorf("events: %+v", eventsOf(events))
	}
}

// The relay's target without the password is refused as anything is: the password stays on the
// proxy's listener. Neither is it reached by a request that is no CONNECT.
func TestRelayNeedsPassword(t *testing.T) {
	t.Parallel()
	_, _, addr := socksProxy(t)
	auth := "Proxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(ProxyUser+":k3y")) + "\r\n"
	for _, tc := range []struct {
		request string
		want    int
	}{
		{"CONNECT " + RelayHost + ":61078 HTTP/1.1\r\nHost: " + RelayHost + ":61078\r\n\r\n", http.StatusProxyAuthRequired},
		{"CONNECT " + RelayHost + ":61078 HTTP/1.1\r\nHost: x\r\nProxy-Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte(ProxyUser+":other")) + "\r\n\r\n", http.StatusProxyAuthRequired},
		{"GET http://" + RelayHost + "/ HTTP/1.1\r\nHost: " + RelayHost + "\r\n" + auth + "\r\n", http.StatusForbidden},
	} {
		c, err := new(net.Dialer).DialContext(t.Context(), "tcp", addr)
		must(t, err)
		_ = c.SetDeadline(time.Now().Add(20 * time.Second))
		_, _ = io.WriteString(c, tc.request)
		resp, err := http.ReadResponse(bufio.NewReader(c), &http.Request{Method: strings.Fields(tc.request)[0]})
		must(t, err)
		_ = resp.Body.Close()
		_ = c.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("%q: %d, want %d", strings.SplitN(tc.request, "\r\n", 2)[0], resp.StatusCode, tc.want)
		}
	}
}
