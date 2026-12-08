package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/ddns"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
	"github.com/qrst1ks/dnshe-go/internal/web"
)

var version = "dev"

func main() {
	versionFlag := flag.Bool("v", false, "print version")
	configPath := flag.String("c", defaultConfigPath(), "config file path")
	listen := flag.String("l", defaultListen(), "listen address")
	intervalOverrideSeconds := flag.Int("f", 0, "override update frequency in seconds")
	noWeb := flag.Bool("noweb", false, "disable web server")
	once := flag.Bool("once", false, "run sync once and exit")
	token := flag.String("token", os.Getenv("WEB_TOKEN"), "access token for the web UI (optional)")
	flag.Parse()

	if *versionFlag {
		fmt.Println(version)
		return
	}

	// 统一用 slog 输出到标准输出；内存环形缓冲另外由 logbuf 维护，供 Web UI 展示。
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	logger := logbuf.New(200)
	store, err := config.NewStore(*configPath)
	if err != nil {
		slog.Error("load config failed", "path", *configPath, "err", err)
		os.Exit(1)
	}
	syncer := ddns.NewSyncer(store, logger)
	// 配置语义上的提醒放在这里，-once 和常驻两种模式都能看到。
	logConfigHints(logger, store.Get(), store.Path())

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *once {
		status := syncer.RunOnce(ctx, true)
		if status.LastError != "" {
			os.Exit(1)
		}
		return
	}

	if !*noWeb {
		server := web.NewServer(*listen, store, syncer, logger, *token)
		webURL := "http://" + displayListen(*listen)
		if t := strings.TrimSpace(*token); t != "" {
			// 双击启动时把口令带进 URL，浏览器会自动换成 Cookie，无需手工输入。
			webURL += "/?token=" + url.QueryEscape(t)
			logger.Addf("INFO", "web UI 已启用口令鉴权，访问地址附带一次性 token")
		}
		go func() {
			logger.Addf("INFO", "web server listening on http://%s", displayListen(*listen))
			if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				logger.Addf("ERROR", "web server stopped: %v", err)
				stop()
			}
		}()
		if launchedByDoubleClick() {
			go func() {
				time.Sleep(500 * time.Millisecond)
				if err := openBrowser(webURL); err != nil {
					logger.Addf("WARN", "open browser failed: %v", err)
				}
			}()
		}
		defer func() {
			shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = server.Shutdown(shutdownCtx)
		}()
	}

	// 0 表示不覆盖，由同步循环每轮从配置读取，这样 Web UI 改间隔能立即生效。
	var intervalOverride time.Duration
	if *intervalOverrideSeconds > 0 {
		intervalOverride = time.Duration(*intervalOverrideSeconds) * time.Second
	}

	effective := intervalOverride
	if effective <= 0 {
		effective = time.Duration(store.Get().IntervalSeconds) * time.Second
	}
	logger.Addf("INFO", "dnshe-go started, config=%s, interval=%s", store.Path(), effective)
	syncer.RunLoop(ctx, intervalOverride)
}

func defaultConfigPath() string {
	if v := strings.TrimSpace(os.Getenv("CONFIG_PATH")); v != "" {
		return v
	}
	if launchedByDoubleClick() {
		if exe, err := os.Executable(); err == nil {
			return filepath.Join(filepath.Dir(exe), "data", "config.json")
		}
	}
	return "data/config.json"
}

func defaultListen() string {
	if v := strings.TrimSpace(os.Getenv("LISTEN")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("PORT")); v != "" {
		if _, err := strconv.Atoi(v); err == nil {
			return "0.0.0.0:" + v
		}
	}
	return "127.0.0.1:9999"
}

func displayListen(addr string) string {
	if strings.HasPrefix(addr, ":") {
		return "127.0.0.1" + addr
	}
	if strings.HasPrefix(addr, "0.0.0.0:") {
		return "127.0.0.1:" + strings.TrimPrefix(addr, "0.0.0.0:")
	}
	return addr
}

func launchedByDoubleClick() bool {
	return len(os.Args) == 1
}

// logConfigHints 针对几种容易出错的配置组合给出提示。
func logConfigHints(logger *logbuf.Buffer, cfg config.Config, configPath string) {
	if cfg.IPv6.Source == "cmd" {
		logger.Addf("WARN", "IPv6 source is 'cmd': the command in %s runs on every sync", configPath)
	}
	if cfg.IPv6.Source != "url" {
		return
	}
	switch {
	case cfg.IPv6.UseProxy:
		logger.Addf("WARN", "ipv6.use_proxy 已开启：探测会经过代理，拿到的很可能是代理出口地址而不是本机地址")
	case proxyEnvConfigured():
		logger.Addf("INFO", "检测到代理环境变量，但 IP 探测按配置直连（ipv6.use_proxy=false）")
	}
}

// proxyEnvConfigured 判断进程环境里是否配置了代理。
func proxyEnvConfigured() bool {
	for _, key := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
