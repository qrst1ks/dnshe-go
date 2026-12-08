package ddns

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/config"
)

func ResolveIPv6(ctx context.Context, cfg config.IPConfig) (string, error) {
	cfg.Normalize()
	switch cfg.Source {
	case "url":
		return resolveFromURLs(ctx, cfg.URLs)
	case "interface":
		return resolveFromInterface(cfg.Interface)
	case "cmd":
		return resolveFromCommand(ctx, cfg.Command)
	default:
		return "", fmt.Errorf("unknown IP source: %s", cfg.Source)
	}
}

// urlResolveAttempts 是单个探测端点的最大尝试次数。
// 在 OrbStack 这类双栈 NAT 环境里，同一端点会随机从 IPv4 或 IPv6 出口发出，
// 回显服务因此可能返回 IPv4；重试几次即可拿到 IPv6，而不必改探测客户端。
const urlResolveAttempts = 5

// urlResolveRetryBase 是重试的基础退避间隔，第 n 次重试等待 n 倍该值。
const urlResolveRetryBase = 120 * time.Millisecond

func resolveFromURLs(ctx context.Context, urls []string) (string, error) {
	if len(urls) == 0 {
		return "", errors.New("no IP URL configured")
	}
	client := ipv6HTTPClient()
	var lastErr error
	for _, endpoint := range urls {
		ip, err := resolveOneURL(ctx, client, endpoint)
		if err == nil && ip != "" {
			return ip, nil
		}
		if err != nil {
			lastErr = err
		} else {
			lastErr = fmt.Errorf("no IPv6 address in response from %s", endpoint)
		}
	}
	if lastErr == nil {
		lastErr = errors.New("failed to resolve IP")
	}
	return "", lastErr
}

func resolveOneURL(ctx context.Context, client *http.Client, endpoint string) (string, error) {
	var lastErr error
	for attempt := 0; attempt < urlResolveAttempts; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(time.Duration(attempt) * urlResolveRetryBase)
			select {
			case <-ctx.Done():
				timer.Stop()
				return "", ctx.Err()
			case <-timer.C:
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return "", err
		}
		req.Header.Set("User-Agent", "dnshe-go")
		// 出口地址在建立连接时决定，复用 keep-alive 连接会一直拿到同一个出口，
		// 重试就失去意义，所以每次探测都强制断开。
		req.Close = true

		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		if resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("%s returned HTTP %d", endpoint, resp.StatusCode)
			// 4xx 重试没有意义，只有服务端错误或临时故障才重试。
			if resp.StatusCode < 500 {
				return "", lastErr
			}
			continue
		}
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if ip := ExtractIPv6(string(body)); ip != "" {
			return ip, nil
		}
		lastErr = fmt.Errorf("no IPv6 address in response from %s", endpoint)
	}
	return "", lastErr
}

func resolveFromInterface(name string) (string, error) {
	var interfaces []net.Interface
	if strings.TrimSpace(name) != "" {
		iface, err := net.InterfaceByName(name)
		if err != nil {
			return "", err
		}
		interfaces = []net.Interface{*iface}
	} else {
		var err error
		interfaces, err = net.Interfaces()
		if err != nil {
			return "", err
		}
	}

	var candidates []string
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ip := ipFromAddr(addr)
			if !isPublicIPv6(ip) {
				continue
			}
			candidates = append(candidates, ip.String())
		}
	}

	if len(candidates) == 0 {
		if name != "" {
			return "", fmt.Errorf("interface %s 上没有可用的公网 IPv6 地址（已排除 ULA 与链路本地地址）", name)
		}
		return "", errors.New("没有找到可用的公网 IPv6 地址（已排除 ULA 与链路本地地址）")
	}

	// 开启隐私扩展（SLAAC temporary）的机器上，网卡会同时挂多个地址并周期性轮换，
	// 直接取"第一个"会让 AAAA 记录反复变更。优先挑内核标记为稳定的地址。
	if stable := stableIPv6Addrs(); len(stable) > 0 {
		for _, candidate := range candidates {
			if stable[candidate] {
				return candidate, nil
			}
		}
	}
	return candidates[0], nil
}

// stableIPv6Addrs 返回内核标记为可长期使用的 IPv6 地址集合。
// 目前只在 Linux 上通过 /proc/net/if_inet6 取到该信息，其他平台返回 nil，
// 调用方会回退到接口返回的顺序。
func stableIPv6Addrs() map[string]bool {
	if runtime.GOOS != "linux" {
		return nil
	}
	body, err := os.ReadFile("/proc/net/if_inet6")
	if err != nil {
		return nil
	}
	// temporary / optimistic / dadfailed / anycast / deprecated / tentative
	const unstableFlags = 0x01 | 0x04 | 0x08 | 0x10 | 0x20 | 0x40
	stable := make(map[string]bool, 8)
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		raw, err := hex.DecodeString(fields[0])
		if err != nil || len(raw) != 16 {
			continue
		}
		flags, err := strconv.ParseUint(fields[4], 16, 32)
		if err != nil {
			continue
		}
		addr, ok := netip.AddrFromSlice(raw)
		if !ok {
			continue
		}
		if flags&unstableFlags == 0 {
			stable[addr.String()] = true
		}
	}
	return stable
}

