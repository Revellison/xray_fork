package internet

import (
	"bytes"
	"context"
	"io"
	gonet "net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pires/go-proxyproto"
)

func TestProxyProtocolPolicy(t *testing.T) {
	tcp := func(ip string) gonet.Addr { return &gonet.TCPAddr{IP: gonet.ParseIP(ip), Port: 1234} }
	const list = " 203.0.113.10, 10.1.2.3/8,2001:db8::/32 ,2001:4860::8888"
	const garbage = "nonsense,1.2.3.4/99,300.1.1.1,,/,::ffff:0:0/90,203.0.113.10"

	for _, tc := range []struct {
		name string
		env  string
		peer gonet.Addr
		want proxyproto.Policy
	}{
		{"unset", "", tcp("198.51.100.1"), proxyproto.REQUIRE},
		{"only separators", " , ,", tcp("198.51.100.1"), proxyproto.REQUIRE},
		{"single IPv4", list, tcp("203.0.113.10"), proxyproto.REQUIRE},
		{"next to single IPv4", list, tcp("203.0.113.11"), proxyproto.SKIP},
		{"IPv4 CIDR", list, tcp("10.200.0.1"), proxyproto.REQUIRE},
		{"outside IPv4 CIDR", list, tcp("11.0.0.1"), proxyproto.SKIP},
		{"IPv6 CIDR", list, tcp("2001:db8:1::5"), proxyproto.REQUIRE},
		{"single IPv6", list, tcp("2001:4860::8888"), proxyproto.REQUIRE},
		{"outside IPv6", list, tcp("2001:db9::1"), proxyproto.SKIP},
		{"mapped peer, plain entry", list, &gonet.TCPAddr{IP: gonet.IPv4(203, 0, 113, 10).To16()}, proxyproto.REQUIRE},
		{"4-byte peer, mapped entry", "::ffff:203.0.113.10", &gonet.TCPAddr{IP: gonet.IPv4(203, 0, 113, 10).To4()}, proxyproto.REQUIRE},
		{"mapped CIDR entry", "::ffff:10.0.0.0/104", tcp("10.9.9.9"), proxyproto.REQUIRE},
		{"outside mapped CIDR entry", "::ffff:10.0.0.0/104", tcp("11.9.9.9"), proxyproto.SKIP},
		{"link-local peer with zone", "fe80::/10", &gonet.TCPAddr{IP: gonet.ParseIP("fe80::1"), Zone: "eth0"}, proxyproto.REQUIRE},
		{"valid entry among garbage", garbage, tcp("203.0.113.10"), proxyproto.REQUIRE},
		{"untrusted peer, garbage", garbage, tcp("1.2.3.4"), proxyproto.SKIP},
		{"nothing but garbage trusts nobody", "nonsense", tcp("1.2.3.4"), proxyproto.SKIP},
		{"unix socket", list, &gonet.UnixAddr{Name: "@x", Net: "unix"}, proxyproto.REQUIRE},
		{"nil address", list, nil, proxyproto.REQUIRE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseProxyProtocolTrust(tc.env).policy(proxyproto.ConnPolicyOptions{Upstream: tc.peer})
			if err != nil || got != tc.want {
				t.Fatalf("policy = %v, %v; want %v", got, err, tc.want)
			}
		})
	}
}

// ppListen opens a system listener with acceptProxyProtocol, as inbounds do, and makes
// it read the environment afresh.
func ppListen(t *testing.T, trusted string) gonet.Listener {
	t.Helper()
	t.Setenv(ProxyProtocolTrustedEnv, trusted)
	proxyProtocolTrustOnce = sync.Once{}
	t.Cleanup(func() { proxyProtocolTrustOnce = sync.Once{} })

	l, err := ListenSystem(context.Background(), &gonet.TCPAddr{IP: gonet.IPv4(127, 0, 0, 1)}, &SocketConfig{AcceptProxyProtocol: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return l
}

// ppExchange connects from the given local IP and sends payload. It returns what the
// server sees: the remote IP, the data and the read error.
func ppExchange(t *testing.T, l gonet.Listener, from string, payload []byte) (string, []byte, error) {
	t.Helper()
	dialer := gonet.Dialer{LocalAddr: &gonet.TCPAddr{IP: gonet.ParseIP(from)}, Timeout: 5 * time.Second}
	client, err := dialer.Dial("tcp", l.Addr().String())
	if err != nil {
		if from != "127.0.0.1" { // macOS only has 127.0.0.1 on the loopback
			t.Skipf("cannot use %s as a source address: %v", from, err)
		}
		t.Fatal(err)
	}
	defer client.Close()
	server, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	if _, err := client.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := client.(*gonet.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}

	if err := server.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(server)
	host, _, err := gonet.SplitHostPort(server.RemoteAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	return host, data, readErr
}

func TestProxyProtocolListener(t *testing.T) {
	const loopback, other, claimed = "127.0.0.1", "127.0.0.2", "198.51.100.77"
	body := []byte("hello, this is ordinary client data")

	for name, version := range map[string]byte{"v1": 1, "v2": 2} {
		header, err := proxyproto.HeaderProxyFromAddrs(version,
			&gonet.TCPAddr{IP: gonet.ParseIP(claimed), Port: 5555},
			&gonet.TCPAddr{IP: gonet.ParseIP("192.0.2.1"), Port: 443}).Format()
		if err != nil {
			t.Fatal(err)
		}
		withHeader := append(bytes.Clone(header), body...)

		checkDirect := func(t *testing.T, l gonet.Listener, from string) {
			for _, payload := range [][]byte{body, withHeader} {
				ip, data, err := ppExchange(t, l, from, payload)
				if err != nil || ip != from || !bytes.Equal(data, payload) {
					t.Fatalf("sent %q: ip=%s data=%q err=%v", payload, ip, data, err)
				}
			}
		}

		t.Run(name, func(t *testing.T) {
			l := ppListen(t, loopback)
			t.Run("trusted with header", func(t *testing.T) {
				ip, data, err := ppExchange(t, l, loopback, withHeader)
				if err != nil || ip != claimed || !bytes.Equal(data, body) {
					t.Fatalf("ip=%s data=%q err=%v", ip, data, err)
				}
			})
			t.Run("trusted without header is rejected", func(t *testing.T) {
				ip, data, err := ppExchange(t, l, loopback, body)
				if err == nil || !strings.Contains(err.Error(), "proxyproto") || len(data) != 0 || ip != loopback {
					t.Fatalf("ip=%s data=%q err=%v", ip, data, err)
				}
			})
			t.Run("direct on the same listener, plain and forged header", func(t *testing.T) {
				checkDirect(t, l, other)
			})
		})
		// The same check without a second loopback address, so that it runs everywhere.
		t.Run(name+" direct, plain and forged header", func(t *testing.T) {
			checkDirect(t, ppListen(t, "203.0.113.10"), loopback)
		})
	}

	t.Run("variable unset requires the header from everyone", func(t *testing.T) {
		l := ppListen(t, "")
		if _, data, err := ppExchange(t, l, loopback, body); err == nil || len(data) != 0 {
			t.Fatalf("data=%q err=%v", data, err)
		}
	})
}
