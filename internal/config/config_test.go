package config

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestCleanStringList(t *testing.T) {
	got := CleanStringList([]string{"a.example.com\n\n# comment\nb.example.com", "a.example.com"})
	want := []string{"a.example.com", "b.example.com"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func TestNormalizeDefaults(t *testing.T) {
	cfg := Default()
	cfg.Normalize()
	if cfg.IntervalSeconds != 300 {
		t.Fatalf("interval = %d", cfg.IntervalSeconds)
	}
	if cfg.TTL != 600 {
		t.Fatalf("ttl = %d", cfg.TTL)
	}
	if cfg.DNSHE.APIBaseURL != DefaultDNSHEBaseURL {
		t.Fatalf("base url = %q", cfg.DNSHE.APIBaseURL)
	}
	if cfg.DNSHE.Enable {
		t.Fatal("DNSHE should be disabled by default")
	}
	if cfg.Cloudflare.Enable {
		t.Fatal("Cloudflare should be disabled by default")
	}
	if cfg.Cloudflare.APIBaseURL != DefaultCloudflareAPIBase {
		t.Fatalf("cloudflare base url = %q", cfg.Cloudflare.APIBaseURL)
	}
	if cfg.IPv6.Source != "url" {
		t.Fatalf("ipv6 source = %q", cfg.IPv6.Source)
	}
}

func TestNormalizeClampsIntervalToMinimum(t *testing.T) {
	cfg := Default()
	cfg.IntervalSeconds = 1
	cfg.Normalize()
	if cfg.IntervalSeconds != MinIntervalSeconds {
		t.Fatalf("interval = %d, want %d", cfg.IntervalSeconds, MinIntervalSeconds)
	}
}

func TestNormalizeKeepsDefaultForMissingInterval(t *testing.T) {
	// 老配置文件缺 interval_seconds 时仍应回到 300 秒，而不是被钳到 30 秒。
	cfg := Default()
	cfg.IntervalSeconds = 0
	cfg.Normalize()
	if cfg.IntervalSeconds != 300 {
		t.Fatalf("interval = %d, want 300", cfg.IntervalSeconds)
	}
}

func TestStoreNotifiesChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.Changed():
		t.Fatal("unexpected change notification before save")
	default:
	}

	if err := store.Save(Default()); err != nil {
		t.Fatal(err)
	}
	select {
	case <-store.Changed():
	case <-time.After(time.Second):
		t.Fatal("no change notification after save")
	}

	// 通知是带缓冲的非阻塞投递，连续保存不能卡住调用方。
	for i := 0; i < 5; i++ {
		if err := store.Save(Default()); err != nil {
			t.Fatal(err)
		}
	}
}
