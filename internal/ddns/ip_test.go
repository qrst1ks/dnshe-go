package ddns

import (
	"context"
	"net"
	"testing"
	"time"
)

func TestExtractIPv6(t *testing.T) {
	if got := ExtractIPv6("addr 2001:db8::42 ok"); got != "2001:db8::42" {
		t.Fatalf("ipv6 = %q", got)
	}
	if got := ExtractIPv6("203.0.113.7"); got != "" {
		t.Fatalf("non-IPv6 address should be ignored, got %q", got)
	}
	if got := ExtractIPv6("::ffff:192.168.1.2"); got != "" {
		t.Fatalf("mapped ipv6 should be ignored, got %q", got)
	}
}

func TestNetworkForAddr(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:7890":         "tcp", // HTTP 代理通常监听 IPv4 回环
		"192.168.1.10:8080":      "tcp",
		"[::1]:7890":             "tcp6",
		"[2001:db8::1]:443":      "tcp6",
		"ipv6.icanhazip.com:443": "tcp6",
		"example.com:443":        "tcp6",
	}
	for addr, want := range cases {
		if got := networkForAddr(addr); got != want {
			t.Errorf("networkForAddr(%q) = %q, want %q", addr, got, want)
		}
	}
}

// 修复前这里会失败：tcp6 拨 127.0.0.1 报 "no suitable address found"，
// 导致挂了 HTTP 代理的机器永远探测不到 IPv6。
func TestDialIPv6PreferredConnectsToIPv4Literal(t *testing.T) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skipf("listen tcp4: %v", err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err == nil {
			_ = conn.Close()
		}
	}()

	dial := dialIPv6Preferred(&net.Dialer{Timeout: 2 * time.Second})
	conn, err := dial(context.Background(), "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial %s: %v", ln.Addr(), err)
	}
	_ = conn.Close()
}

func TestExtractIPv6HandlesPunctuation(t *testing.T) {
	cases := map[string]string{
		"your ip is 2001:db8::42.":           "2001:db8::42",
		"addr=2001:db8::42;":                 "2001:db8::42",
		"[2001:db8::42]:443":                 "2001:db8::42",
		"2001:db8::42\n":                     "2001:db8::42",
		"IPv6: 2408:8207:1234:5678::1 (eth)": "2408:8207:1234:5678::1",
	}
	for input, want := range cases {
		if got := ExtractIPv6(input); got != want {
			t.Errorf("ExtractIPv6(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestExtractIPv6SkipsUnusableAddresses(t *testing.T) {
	cases := []string{
		"fe80::1",            // link-local 不能写进 DNS
		"::1",                // 回环
		"ff02::1",            // 组播
		"::ffff:192.168.1.2", // v4-mapped
		"192.0.2.10",         // IPv4
	}
	for _, input := range cases {
		if got := ExtractIPv6(input); got != "" {
			t.Errorf("ExtractIPv6(%q) = %q, want empty", input, got)
		}
	}
	// 文本里同时有 link-local 和公网地址时，应取公网那个。
	if got := ExtractIPv6("fe80::1 then 2001:db8::9"); got != "2001:db8::9" {
		t.Errorf("got %q, want 2001:db8::9", got)
	}
}

func TestMaskIP(t *testing.T) {
	cases := map[string]string{
		"":                                 "-",
		"2408:8207::1":                     "2408:8207:****",
		"2408:8207:1234:5678:abcd:ef01::9": "2408:8207:****",
		"2001:db8:0:0:0:0:0:1":             "2001:db8:****",
		"1.2.3.4":                          "1.2.***.***",
		"not-an-ip":                        "not-an-ip",
	}
	for input, want := range cases {
		if got := maskIP(input); got != want {
			t.Errorf("maskIP(%q) = %q, want %q", input, got, want)
		}
	}
}
