package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/ddns"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
)

func newTestServer(t *testing.T) (*Server, *config.Store) {
	t.Helper()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	logs := logbuf.New(20)
	return NewServer("127.0.0.1:0", store, ddns.NewSyncer(store, logs), logs), store
}

func postConfig(t *testing.T, srv *Server, cfg config.Config) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	return rec
}

// 命令来源不接受 HTTP 写入：否则任意能发请求的页面都能让本机执行 shell。
func TestHandleConfigRejectsCommandSource(t *testing.T) {
	srv, store := newTestServer(t)

	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "touch /tmp/should-not-run"

	rec := postConfig(t, srv, cfg)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body = %s", rec.Code, rec.Body.String())
	}
	if got := store.Get().IPv6.Source; got == "cmd" {
		t.Fatalf("cmd source should not be saved, got %q", got)
	}
}

// 已经通过配置文件启用了 cmd 的用户，仍应能保存其他配置。
func TestHandleConfigAllowsExistingCommandSource(t *testing.T) {
	srv, store := newTestServer(t)

	existing := config.Default()
	existing.IPv6.Source = "cmd"
	existing.IPv6.Command = "echo 2001:db8::5"
	existing.Cloudflare.Enable = true
	existing.Cloudflare.APIToken = "real-token-value"
	existing.Cloudflare.Domains = []string{"a.example.com"}
	if err := store.Save(existing); err != nil {
		t.Fatal(err)
	}

	next := existing
	next.IntervalSeconds = 120
	rec := postConfig(t, srv, next)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if got := store.Get().IntervalSeconds; got != 120 {
		t.Fatalf("interval = %d, want 120", got)
	}
}

// 掩码密钥回填时应保留已保存的值，而不是写回空串。
func TestHandleConfigKeepsMaskedSecret(t *testing.T) {
	srv, store := newTestServer(t)

	existing := config.Default()
	existing.Cloudflare.Enable = true
	existing.Cloudflare.APIToken = "real-token-value"
	existing.Cloudflare.Domains = []string{"a.example.com"}
	existing.IPv6.Source = "interface"
	existing.IPv6.Interface = "nonexistent-interface-0"
	if err := store.Save(existing); err != nil {
		t.Fatal(err)
	}

	next := existing
	next.Cloudflare.APIToken = "real***alue" // 前端回填的掩码值
	rec := postConfig(t, srv, next)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if got := store.Get().Cloudflare.APIToken; got != "real-token-value" {
		t.Fatalf("token = %q, want original value", got)
	}
}

func TestHandleConfigRejectsNoProvider(t *testing.T) {
	srv, _ := newTestServer(t)

	rec := postConfig(t, srv, config.Default())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	var body struct {
		Problems []string `json:"problems"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Problems) == 0 {
		t.Fatal("expected validation problems in response")
	}
}

// 同步进行中再次点击「立即同步」应明确返回 409，而不是静默丢弃请求。
func TestHandleRunReturnsConflictWhenBusy(t *testing.T) {
	srv, store := newTestServer(t)

	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "sleep 1; echo 2001:db8::5"
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}

	first := httptest.NewRecorder()
	srv.Handler.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/api/run", nil))
	if first.Code != http.StatusAccepted {
		t.Fatalf("first status = %d, want 202", first.Code)
	}

	second := httptest.NewRecorder()
	srv.Handler.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/api/run", nil))
	if second.Code != http.StatusConflict {
		t.Fatalf("second status = %d, want 409, body = %s", second.Code, second.Body.String())
	}
}
