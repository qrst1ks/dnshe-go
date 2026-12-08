package logbuf

import (
	"io"
	"log/slog"
	"testing"
)

func TestAddfKeepsOnlyRecentEntries(t *testing.T) {
	restore := silenceSlog()
	defer restore()

	b := New(3)
	for i := 0; i < 5; i++ {
		b.Addf("INFO", "line %d", i)
	}

	list := b.List()
	if len(list) != 3 {
		t.Fatalf("entries = %d, want 3", len(list))
	}
	if list[0].Message != "line 2" || list[2].Message != "line 4" {
		t.Fatalf("unexpected entries: %#v", list)
	}
}

func TestAddfFormatsAndNormalizesLevel(t *testing.T) {
	restore := silenceSlog()
	defer restore()

	b := New(10)
	b.Addf("ERROR", "update %s failed: %v", "a.example.com", "boom")

	entry := b.List()[0]
	if entry.Message != "update a.example.com failed: boom" {
		t.Fatalf("message = %q", entry.Message)
	}
	if entry.Level != "ERROR" {
		t.Fatalf("level = %q", entry.Level)
	}
	if entry.Time == "" {
		t.Fatal("time should not be empty")
	}
}

func TestClear(t *testing.T) {
	restore := silenceSlog()
	defer restore()

	b := New(10)
	b.Addf("INFO", "hello")
	b.Clear()
	if got := b.List(); len(got) != 0 {
		t.Fatalf("entries = %#v, want empty", got)
	}
}

func TestListReturnsCopy(t *testing.T) {
	restore := silenceSlog()
	defer restore()

	b := New(10)
	b.Addf("INFO", "hello")
	list := b.List()
	list[0].Message = "mutated"
	if b.List()[0].Message != "hello" {
		t.Fatal("List 应返回副本，避免调用方改动内部状态")
	}
}

func TestSlogLevel(t *testing.T) {
	cases := map[string]slog.Level{
		"ERROR":   slog.LevelError,
		"fatal":   slog.LevelError,
		"WARN":    slog.LevelWarn,
		"debug":   slog.LevelDebug,
		"INFO":    slog.LevelInfo,
		"unknown": slog.LevelInfo,
	}
	for input, want := range cases {
		if got := slogLevel(input); got != want {
			t.Errorf("slogLevel(%q) = %v, want %v", input, got, want)
		}
	}
}

// silenceSlog 把默认 handler 换成丢弃输出，避免测试用例刷屏。
func silenceSlog() func() {
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(io.Discard, nil)))
	return func() { slog.SetDefault(prev) }
}
