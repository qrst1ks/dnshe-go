package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

const (
	DefaultDNSHEBaseURL      = "https://api005.dnshe.com/index.php?m=domain_hub"
	DefaultCloudflareAPIBase = "https://api.cloudflare.com/client/v4"

	// MinIntervalSeconds 是同步间隔下限。没有下限时，Web UI 里填 1 秒
	// 就能把服务商 API 打到限流，热生效反而会变成新的坑。
	MinIntervalSeconds = 30
)

type Config struct {
	IntervalSeconds int              `json:"interval_seconds"`
	TTL             int              `json:"ttl"`
	DNSHE           DNSHEConfig      `json:"dnshe"`
	Cloudflare      CloudflareConfig `json:"cloudflare"`
	IPv6            IPConfig         `json:"ipv6"`
}

type DNSHEConfig struct {
	Enable     bool     `json:"enable"`
	APIKey     string   `json:"api_key"`
	APISecret  string   `json:"api_secret"`
	APIBaseURL string   `json:"api_base_url"`
	Domains    []string `json:"domains"`
}

type CloudflareConfig struct {
	Enable     bool     `json:"enable"`
	APIToken   string   `json:"api_token"`
	APIBaseURL string   `json:"api_base_url"`
	Domains    []string `json:"domains"`
}

type IPConfig struct {
	Source    string   `json:"source"`
	URLs      []string `json:"urls"`
	Interface string   `json:"interface"`
	Command   string   `json:"command"`
	// UseProxy 控制 URL 探测是否走系统代理。默认 false：探测的目的是拿到
	// 本机出口地址，走代理只会拿到代理节点的地址。
	UseProxy bool `json:"use_proxy,omitempty"`
}

type Store struct {
	path string
	mu   sync.RWMutex
	cfg  Config

	// changed 在配置保存后收到一次通知，用于让同步循环按新间隔重排定时器。
	// 容量为 1 且只做非阻塞投递：多次连续保存会合并成一次通知，不会阻塞写入方。
	changed chan struct{}
}

func Default() Config {
	return Config{
		IntervalSeconds: 300,
		TTL:             600,
		DNSHE: DNSHEConfig{
			APIBaseURL: DefaultDNSHEBaseURL,
		},
		Cloudflare: CloudflareConfig{
			APIBaseURL: DefaultCloudflareAPIBase,
		},
		IPv6: IPConfig{
			Source:  "url",
			Command: DefaultIPv6Command(),
			URLs: []string{
				"https://api-ipv6.ip.sb/ip",
				"https://ipv6.icanhazip.com",
			},
		},
	}
}

func NewStore(path string) (*Store, error) {
	cfg, err := Load(path)
	if err != nil {
		return nil, err
	}
	return &Store{path: path, cfg: cfg, changed: make(chan struct{}, 1)}, nil
}

func (s *Store) Path() string {
	return s.path
}

// Changed 返回配置变更通知通道。目前只有同步循环一个消费者，
// 若将来需要多处订阅，应改成给每个订阅者分发。
func (s *Store) Changed() <-chan struct{} {
	return s.changed
}

func (s *Store) Get() Config {
	s.mu.RLock()
	cfg := s.cfg
	s.mu.RUnlock()
	cfg.ApplyEnv()
	cfg.Normalize()
	return cfg
}

func (s *Store) Save(cfg Config) error {
	cfg.Normalize()
	if err := Save(s.path, cfg); err != nil {
		return err
	}
	s.mu.Lock()
	s.cfg = cfg
	s.mu.Unlock()
	s.notifyChanged()
	return nil
}

// notifyChanged 非阻塞地通知订阅者有新配置；已有未消费的通知时直接丢弃。
func (s *Store) notifyChanged() {
	if s.changed == nil {
		return
	}
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func Load(path string) (Config, error) {
	cfg := Default()
	body, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg.Normalize()
			return cfg, nil
		}
		return cfg, err
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		return cfg, fmt.Errorf("parse config: %w", err)
	}
	cfg.Normalize()
	return cfg, nil
}

