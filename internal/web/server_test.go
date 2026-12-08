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
	return newTestServerWithToken(t, "")
}

func newTestServerWithToken(t *testing.T, token string) (*Server, *config.Store) {
	t.Helper()
	store, err := config.NewStore(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	logs := logbuf.New(20)
	return NewServer("127.0.0.1:0", store, ddns.NewSyncer(store, logs), logs, token), store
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

// CSRF 防护到位后，命令来源允许通过 Web UI 设置（UI 侧要求显式确认）。
func TestHandleConfigAllowsCommandSource(t *testing.T) {
	srv, store := newTestServer(t)

	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "echo 2001:db8::5"
	cfg.Cloudflare.Enable = true
	cfg.Cloudflare.APIToken = "real-token-value"
	cfg.Cloudflare.Domains = []string{"a.example.com"}

	rec := postConfig(t, srv, cfg)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body = %s", rec.Code, rec.Body.String())
	}
	if got := store.Get().IPv6.Source; got != "cmd" {
		t.Fatalf("source = %q, want cmd", got)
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

// 跨站表单提交一定带外站 Origin，必须在进入业务逻辑前就拒绝。
func TestGuardRejectsCrossSiteRequest(t *testing.T) {
	srv, _ := newTestServer(t)

	body, err := json.Marshal(config.Default())
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403, body = %s", rec.Code, rec.Body.String())
	}
}

func TestGuardRejectsSameSiteSubdomain(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/run", nil)
	req.Header.Set("Sec-Fetch-Site", "same-site")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

// 非 JSON 的 Content-Type 直接拒绝，堵住 text/plain 表单体。
func TestHandleConfigRejectsNonJSONContentType(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status = %d, want 415", rec.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	srv, _ := newTestServer(t)
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	for _, header := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if rec.Header().Get(header) == "" {
			t.Errorf("缺少安全响应头 %s", header)
		}
	}
}

func TestTokenAuth(t *testing.T) {
	srv, _ := newTestServerWithToken(t, "s3cret")

	// 未带凭据
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: status = %d, want 401", rec.Code)
	}

	// Bearer
	req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.Header.Set("Authorization", "Bearer s3cret")
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("bearer: status = %d, want 200", rec.Code)
	}

	// /?token= 换 Cookie
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token=s3cret", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("token entry: status = %d, want 303", rec.Code)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != tokenCookieName {
		t.Fatalf("expected token cookie, got %#v", cookies)
	}
	if !cookies[0].HttpOnly {
		t.Fatal("cookie 应为 HttpOnly")
	}

	req = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	req.AddCookie(cookies[0])
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("cookie: status = %d, want 200", rec.Code)
	}
}

func TestTokenEntryRejectsWrongToken(t *testing.T) {
	srv, _ := newTestServerWithToken(t, "s3cret")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?token=wrong", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("口令错误时不应下发 Cookie")
	}
}

func TestCheckBaseURL(t *testing.T) {
	cases := []struct {
		url string
		ok  bool
	}{
		{"https://api.cloudflare.com/client/v4", true},
		{"http://127.0.0.1:8080/api", true},
		{"http://localhost:8080/api", true},
		{"http://api.cloudflare.com/client/v4", false},
		{"ftp://api.cloudflare.com", false},
		{"https://user:pass@api.cloudflare.com", false},
		{"", true},
	}
	for _, tc := range cases {
		problem := checkBaseURL("Cloudflare", tc.url)
		if tc.ok && problem != "" {
			t.Errorf("%q 应通过校验，得到 %q", tc.url, problem)
		}
		if !tc.ok && problem == "" {
			t.Errorf("%q 应被拒绝", tc.url)
		}
	}
}

// 跨站请求无论是否配置口令都返回 403，不因鉴权开启而变成 401。
func TestGuardRejectsCrossSiteBeforeAuth(t *testing.T) {
	srv, _ := newTestServerWithToken(t, "s3cret")

	req := httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403（跨站应优先于鉴权判定）", rec.Code)
	}

	// 同源但没口令，仍应是 401。
	req = httptest.NewRequest(http.MethodPost, "/api/config", bytes.NewBufferString("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://example.com")
	req.Host = "example.com"
	rec = httptest.NewRecorder()
	srv.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}
