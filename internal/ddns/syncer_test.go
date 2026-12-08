package ddns

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
	"github.com/qrst1ks/dnshe-go/internal/provider"
)

func TestRunOnceResolvesIPv6WithoutProviders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "echo 2001:db8::5"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}

	syncer := NewSyncer(store, logbuf.New(20))
	status := syncer.RunOnce(context.Background(), true)
	if status.LastError != "" {
		t.Fatalf("last error = %q", status.LastError)
	}
	if status.CurrentIPv6 != "2001:db8::5" {
		t.Fatalf("ipv6 = %q", status.CurrentIPv6)
	}
	if len(status.Results) != 0 {
		t.Fatalf("results = %#v", status.Results)
	}
}

func TestResolveInterval(t *testing.T) {
	if got := resolveInterval(10*time.Second, 300); got != 10*time.Second {
		t.Fatalf("-f 覆盖应优先，got %s", got)
	}
	if got := resolveInterval(0, 120); got != 120*time.Second {
		t.Fatalf("应使用配置值，got %s", got)
	}
	if got := resolveInterval(0, 0); got != 5*time.Minute {
		t.Fatalf("配置缺失时应兜底 5 分钟，got %s", got)
	}
}

func TestRunLoopRunsRepeatedlyAndStopsOnCancel(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "echo 2001:db8::5"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}

	syncer := NewSyncer(store, logbuf.New(50))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		syncer.RunLoop(ctx, 20*time.Millisecond)
		close(done)
	}()

	// 保存配置触发重排，循环应保持存活而不是退出。
	time.Sleep(80 * time.Millisecond)
	if err := store.Save(cfg); err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("RunLoop 未在 context 取消后退出")
	}
	if syncer.Snapshot().LastRunEndedAt == "" {
		t.Fatal("RunLoop 未执行过同步")
	}
}

type stubUpdater struct {
	mu    sync.Mutex
	calls []string
	err   error
}

func (s *stubUpdater) EnsureRecord(ctx context.Context, domain, recordType, ip string, ttl int) (provider.Result, error) {
	s.mu.Lock()
	s.calls = append(s.calls, domain)
	s.mu.Unlock()
	if s.err != nil {
		return provider.Result{Domain: domain, RecordType: recordType, NewIP: ip}, s.err
	}
	return provider.Result{
		Domain:     domain,
		RecordType: recordType,
		NewIP:      ip,
		OldIP:      "2001:db8::1",
		Status:     provider.StatusUpdated,
	}, nil
}

func TestRunUpdatesCoversAllDomainsConcurrently(t *testing.T) {
	updater := &stubUpdater{}
	jobs := []providerJob{
		{name: "DNSHE", domains: []string{"a.example.com", "b.example.com"}, updater: updater},
		{name: "Cloudflare", domains: []string{"c.example.com"}, updater: updater},
	}
	syncer := NewSyncer(nil, logbuf.New(50))

	results, problems, ok := syncer.runUpdates(context.Background(), jobs, 600, "2001:db8::9")
	if !ok || len(problems) != 0 {
		t.Fatalf("ok = %v, problems = %v", ok, problems)
	}
	if len(results) != 3 {
		t.Fatalf("results = %d, want 3", len(results))
	}
	// 结果按任务顺序回填，方便前端稳定展示。
	want := []string{"a.example.com", "b.example.com", "c.example.com"}
	for i, domain := range want {
		if results[i].Domain != domain {
			t.Fatalf("results[%d] = %s, want %s", i, results[i].Domain, domain)
		}
		if results[i].Status != provider.StatusUpdated {
			t.Fatalf("results[%d].Status = %s", i, results[i].Status)
		}
	}
	if len(updater.calls) != 3 {
		t.Fatalf("updater called %d times, want 3", len(updater.calls))
	}
}

func TestRunUpdatesReportsFailures(t *testing.T) {
	updater := &stubUpdater{err: errors.New("boom")}
	jobs := []providerJob{{name: "DNSHE", domains: []string{"a.example.com"}, updater: updater}}
	syncer := NewSyncer(nil, logbuf.New(50))

	results, problems, ok := syncer.runUpdates(context.Background(), jobs, 600, "2001:db8::9")
	if ok {
		t.Fatal("expected ok = false")
	}
	if len(problems) != 1 {
		t.Fatalf("problems = %v", problems)
	}
	if results[0].Status != "failed" || results[0].Message != "boom" {
		t.Fatalf("result = %#v", results[0])
	}
}

func TestStartAsyncRejectsConcurrentRun(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := config.Default()
	cfg.IPv6.Source = "cmd"
	cfg.IPv6.Command = "sleep 1; echo 2001:db8::5"
	if err := config.Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	store, err := config.NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	syncer := NewSyncer(store, logbuf.New(50))

	if !syncer.StartAsync(true) {
		t.Fatal("第一次应启动成功")
	}
	if syncer.StartAsync(true) {
		t.Fatal("同步进行中时第二次应被拒绝")
	}

	deadline := time.Now().Add(5 * time.Second)
	for syncer.Snapshot().Running {
		if time.Now().After(deadline) {
			t.Fatal("等待同步结束超时")
		}
		time.Sleep(20 * time.Millisecond)
	}
}
