package ddns

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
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