func resolveFromCommand(ctx context.Context, command string) (string, error) {
	command = strings.TrimSpace(command)
	if command == "" {
		return "", errors.New("empty command")
	}
	runCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(runCtx, "powershell", "-Command", command)
	} else {
		cmd = exec.CommandContext(runCtx, "sh", "-c", command)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("command failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	ip := ExtractIPv6(string(out))
	if ip == "" {
		return "", errors.New("command output does not contain IPv6 address")
	}
	return ip, nil
}

// ExtractIPv6 从任意文本里提取第一个可用的公网 IPv6 地址。
// 命令和 URL 的返回往往带标点（例如 "your ip is 2001:db8::42."），
// 因此按「非地址字符」切分后再逐个尝试，而不是直接用正则吞一段字符。
func ExtractIPv6(text string) string {
	for _, candidate := range ipv6Candidates(text) {
		addr, err := netip.ParseAddr(candidate)
		if err != nil {
			continue
		}
		addr = addr.Unmap()
		// 记录里放 link-local、回环或组播地址没有意义，一律跳过。
		if !addr.Is6() || addr.IsLinkLocalUnicast() || addr.IsLoopback() || addr.IsMulticast() {
			continue
		}
		return addr.String()
	}
	return ""
}

// ipv6Candidates 按非地址字符切分文本，并对每个片段做有限度的标点清理。
// 地址只可能由 0-9a-fA-F 和 : . 组成，其余字符都可以当作分隔符。
func ipv6Candidates(text string) []string {
	fields := strings.FieldsFunc(text, func(r rune) bool {
		switch {
		case r >= '0' && r <= '9':
			return false
		case r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
			return false
		case r == ':', r == '.':
			return false
		default:
			return true
		}
	})
	out := make([]string, 0, len(fields)*3)
	for _, field := range fields {
		// 原样、去掉句尾句点、去掉两端多余的冒号，三种形态都试一遍。
		out = append(out, field, strings.TrimRight(field, "."), strings.Trim(field, ":"))
	}
	return out
}

func ipFromAddr(addr net.Addr) net.IP {
	switch v := addr.(type) {
	case *net.IPNet:
		return v.IP
	case *net.IPAddr:
		return v.IP
	default:
		return nil
	}
}

// isPublicIPv6 判断地址能否在公网路由。
// 注意 net.IP.IsGlobalUnicast 对 ULA（fc00::/7）也返回 true，
// 只用它会选中内网地址，把一条不可路由的记录写进 DNS。
func isPublicIPv6(ip net.IP) bool {
	if ip == nil || ip.To4() != nil {
		return false
	}
	if !ip.IsGlobalUnicast() || ip.IsLinkLocalUnicast() || ip.IsLoopback() || ip.IsMulticast() {
		return false
	}
	if ip.IsPrivate() {
		return false
	}
	return true
}

var (
	ipHTTPClientOnce sync.Once
	ipHTTPClient     *http.Client
)

// ipv6HTTPClient 是 IP 探测专用客户端，固定直连：HTTP_PROXY 不应影响
// “本机出口地址”的探测结果，走代理只会拿到代理节点的地址。
func ipv6HTTPClient() *http.Client {
	ipHTTPClientOnce.Do(func() {
		dialer := &net.Dialer{Timeout: 10 * time.Second}
		ipHTTPClient = &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				Proxy:                 nil,
				DialContext:           dialIPv6Preferred(dialer),
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
				IdleConnTimeout:       90 * time.Second,
				MaxIdleConns:          4,
			},
		}
	})
	return ipHTTPClient
}

// dialIPv6Preferred 优先用 IPv6 出口拨号，确保查询服务返回的是本机 IPv6 地址。
// 目标是 IPv4 字面量时只能用 tcp：走 HTTP 代理时这一跳连的是代理（如 127.0.0.1:7890），
// 强制 tcp6 会直接报 "no suitable address found"，导致探测必然失败。
// 域名解析不出 IPv6（本机无 IPv6 出口）时同样回退到 tcp，由代理负责访问目标。
func dialIPv6Preferred(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, _, addr string) (net.Conn, error) {
		if networkForAddr(addr) == "tcp" {
			return dialer.DialContext(ctx, "tcp", addr)
		}
		conn, err := dialer.DialContext(ctx, "tcp6", addr)
		if err == nil {
			return conn, nil
		}
		return dialer.DialContext(ctx, "tcp", addr)
	}
}

// networkForAddr 判断拨号地址应使用的网络类型。
func networkForAddr(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
		return "tcp"
	}
	return "tcp6"
}

// maskIP 用于日志脱敏。IPv6 保留前两段，IPv4 保留前两段。
// 用 netip 先规范化再切分，避免压缩形式（2408:8207::1）按 ":" 切分后
// 段数不足而把完整地址原样打印出来。
func maskIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return "-"
	}
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	if addr.Is4() {
		b := addr.As4()
		return fmt.Sprintf("%d.%d.***.***", b[0], b[1])
	}
	groups := strings.Split(addr.String(), ":")
	if len(groups) >= 2 && groups[0] != "" {
		return groups[0] + ":" + groups[1] + ":****"
	}
	return "****"
}
