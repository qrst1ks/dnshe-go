package ddns

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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

func TestIsPublicIPv6(t *testing.T) {
	cases := map[string]bool{
		"2409:8a30:58a0:b2e0::1": true,  // 公网
		"2406:da14:19e3:5d00::1": true,  // 公网
		"fd07:b51a:cc66:1::3":    false, // ULA，IsGlobalUnicast 也会返回 true
		"fc00::1":                false, // ULA
		"fe80::1":                false, // 链路本地
		"::1":                    false, // 回环
		"ff02::1":                false, // 组播
		"192.168.1.1":            false, // IPv4
	}
	for input, want := range cases {
		if got := isPublicIPv6(net.ParseIP(input)); got != want {
			t.Errorf("isPublicIPv6(%q) = %v, want %v", input, got, want)
		}
	}
	if isPublicIPv6(nil) {
		t.Error("isPublicIPv6(nil) 应为 false")
	}
}

// 环境里配了代理时，IP 探测客户端仍应直连。
func TestIPClientIgnoresProxyEnv(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("2001:db8::42\n"))
	}))
	defer server.Close()

	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")

	resp, err := ipv6HTTPClient().Get(server.URL)
	if err != nil {
		t.Fatalf("IP 探测应直连成功，实际报错: %v", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if got := ExtractIPv6(string(body)); got != "2001:db8::42" {
		t.Fatalf("body 解析 = %q", got)
	}
}

// 双栈 NAT 出口会随机返回 IPv4，探测必须重试到拿到 IPv6 为止。
func TestResolveFromURLsRetriesOnIPv4Response(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls < 3 {
			_, _ = w.Write([]byte("203.0.113.9\n"))
			return
		}
		_, _ = w.Write([]byte("2001:db8::42\n"))
	}))
	defer server.Close()

	ip, err := resolveFromURLs(context.Background(), []string{server.URL})
	if err != nil {
		t.Fatalf("重试后应成功，实际报错: %v", err)
	}
	if ip != "2001:db8::42" {
		t.Fatalf("IP = %q, want 2001:db8::42", ip)
	}
	if calls != 3 {
		t.Fatalf("请求次数 = %d, want 3", calls)
	}
}

func TestResolveFromURLsGivesUpAfterAttempts(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = w.Write([]byte("203.0.113.9\n"))
	}))
	defer server.Close()

	if _, err := resolveFromURLs(context.Background(), []string{server.URL}); err == nil {
		t.Fatal("持续返回 IPv4 时应报错")
	}
	if calls != urlResolveAttempts {
		t.Fatalf("请求次数 = %d, want %d", calls, urlResolveAttempts)
	}
}

func TestResolveFromURLsNoRetryOnClientError(t *testing.T) {
	var calls int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		http.Error(w, "bad request", http.StatusBadRequest)
	}))
	defer server.Close()

	if _, err := resolveFromURLs(context.Background(), []string{server.URL}); err == nil {
		t.Fatal("4xx 应报错")
	}
	if calls != 1 {
		t.Fatalf("4xx 不应重试，请求次数 = %d", calls)
	}
}

// 出口地址在连接建立时决定，keep-alive 复用会让重试一直拿到同一个出口。
func TestResolveFromURLsClosesConnection(t *testing.T) {
	var sawClose bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawClose = r.Close
		_, _ = w.Write([]byte("2001:db8::42\n"))
	}))
	defer server.Close()

	if _, err := resolveFromURLs(context.Background(), []string{server.URL}); err != nil {
		t.Fatal(err)
	}
	if !sawClose {
		t.Fatal("探测请求应设置 Connection: close，避免重试复用同一出口")
	}
}
