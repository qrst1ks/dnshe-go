package ddns

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/qrst1ks/dnshe-go/internal/cloudflare"
	"github.com/qrst1ks/dnshe-go/internal/config"
	"github.com/qrst1ks/dnshe-go/internal/dnshe"
	"github.com/qrst1ks/dnshe-go/internal/logbuf"
	"github.com/qrst1ks/dnshe-go/internal/provider"
)

type RecordResult struct {
	Time       string `json:"time"`
	Provider   string `json:"provider"`
	Domain     string `json:"domain"`
	RecordType string `json:"record_type"`
	IP         string `json:"ip"`
	OldIP      string `json:"old_ip,omitempty"`
	RecordID   string `json:"record_id,omitempty"`
	Status     string `json:"status"`
	Message    string `json:"message,omitempty"`
}

type providerJob struct {
	name    string
	domains []string
	updater provider.Updater
}

type updateTask struct {
	job    providerJob
	domain string
}

const (
	// runTimeout 是单轮同步的总超时。域名多时逐个等 20 秒会把 Running 标志
	// 占住太久，期间的定时 tick 全部被丢弃。
	runTimeout = 2 * time.Minute
	// maxConcurrentUpdates 限制同时在飞的更新请求，避免把服务商 API 打出限流。
	maxConcurrentUpdates = 4
)

type Status struct {
	Running          bool           `json:"running"`
	LastRunStartedAt string         `json:"last_run_started_at,omitempty"`
	LastRunEndedAt   string         `json:"last_run_ended_at,omitempty"`
	LastDurationMs   int64          `json:"last_duration_ms,omitempty"`
	LastError        string         `json:"last_error,omitempty"`
	CurrentIPv6      string         `json:"current_ipv6,omitempty"`
	Results          []RecordResult `json:"results"`
}

type Syncer struct {
	store *config.Store
	logs  *logbuf.Buffer

	mu     sync.Mutex
	status Status
	cache  map[string]string
}

func NewSyncer(store *config.Store, logs *logbuf.Buffer) *Syncer {
	return &Syncer{
		store: store,
		logs:  logs,
		cache: map[string]string{},
	}
}

func (s *Syncer) Snapshot() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneStatus(s.status)
}

// RunLoop 按配置的间隔周期同步。fixedInterval > 0 时优先使用它（对应 -f 参数），
// 否则每轮重新读取配置，配置保存后会立即按新间隔重排下一次同步。
func (s *Syncer) RunLoop(ctx context.Context, fixedInterval time.Duration) {
	s.RunOnce(ctx, true)
	for {
		interval := resolveInterval(fixedInterval, s.store.Get().IntervalSeconds)
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			s.logs.Addf("INFO", "dnshe-go stopped")
			return
		case <-s.store.Changed():
			timer.Stop()
			s.logs.Addf("INFO", "config changed, sync schedule reset")
			continue
		case <-timer.C:
		}
		s.RunOnce(ctx, false)
	}
}

// resolveInterval 决定本轮等待时长。fixed > 0 表示命令行强制覆盖，
// 此时忽略配置变更；否则取配置值，兜底 5 分钟。
func resolveInterval(fixed time.Duration, configSeconds int) time.Duration {
	if fixed > 0 {
		return fixed
	}
	if configSeconds <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(configSeconds) * time.Second
}

// RunOnce 同步一次。已有同步在跑时直接返回当前状态，不会重复执行。
func (s *Syncer) RunOnce(ctx context.Context, force bool) Status {
	if !s.tryStart() {
		s.logs.Addf("WARN", "sync already running")
		return s.Snapshot()
	}
	return s.runOnce(ctx, force)
}

// StartAsync 在后台启动一次同步，返回是否真的启动了。
// 调用方可以据此在已有同步时给出明确反馈，而不是静默丢弃请求。
func (s *Syncer) StartAsync(force bool) bool {
	if !s.tryStart() {
		return false
	}
	go s.runOnce(context.Background(), force)
	return true
}

// runOnce 假定调用方已经通过 tryStart 占位，负责在结束时释放。
func (s *Syncer) runOnce(ctx context.Context, force bool) Status {
	started := time.Now()
	status := Status{
		Running:          true,
		LastRunStartedAt: started.Format(time.RFC3339),
	}
	s.setStatus(status)
	defer func() {
		ended := time.Now()
		status.Running = false
		status.LastRunEndedAt = ended.Format(time.RFC3339)
		status.LastDurationMs = ended.Sub(started).Milliseconds()
		s.setStatus(status)
		s.finish()
	}()

	cfg := s.store.Get()
	jobs, problems := buildProviderJobs(cfg)
	for _, problem := range problems {
		s.logs.Addf("ERROR", "%s", problem)
	}

	ip, err := ResolveIPv6(ctx, cfg.IPv6)
	if err != nil {
		msg := fmt.Sprintf("resolve IPv6 failed: %v", err)
		status.LastError = strings.Join(append(problems, msg), "; ")
		s.logs.Addf("ERROR", "%s", msg)
		return status
	}
	status.CurrentIPv6 = ip

	if len(jobs) == 0 {
		if len(problems) == 0 {
			s.logs.Addf("INFO", "no DNS provider enabled, IPv6 resolved without updates")
			return status
		}
		status.LastError = strings.Join(problems, "; ")
		return status
	}

	if !force && s.cache["AAAA"] == ip {
		s.logs.Addf("INFO", "IPv6 unchanged: %s", maskIP(ip))
		status.LastError = strings.Join(problems, "; ")
		return status
	}

	s.logs.Addf("INFO", "sync started")
	results, jobProblems, jobsOK := s.runUpdates(ctx, jobs, cfg.TTL, ip)
	status.Results = results
	problems = append(problems, jobProblems...)
	if jobsOK {
		s.cache["AAAA"] = ip
	}
	if len(problems) == 0 {
		s.logs.Addf("INFO", "sync finished in %dms", time.Since(started).Milliseconds())
	} else {
		status.LastError = strings.Join(problems, "; ")
	}
	return status
}