func Save(path string, cfg Config) error {
	cfg.Normalize()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c *Config) Normalize() {
	// 缺省（0 或负数）仍回到 300 秒的默认值，只有显式填了过小的值才钳到下限，
	// 避免老配置文件缺字段时行为被悄悄改掉。
	if c.IntervalSeconds <= 0 {
		c.IntervalSeconds = 300
	}
	if c.IntervalSeconds < MinIntervalSeconds {
		c.IntervalSeconds = MinIntervalSeconds
	}
	if c.TTL <= 0 {
		c.TTL = 600
	}
	if strings.TrimSpace(c.DNSHE.APIBaseURL) == "" {
		c.DNSHE.APIBaseURL = DefaultDNSHEBaseURL
	}
	c.DNSHE.APIKey = strings.TrimSpace(c.DNSHE.APIKey)
	c.DNSHE.APISecret = strings.TrimSpace(c.DNSHE.APISecret)
	c.DNSHE.APIBaseURL = strings.TrimSpace(c.DNSHE.APIBaseURL)
	c.DNSHE.Domains = CleanStringList(c.DNSHE.Domains)

	if strings.TrimSpace(c.Cloudflare.APIBaseURL) == "" {
		c.Cloudflare.APIBaseURL = DefaultCloudflareAPIBase
	}
	c.Cloudflare.APIToken = strings.TrimSpace(c.Cloudflare.APIToken)
	c.Cloudflare.APIBaseURL = strings.TrimSpace(c.Cloudflare.APIBaseURL)
	c.Cloudflare.Domains = CleanStringList(c.Cloudflare.Domains)

	c.IPv6.Normalize()
}

func (c *Config) ApplyEnv() {
	if v := strings.TrimSpace(os.Getenv("DNSHE_API_KEY")); v != "" {
		c.DNSHE.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("DNSHE_API_SECRET")); v != "" {
		c.DNSHE.APISecret = v
	}
	if v := strings.TrimSpace(os.Getenv("DNSHE_API_BASE_URL")); v != "" {
		c.DNSHE.APIBaseURL = v
	}
	if v := strings.TrimSpace(os.Getenv("CLOUDFLARE_API_TOKEN")); v != "" {
		c.Cloudflare.APIToken = v
	}
	if v := strings.TrimSpace(os.Getenv("CLOUDFLARE_API_BASE_URL")); v != "" {
		c.Cloudflare.APIBaseURL = v
	}
}

func (c DNSHEConfig) DomainsClean() []string {
	return CleanStringList(c.Domains)
}

func (c CloudflareConfig) DomainsClean() []string {
	return CleanStringList(c.Domains)
}

func (c *IPConfig) Normalize() {
	c.Source = strings.TrimSpace(strings.ToLower(c.Source))
	switch c.Source {
	case "url", "interface", "cmd":
	default:
		c.Source = "url"
	}
	c.Interface = strings.TrimSpace(c.Interface)
	c.Command = strings.TrimSpace(c.Command)
	if c.Command == "" {
		c.Command = DefaultIPv6Command()
	}
	c.URLs = CleanStringList(c.URLs)
}

func DefaultIPv6Command() string {
	switch runtime.GOOS {
	case "windows":
		return `(Get-NetIPAddress -AddressFamily IPv6 | Where-Object {$_.AddressState -eq "Preferred" -and $_.IPAddress -notlike "fe80*" -and $_.IPAddress -ne "::1"} | Select-Object -First 1 -ExpandProperty IPAddress)`
	case "linux":
		return `ip -6 addr show scope global | awk '/inet6/{print $2; exit}' | cut -d/ -f1`
	default:
		return `ifconfig | awk '/inet6 / && $2 !~ /^fe80/ && $2 != "::1" {print $2; exit}'`
	}
}

func CleanStringList(values []string) []string {
	out := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		for _, line := range strings.Split(value, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if _, ok := seen[line]; ok {
				continue
			}
			seen[line] = struct{}{}
			out = append(out, line)
		}
	}
	return out
}

func IsMaskedSecret(value string) bool {
	value = strings.TrimSpace(value)
	return value == "" || strings.Contains(value, "***")
}

func MaskSecret(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) <= 4 {
		return strings.Repeat("*", len(value))
	}
	if len(value) <= 8 {
		return value[:1] + "***" + value[len(value)-1:]
	}
	return value[:3] + "***" + value[len(value)-3:]
}
