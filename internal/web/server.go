package web

import (
	"embed"
	"encoding/json"
	"html/template"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/ddns"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
)

//go:embed assets/*
var webAssets embed.FS

type Server struct {
	http.Server
	store  *config.Store
	syncer *ddns.Syncer
	logs   *logbuf.Buffer
	tmpl   *template.Template
}

type publicConfig struct {
	IntervalSeconds int              `json:"interval_seconds"`
	TTL             int              `json:"ttl"`
	DNSHE           publicDNSHE      `json:"dnshe"`
	Cloudflare      publicCloudflare `json:"cloudflare"`
	IPv6            publicIPConfig   `json:"ipv6"`
}

type publicDNSHE struct {
	Enable          bool     `json:"enable"`
	APIKeyMasked    string   `json:"api_key_masked"`
	APISecretMasked string   `json:"api_secret_masked"`
	APIBaseURL      string   `json:"api_base_url"`
	Domains         []string `json:"domains"`
}

type publicCloudflare struct {
	Enable         bool     `json:"enable"`
	APITokenMasked string   `json:"api_token_masked"`
	APIBaseURL     string   `json:"api_base_url"`
	Domains        []string `json:"domains"`
}

type publicIPConfig struct {
	Source    string   `json:"source"`
	URLs      []string `json:"urls"`
	Interface string   `json:"interface"`
	Command   string   `json:"command"`
}

type netInterfaceInfo struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Addresses []string `json:"addresses"`
}

func NewServer(listen string, store *config.Store, syncer *ddns.Syncer, logs *logbuf.Buffer) *Server {
	s := &Server{
		store:  store,
		syncer: syncer,
		logs:   logs,
		tmpl:   template.Must(template.ParseFS(webAssets, "assets/index.html")),
	}
	mux := http.NewServeMux()
	assets := http.FileServer(http.FS(webAssets))
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		// 图片按内容寻址、可以长缓存；css/js 跟随二进制版本变化，
		// 缓存太久会在升级后拿到旧前端，所以只做短缓存。
		if strings.HasSuffix(r.URL.Path, ".png") {
			w.Header().Set("Cache-Control", "public, max-age=86400")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		assets.ServeHTTP(w, r)
	})
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/secret", s.handleSecret)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/interfaces", s.handleInterfaces)
	mux.HandleFunc("/api/run", s.handleRun)
	mux.HandleFunc("/api/logs/clear", s.handleClearLogs)
	mux.HandleFunc("/healthz", s.handleHealth)
	s.Server = http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	return s
}

func (s *Server) handleInterfaces(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"interfaces": listIPv6Interfaces(),
	})
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_ = s.tmpl.ExecuteTemplate(w, "index.html", map[string]any{"Title": "dnshe-go"})
}

// handleHealth 是给容器编排用的存活探针：进程能响应即视为存活，
// 同步失败不应触发容器重启，所以这里不返回 5xx，只把状态带在响应体里。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	status := s.syncer.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"running":           status.Running,
		"last_run_ended_at": status.LastRunEndedAt,
		"last_error":        status.LastError,
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"config_path": s.store.Path(),
		"config":      makePublicConfig(s.store.Get()),
		"sync":        s.syncer.Snapshot(),
		"logs":        s.logs.List(),
	})
}

func (s *Server) handleSecret(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	cfg := s.store.Get()
	var value string
	switch r.URL.Query().Get("id") {
	case "dnshe-api-key":
		value = cfg.DNSHE.APIKey
	case "dnshe-api-secret":
		value = cfg.DNSHE.APISecret
	case "cloudflare-api-token":
		value = cfg.Cloudflare.APIToken
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "msg": "unknown secret"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "value": value})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	var next config.Config
	if err := json.NewDecoder(r.Body).Decode(&next); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "msg": "invalid json body"})
		return
	}
	current := s.store.Get()
	if config.IsMaskedSecret(next.DNSHE.APIKey) {
		next.DNSHE.APIKey = current.DNSHE.APIKey
	}
	if config.IsMaskedSecret(next.DNSHE.APISecret) {
		next.DNSHE.APISecret = current.DNSHE.APISecret
	}
	if config.IsMaskedSecret(next.Cloudflare.APIToken) {
		next.Cloudflare.APIToken = current.Cloudflare.APIToken
	}
	next.Normalize()
	// 命令来源等价于在本机执行任意 shell，只允许通过直接编辑配置文件启用。
	// 否则任何能向本服务发请求的页面（含跨站表单）都能把服务变成命令执行入口。
	if next.IPv6.Source == "cmd" && current.IPv6.Source != "cmd" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":  false,
			"msg": "IPv6 命令来源不能通过 Web UI 切换，请直接编辑配置文件后重启服务",
		})
		return
	}
	if problems := validateConfig(next); len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "msg": strings.Join(problems, "；"), "problems": problems})
		return
	}
	if err := s.store.Save(next); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "msg": err.Error()})
		return
	}
	s.logs.Addf("INFO", "config saved")
	started := s.syncer.StartAsync(true)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"sync_started": started,
		"config":       makePublicConfig(s.store.Get()),
	})
}