func buildProviderJobs(cfg config.Config) ([]providerJob, []string) {
	var jobs []providerJob
	var problems []string

	if cfg.DNSHE.Enable {
		domains := cfg.DNSHE.DomainsClean()
		switch {
		case cfg.DNSHE.APIKey == "" || cfg.DNSHE.APISecret == "":
			problems = append(problems, "DNSHE API key/secret not configured")
		case len(domains) == 0:
			problems = append(problems, "DNSHE has no domains configured")
		default:
			jobs = append(jobs, providerJob{
				name:    "DNSHE",
				domains: domains,
				updater: dnshe.NewClient(cfg.DNSHE),
			})
		}
	}

	if cfg.Cloudflare.Enable {
		domains := cfg.Cloudflare.DomainsClean()
		switch {
		case cfg.Cloudflare.APIToken == "":
			problems = append(problems, "Cloudflare API token not configured")
		case len(domains) == 0:
			problems = append(problems, "Cloudflare has no domains configured")
		default:
			jobs = append(jobs, providerJob{
				name:    "Cloudflare",
				domains: domains,
				updater: cloudflare.NewClient(cfg.Cloudflare),
			})
		}
	}

	return jobs, problems
}

// runUpdates 并发更新所有域名，并给整轮同步加一个总超时。
// 每个任务只写自己下标的结果，因此不需要额外加锁。
func (s *Syncer) runUpdates(ctx context.Context, jobs []providerJob, ttl int, ip string) ([]RecordResult, []string, bool) {
	runCtx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()

	var tasks []updateTask
	for _, job := range jobs {
		for _, domain := range job.domains {
			tasks = append(tasks, updateTask{job: job, domain: domain})
		}
	}

	results := make([]RecordResult, len(tasks))
	messages := make([]string, len(tasks))
	failures := make([]bool, len(tasks))

	sem := make(chan struct{}, maxConcurrentUpdates)
	var wg sync.WaitGroup
	for i, task := range tasks {
		wg.Add(1)
		go func(i int, task updateTask) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-runCtx.Done():
				results[i], messages[i], failures[i] = failureRecord(task, runCtx.Err())
				return
			}
			results[i], messages[i], failures[i] = s.updateOne(runCtx, task, ttl, ip)
		}(i, task)
	}
	wg.Wait()

	ok := true
	problems := make([]string, 0, len(tasks))
	for i := range tasks {
		if failures[i] {
			ok = false
		}
		if messages[i] != "" {
			problems = append(problems, messages[i])
		}
	}
	return results, problems, ok
}

func (s *Syncer) updateOne(ctx context.Context, task updateTask, ttl int, ip string) (RecordResult, string, bool) {
	const recordType = "AAAA"
	result, err := task.job.updater.EnsureRecord(ctx, task.domain, recordType, ip, ttl)
	record := RecordResult{
		Time:       time.Now().Format(time.RFC3339),
		Provider:   task.job.name,
		Domain:     task.domain,
		RecordType: recordType,
		IP:         ip,
		OldIP:      result.OldIP,
		RecordID:   result.RecordID,
		Status:     result.Status,
	}
	if err != nil {
		record.Status = "failed"
		record.Message = err.Error()
		s.logs.Addf("ERROR", "update %s %s via %s failed: %v", task.domain, recordType, task.job.name, err)
		return record, fmt.Sprintf("%s %s (%s) failed: %v", task.domain, recordType, task.job.name, err), true
	}
	switch result.Status {
	case provider.StatusUpdated:
		s.logs.Addf("INFO", "updated %s %s via %s: %s -> %s", task.domain, recordType, task.job.name, maskIP(result.OldIP), maskIP(ip))
	case provider.StatusCreated:
		s.logs.Addf("INFO", "created %s %s via %s: %s", task.domain, recordType, task.job.name, maskIP(ip))
	default:
		s.logs.Addf("INFO", "unchanged %s %s via %s: %s", task.domain, recordType, task.job.name, maskIP(ip))
	}
	return record, "", false
}

func failureRecord(task updateTask, err error) (RecordResult, string, bool) {
	if err == nil {
		err = errors.New("canceled")
	}
	record := RecordResult{
		Time:       time.Now().Format(time.RFC3339),
		Provider:   task.job.name,
		Domain:     task.domain,
		RecordType: "AAAA",
		Status:     "failed",
		Message:    err.Error(),
	}
	return record, fmt.Sprintf("%s AAAA (%s) failed: %v", task.domain, task.job.name, err), true
}

func (s *Syncer) tryStart() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.status.Running {
		return false
	}
	s.status.Running = true
	return true
}

func (s *Syncer) finish() {
	s.mu.Lock()
	s.status.Running = false
	s.mu.Unlock()
}

func (s *Syncer) setStatus(status Status) {
	s.mu.Lock()
	s.status = cloneStatus(status)
	s.mu.Unlock()
}

func cloneStatus(status Status) Status {
	status.Results = append([]RecordResult(nil), status.Results...)
	return status
}
