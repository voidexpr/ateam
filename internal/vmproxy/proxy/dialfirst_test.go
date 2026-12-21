package proxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestByFamily(t *testing.T) {
	parse := func(s string) []netip.Addr {
		var out []netip.Addr
		for _, a := range strings.Fields(s) {
			out = append(out, netip.MustParseAddr(a))
		}
		return out
	}
	for in, want := range map[string]string{
		"2001:db8::1 2001:db8::2 2001:db8::3 192.0.2.1 192.0.2.2": "2001:db8::1 192.0.2.1 2001:db8::2 192.0.2.2 2001:db8::3",
		"192.0.2.1 2001:db8::1":                                   "192.0.2.1 2001:db8::1",
		"192.0.2.1 192.0.2.2":                                     "192.0.2.1 192.0.2.2",
	} {
		if got := byFamily(parse(in)); !slices.Equal(got, parse(want)) {
			t.Errorf("byFamily(%s) = %v, want %s", in, got, want)
		}
	}
}

// IPv6 addresses that never answer do not hold back the IPv4 address after
// them: it is tried beside them, and its connection is the one returned.
func TestDialFirstPastAddressesThatDoNotAnswer(t *testing.T) {
	var mu sync.Mutex
	var closed []string
	e := &egress{connect: func(ctx context.Context, _, address string) (net.Conn, error) {
		if strings.HasPrefix(address, "[") {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		here, there := net.Pipe()
		_ = there.Close()
		return &closeNoted{Conn: here, note: func() { mu.Lock(); closed = append(closed, address); mu.Unlock() }}, nil
	}}
	addrs := byFamily([]netip.Addr{
		netip.MustParseAddr("2001:db8::1"), netip.MustParseAddr("2001:db8::2"), netip.MustParseAddr("192.0.2.1"),
	})
	start := time.Now()
	c, err := e.dialFirst(context.Background(), addrs, 443)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Errorf("took %s: the IPv4 address waited for the others", took)
	}
	mu.Lock()
	wasClosed := slices.Clone(closed)
	mu.Unlock()
	if len(wasClosed) != 0 {
		t.Errorf("the connection returned was closed: %v", wasClosed)
	}
	_ = c.Close()
}

func TestDialFirstWhenAllFail(t *testing.T) {
	refused := errors.New("refused")
	e := &egress{connect: func(context.Context, string, string) (net.Conn, error) { return nil, refused }}
	addrs := []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("192.0.2.2")}
	if _, err := e.dialFirst(context.Background(), addrs, 443); !errors.Is(err, refused) {
		t.Errorf("err = %v", err)
	}
}

type closeNoted struct {
	net.Conn
	note func()
}

func (c *closeNoted) Close() error { c.note(); return c.Conn.Close() }