func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	if !s.syncer.StartAsync(true) {
		writeJSON(w, http.StatusConflict, map[string]any{"ok": false, "msg": "同步正在进行中，请稍后再试"})
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "msg": "method not allowed"})
		return
	}
	s.logs.Clear()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func makePublicConfig(cfg config.Config) publicConfig {
	return publicConfig{
		IntervalSeconds: cfg.IntervalSeconds,
		TTL:             cfg.TTL,
		DNSHE: publicDNSHE{
			Enable:          cfg.DNSHE.Enable,
			APIKeyMasked:    config.MaskSecret(cfg.DNSHE.APIKey),
			APISecretMasked: config.MaskSecret(cfg.DNSHE.APISecret),
			APIBaseURL:      cfg.DNSHE.APIBaseURL,
			Domains:         cfg.DNSHE.DomainsClean(),
		},
		Cloudflare: publicCloudflare{
			Enable:         cfg.Cloudflare.Enable,
			APITokenMasked: config.MaskSecret(cfg.Cloudflare.APIToken),
			APIBaseURL:     cfg.Cloudflare.APIBaseURL,
			Domains:        cfg.Cloudflare.DomainsClean(),
		},
		IPv6: publicIPConfig{
			Source:    cfg.IPv6.Source,
			URLs:      cfg.IPv6.URLs,
			Interface: cfg.IPv6.Interface,
			Command:   cfg.IPv6.Command,
		},
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func validateConfig(cfg config.Config) []string {
	var problems []string
	if !cfg.DNSHE.Enable && !cfg.Cloudflare.Enable {
		problems = append(problems, "至少需要启用一个 DNS 服务商")
	}
	if cfg.DNSHE.Enable {
		if strings.TrimSpace(cfg.DNSHE.APIKey) == "" {
			problems = append(problems, "DNSHE API Key 不能为空")
		}
		if strings.TrimSpace(cfg.DNSHE.APISecret) == "" {
			problems = append(problems, "DNSHE API Secret 不能为空")
		}
		if len(cfg.DNSHE.DomainsClean()) == 0 {
			problems = append(problems, "DNSHE 域名不能为空")
		}
	}
	if cfg.Cloudflare.Enable {
		if strings.TrimSpace(cfg.Cloudflare.APIToken) == "" {
			problems = append(problems, "Cloudflare API Token 不能为空")
		}
		if len(cfg.Cloudflare.DomainsClean()) == 0 {
			problems = append(problems, "Cloudflare 域名不能为空")
		}
	}
	switch cfg.IPv6.Source {
	case "url":
		if len(cfg.IPv6.URLs) == 0 {
			problems = append(problems, "IPv6 使用 URL 来源时 URL 不能为空")
		}
	case "cmd":
		if strings.TrimSpace(cfg.IPv6.Command) == "" {
			problems = append(problems, "IPv6 使用命令来源时命令不能为空")
		}
	case "interface":
		// 网卡名允许为空，表示自动选择活动网卡。
	}
	return problems
}

func listIPv6Interfaces() []netInterfaceInfo {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	result := make([]netInterfaceInfo, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		if len(iface.HardwareAddr) == 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		ipv6 := make([]string, 0, len(addrs))
		for _, addr := range addrs {
			ip := ipFromAddr(addr)
			if ip == nil || ip.To4() != nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			ipv6 = append(ipv6, ip.String())
		}
		if len(ipv6) == 0 {
			continue
		}
		label := iface.Name + " - " + ipv6[0]
		result = append(result, netInterfaceInfo{
			Name:      iface.Name,
			Label:     label,
			Addresses: ipv6,
		})
	}
	return result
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
