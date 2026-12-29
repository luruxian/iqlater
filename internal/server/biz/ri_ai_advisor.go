// 职责: 平台自有 AI 分析服务：缓存、去抖、合并并发、额度、熔断、用量统计，以及对模型输出的服务端校验。
// 关联文件:
//   internal/server/biz/ri_ai_settings.go
//   internal/server/biz/ri_ai_client.go
//   internal/server/biz/ri_ai_digest.go
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_disk_index.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   设置、熔断、并发、用量、缓存和诊断文件都按被诊断部门所属的公司拆开；只有在途任务总数由所有公司共享。
//   不写 ent 的 Request / UsageLog / Trace，不触发任何客户配额；后台 goroutine 只做 HTTP，不访问数据库。
//   模型只能引用 findings 的 id；证据及排查顺序由服务端从原始 findings 填入，不采用模型给出的数字或位置。
//   失败结果只带短码（unavailable/timeout/invalid_output/upstream_error），上游正文与密钥不进入返回值、错误或日志。
//   AdviseRound 先过可见性检查并取请求行算指纹，命中 ri_ai_store.go 里的已存建议就直接返回，不跑 TokenAttribution、不调模型；
//   指纹变了才跑归因，仅当授权快照追加时把旧建议标为 Stale 返回。同一 (文件名+指纹) 的重复请求合并；失败结果只在内存里短期缓存。

package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"

	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

const (
	riAICacheSize        = 256
	riAICacheTTL         = 6 * time.Hour
	riAIFailureTTL       = time.Minute
	riAIBreakerThreshold = 5
	riAIBreakerPause     = 2 * time.Minute
	riAIDebounceChange   = 0.2
	riAIMaxItems         = 8
	riAIMaxInflight      = 32
	riAIQueueAllowance   = 60 * time.Second
	riAIStateLimit       = 1024
)

// riAIRequest is what the caller asked for.
type riAIRequest struct {
	Anchor   objects.GUID
	Session  bool
	Since    *time.Time
	Until    *time.Time
	Language string
}

// riAIResult is a validated, customer-safe advice result.
type riAIResult struct {
	Summary      string          `json:"summary"`
	Items        json.RawMessage `json:"items"`
	GeneratedAt  time.Time       `json:"generatedAt"`
	Trimmed      bool            `json:"trimmed"`
	CoveredInput int             `json:"coveredInput"`
}

func (r riAIResult) advice(language string, stale bool) *RoundAIAdvice {
	at := r.GeneratedAt

	return &RoundAIAdvice{
		Status:      RoundAIAdviceReady,
		Summary:     r.Summary,
		Items:       objects.JSONRawMessage(r.Items),
		GeneratedAt: &at,
		Stale:       stale,
		Trimmed:     r.Trimmed,
		Language:    language,
	}
}

type riAIOutcome struct {
	Status string
	Reason string
}

type riAIFailure struct {
	outcome riAIOutcome
	until   time.Time
}

type riAIUsageDay struct {
	Date             string `json:"date"`
	Calls            int    `json:"calls"`
	CacheHits        int    `json:"cacheHits"`
	Failures         int    `json:"failures"`
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
	LatencyMs        int64  `json:"latencyMs"`
	LatencyCalls     int    `json:"latencyCalls"`
	LastError        string `json:"lastError"`
}

// riAIState is the running state of one company. Nothing in it is shared with another company.
type riAIState struct {
	company    int
	location   func() *time.Location // time zone of the usage day, the same one cost reports use
	settingsMu sync.Mutex
	now        func() time.Time

	mu           sync.Mutex
	cache        *lru.Cache[string, *riAIStoreEntry]
	inflight     map[string]struct{}
	failures     map[string]riAIFailure
	sem          chan struct{}
	semSize      int
	fails        int
	breakerUntil time.Time
	usage        riAIUsageDay
	reserved     int // estimates for concurrent in-flight calls, not reported as actual usage

	persistMu sync.Mutex
	storeMu   sync.Mutex // serializes disk/cache publication and purge; acquire before mu
	epoch     uint64
	writers   map[string]*riAIWriter
}

func newRIAIState(company int, location func() *time.Location) *riAIState {
	cache, _ := lru.New[string, *riAIStoreEntry](riAICacheSize)

	return &riAIState{
		company:  company,
		location: location,
		now:      time.Now,
		cache:    cache,
		inflight: map[string]struct{}{},
		failures: map[string]riAIFailure{},
		writers:  map[string]*riAIWriter{},
	}
}

// aiState returns the state of one company, creating it on first use.
func (s *RoundInsightService) aiState(companyID int) *riAIState {
	s.aiMu.Lock()
	defer s.aiMu.Unlock()

	st := s.aiStates[companyID]
	if st == nil {
		st = newRIAIState(companyID, func() *time.Location {
			if s.system == nil {
				return time.UTC
			}

			return s.system.TimeLocation(context.Background())
		})

		if s.aiStates == nil {
			s.aiStates = map[int]*riAIState{}
		}

		s.aiStates[companyID] = st
	}

	return st
}

// settingsChanged forgets state that depended on the previous configuration.
func (st *riAIState) settingsChanged() {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	st.epoch++
	st.mu.Lock()
	defer st.mu.Unlock()

	st.fails, st.breakerUntil = 0, time.Time{}
	st.failures = map[string]riAIFailure{}
	st.cache.Purge()
}

func (st *riAIState) today() string { return st.now().In(st.location()).Format("2006-01-02") }

func (st *riAIState) usageKey(date string) string { return fmt.Sprintf("%d|%s", st.company, date) }

// ensureUsage rolls the usage counters over to today, loading the persisted day on first use. Caller holds mu.
func (st *riAIState) ensureUsage(index *riDiskIndex) {
	date := st.today()
	if st.usage.Date == date {
		return
	}

	st.usage = riAIUsageDay{Date: date}

	if raw, ok := index.loadBlob("advuse", st.usageKey(date), 0); ok {
		var u riAIUsageDay
		if json.Unmarshal(raw, &u) == nil && u.Date == date {
			st.usage = u
		}
	}
}

// update applies fn to today's usage and persists it best-effort.
func (st *riAIState) update(index *riDiskIndex, fn func(u *riAIUsageDay) bool) bool {
	st.persistMu.Lock()
	defer st.persistMu.Unlock()

	st.mu.Lock()
	st.ensureUsage(index)
	ok := fn(&st.usage)
	snap := st.usage
	st.mu.Unlock()

	if index != nil {
		if raw, err := json.Marshal(snap); err == nil {
			index.saveBlob("advuse", st.usageKey(snap.Date), raw)
		}
	}

	return ok
}

func (st *riAIState) usageView(index *riDiskIndex, _ time.Time) PlatformAIAdvisorUsage {
	st.mu.Lock()
	defer st.mu.Unlock()

	st.ensureUsage(index)

	u := st.usage
	avg := 0

	if u.LatencyCalls > 0 {
		avg = int(u.LatencyMs / int64(u.LatencyCalls))
	}

	return PlatformAIAdvisorUsage{
		CallsToday:       u.Calls,
		CacheHitsToday:   u.CacheHits,
		FailuresToday:    u.Failures,
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		AvgLatencyMs:     avg,
		LastError:        u.LastError,
	}
}

// The upstream tokenizer is not known. Reserve the estimated input plus the
// output ceiling before dispatch, then settle against the returned usage.
// The caller of canReserve holds mu and has loaded today's counters.
func (st *riAIState) canReserve(cfg riAISettings, tokens int) bool {
	u := &st.usage
	return u.Calls < cfg.DailyCallLimit && tokens <= cfg.DailyTokenLimit-u.PromptTokens-u.CompletionTokens-st.reserved
}

func (st *riAIState) quotaLeft(index *riDiskIndex, cfg riAISettings, tokens int) bool {
	st.mu.Lock()
	defer st.mu.Unlock()

	st.ensureUsage(index)

	return st.canReserve(cfg, tokens)
}

func (st *riAIState) reserve(index *riDiskIndex, cfg riAISettings, tokens int) bool {
	return st.update(index, func(u *riAIUsageDay) bool {
		if !st.canReserve(cfg, tokens) {
			return false
		}

		u.Calls++
		st.reserved += tokens

		return true
	})
}

func (st *riAIState) finishCall(index *riDiskIndex, reserved int, latency time.Duration, prompt, completion int, code string) {
	st.update(index, func(u *riAIUsageDay) bool {
		st.reserved -= reserved
		u.PromptTokens += prompt
		u.CompletionTokens += completion
		u.LatencyMs += latency.Milliseconds()
		u.LatencyCalls++

		if code != "" {
			u.Failures++
			u.LastError = code
		}

		return true
	})
}

func (st *riAIState) countCacheHit(index *riDiskIndex) {
	st.update(index, func(u *riAIUsageDay) bool { u.CacheHits++; return true })
}

func (st *riAIState) breakerOpen() bool {
	st.mu.Lock()
	defer st.mu.Unlock()

	return st.now().Before(st.breakerUntil)
}

// noteResult feeds the circuit breaker: five failures in a row pause upstream calls for two minutes.
func (st *riAIState) noteResult(ok bool) {
	st.mu.Lock()
	defer st.mu.Unlock()

	if ok {
		st.fails, st.breakerUntil = 0, time.Time{}

		return
	}

	st.fails++
	if st.fails >= riAIBreakerThreshold {
		st.breakerUntil = st.now().Add(riAIBreakerPause)
	}
}

// acquire takes one of n concurrency slots, resizing the pool when the setting changed.
func (st *riAIState) acquire(ctx context.Context, n int) (func(), error) {
	st.mu.Lock()
	if st.sem == nil || st.semSize != n {
		st.sem, st.semSize = make(chan struct{}, n), n
	}

	ch := st.sem
	st.mu.Unlock()

	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func riAIKeyFor(cfg riAISettings, language string, inspect bool, digest string) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00%t\x00%t\x00%s\x00%s", riAIPromptVersion, cfg.Model, language, inspect, cfg.SendNames, cfg.PromptSuffix, digest)

	return hex.EncodeToString(h.Sum(nil))
}

func riAIFailed(reason string) *RoundAIAdvice {
	return &RoundAIAdvice{Status: RoundAIAdviceFailed, Reason: reason}
}

// AdviseRound returns the AI advice for a round or session. Stored advice whose fingerprint still matches is returned
// without any attribution or model call; otherwise attribution runs and generation happens in the background while
// the caller polls. A nil result means the target is not visible to the caller.
func (s *RoundInsightService) AdviseRound(ctx context.Context, anchor objects.GUID, session bool, since, until *time.Time, language string) (*RoundAIAdvice, error) {
	req := riAIRequest{Anchor: anchor, Session: session, Since: since, Until: until, Language: language}
	var snapshot riAISnapshot
	return s.advise(ctx, req, func(ctx context.Context, _ objects.GUID, _ bool) (*riAIScopeInfo, error) {
		return s.aiScopeInfo(ctx, req, &snapshot)
	},
		func(ctx context.Context, anchor objects.GUID, session bool, since, until *time.Time) (*RoundAttribution, error) {
			return s.tokenAttribution(ctx, anchor, session, false, since, until, &snapshot)
		})
}

func (s *RoundInsightService) advise(ctx context.Context, req riAIRequest, scopeFn riAIScopeFunc, attFn riAIAttributionFunc) (*RoundAIAdvice, error) {
	lang := riAILanguage(req.Language)
	with := func(a *RoundAIAdvice) *RoundAIAdvice { a.Language = lang; return a }

	// Authorization and the request rows come first; nothing below runs for a target the caller cannot see.
	info, err := scopeFn(ctx, req.Anchor, req.Session)
	if err != nil || info == nil {
		return nil, err
	}

	// Read the epoch before the settings, so that a change in between invalidates this request.
	st := s.aiState(info.Company)
	st.storeMu.Lock()
	epoch := st.epoch
	st.storeMu.Unlock()

	cfg, err := s.aiSettings(ctx, info.Company)
	if err != nil {
		log.Warn(ctx, "failed to load platform ai advisor settings")

		return with(riAIFailed(riAIReasonUnavailable)), nil
	}

	if !cfg.Enabled || !cfg.configured() {
		return with(&RoundAIAdvice{Status: RoundAIAdviceDisabled}), nil
	}
	if info.Count == 0 {
		return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonTooSmall}), nil
	}

	if s.index.pruneDue() {
		go s.index.prune()
	}

	kind, name := info.Kind, info.fileName(lang)
	fp := info.fingerprint(info.Count, cfg.SendNames)
	flight := name + "|" + fp
	// Check before reading the record: a finishing worker publishes the record
	// before clearing this flag. Polls need authorization, not another digest.
	st.mu.Lock()
	_, running := st.inflight[flight]
	st.mu.Unlock()

	var prior, candidate *riAIRecord
	writer := st.beginWrite(name, epoch)
	async := false
	defer func() {
		if !async {
			st.endWrite(writer)
		}
	}()

	if rec, ok := st.readRecord(s.index, kind, name); ok {
		switch {
		case rec.FP == fp && (rec.Final || rec.PromptVersion == riAIPromptVersion):
			st.touchRecord(s.index, kind, name)
			st.countCacheHit(s.index)

			return rec.result().advice(lang, false), nil
		case rec.FP != fp && rec.PromptVersion == riAIPromptVersion:
			if rec.Members == info.Members {
				candidate = rec
			}
			if rec.Count > 0 && rec.Count < info.Count && rec.FP == info.fingerprint(rec.Count, cfg.SendNames) {
				prior = rec
			}
		}
	}

	// While newer advice is being prepared, the earlier advice is shown as stale instead of a spinner.
	pending := func() *RoundAIAdvice {
		if prior != nil {
			return prior.result().advice(lang, true)
		}

		return with(&RoundAIAdvice{Status: RoundAIAdvicePending})
	}
	if running {
		return pending(), nil
	}

	att, err := attFn(ctx, req.Anchor, req.Session, req.Since, req.Until)
	if err != nil || att == nil {
		return nil, err
	}

	if att.Total == 0 {
		return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonTooSmall}), nil
	}
	if att.Processed < att.Total || len(att.Facts) == 0 {
		return pending(), nil
	}

	if att.Total < cfg.MinRequests || att.CoveredInput < cfg.MinInputTokens {
		return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonTooSmall}), nil
	}

	digest, err := riAIBuildDigest(att, cfg.SendNames, cfg.inputBudget())
	if err != nil {
		if errors.Is(err, errRIAIDigestTooBig) {
			return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonDigestTooBig}), nil
		}

		return with(riAIFailed(riAIReasonUnavailable)), nil
	}

	// Nothing to cite means nothing to ask: no model call, no quota, no usage record.
	if len(digest.Findings) == 0 {
		return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonNoFindings}), nil
	}

	now := st.now()
	dh := riAIKeyFor(cfg, lang, att.CanInspect, digest.Text)

	// Only the fingerprint moved (a row was touched) but the digest is identical: re-stamp the record, no model call.
	if candidate != nil && candidate.DH == dh {
		rec := *candidate
		rec.FP, rec.Final, rec.Count = fp, info.final(now), info.Count
		st.publish(s.index, writer, kind, &rec)
		st.countCacheHit(s.index)

		return rec.result().advice(lang, false), nil
	}

	st.mu.Lock()
	fail, hasFail := st.failures[flight]
	busy := s.aiInflight.Load() >= riAIMaxInflight
	st.mu.Unlock()

	if prior != nil && now.Sub(prior.GeneratedAt) < time.Duration(cfg.RegenerateMinutes)*time.Minute && riAIChangeRatio(prior.CoveredInput, att.CoveredInput) < riAIDebounceChange {
		st.countCacheHit(s.index)

		return prior.result().advice(lang, true), nil
	}

	if hasFail && now.Before(fail.until) {
		if prior != nil {
			return pending(), nil
		}

		return with(&RoundAIAdvice{Status: fail.outcome.Status, Reason: fail.outcome.Reason}), nil
	}

	estimate := digest.Tokens + riAIPromptTokens(cfg.PromptSuffix)
	if !st.quotaLeft(s.index, cfg, estimate+cfg.MaxOutputTokens) {
		if prior != nil {
			return pending(), nil
		}

		return with(&RoundAIAdvice{Status: RoundAIAdviceIneligible, Reason: riAIReasonQuota}), nil
	}

	if st.breakerOpen() || busy {
		if prior != nil {
			return pending(), nil
		}

		return with(riAIFailed(riAIReasonUnavailable)), nil
	}

	st.mu.Lock()
	// A concurrent request may have completed while this one was assembling
	// the facts. Do not reserve a second generation for the same snapshot.
	if e, ok := st.cache.Peek(riAIStoreKey(kind, name)); ok && e.rec.V == riAIRecordVersion && e.rec.FP == fp && (e.rec.Final || e.rec.PromptVersion == riAIPromptVersion) && now.Sub(e.loaded) < riAICacheTTL {
		st.mu.Unlock()
		st.countCacheHit(s.index)
		return e.rec.result().advice(lang, false), nil
	}
	if _, dup := st.inflight[flight]; dup {
		st.mu.Unlock()

		return pending(), nil
	}

	if s.aiInflight.Add(1) > riAIMaxInflight {
		s.aiInflight.Add(-1)
		st.mu.Unlock()

		return pending(), nil
	}
	st.inflight[flight] = struct{}{}
	st.mu.Unlock()

	info.PrefixHash = nil
	job := riAIJob{
		company:      info.Company,
		writer:       writer,
		key:          flight,
		kind:         kind,
		fp:           fp,
		dh:           dh,
		scope:        *info,
		cfg:          cfg,
		system:       riAISystemPrompt(lang, cfg.PromptSuffix),
		user:         riAIUserMessage(lang, digest.Text),
		findings:     digest.Findings,
		language:     lang,
		trimmed:      digest.Trimmed,
		coveredInput: att.CoveredInput,
		estimate:     estimate,
	}

	async = true
	go s.runAdvice(context.WithoutCancel(ctx), job)

	return pending(), nil
}

func riAIChangeRatio(old, now int) float64 {
	if old <= 0 {
		if now <= 0 {
			return 0
		}

		return 1
	}

	d := now - old
	if d < 0 {
		d = -d
	}

	return float64(d) / float64(old)
}

type riAIJob struct {
	company      int
	writer       riAIWriter
	key          string
	kind         string
	fp, dh       string
	scope        riAIScopeInfo
	cfg          riAISettings
	system, user string
	findings     map[string]riAIFinding
	language     string
	trimmed      bool
	coveredInput int
	estimate     int
}

func (s *RoundInsightService) runAdvice(ctx context.Context, job riAIJob) {
	defer s.aiInflight.Add(-1)

	st := s.aiState(job.company)
	defer st.endWrite(job.writer)

	var (
		res     riAIResult
		outcome riAIOutcome
	)

	func() {
		defer func() {
			if r := recover(); r != nil {
				log.Error(ctx, "platform ai advisor panicked", log.Any("panic", fmt.Sprint(r)))

				outcome = riAIOutcome{Status: RoundAIAdviceFailed, Reason: riAIReasonUnavailable}
			}
		}()

		res, outcome = s.generateAdvice(ctx, job)
	}()

	now := st.now()

	// Publish the result before leaving the in-flight set so a poll never sees neither.
	if outcome.Status == RoundAIAdviceReady {
		st.publish(s.index, job.writer, job.kind, &riAIRecord{
			Count: job.scope.Count, Members: job.scope.Members,
			V: riAIRecordVersion, FP: job.fp, DH: job.dh, Final: job.scope.final(now), PromptVersion: riAIPromptVersion, Language: job.language,
			GeneratedAt: res.GeneratedAt, Trimmed: res.Trimmed, CoveredInput: res.CoveredInput, Summary: res.Summary, Items: res.Items,
		})
	}

	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	st.mu.Lock()
	delete(st.inflight, job.key)

	if outcome.Status == RoundAIAdviceReady {
		delete(st.failures, job.key)
	} else if outcome.Reason != riAIReasonQuota && job.writer.epoch == st.epoch {
		if len(st.failures) > riAIStateLimit {
			for k, v := range st.failures {
				if now.After(v.until) {
					delete(st.failures, k)
				}
			}
		}

		st.failures[job.key] = riAIFailure{outcome: outcome, until: now.Add(riAIFailureTTL)}
	}
	st.mu.Unlock()
}
func (s *RoundInsightService) generateAdvice(ctx context.Context, job riAIJob) (riAIResult, riAIOutcome) {
	st := s.aiState(job.company)
	cfg := job.cfg
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second

	ctx, cancel := context.WithTimeout(ctx, timeout+riAIQueueAllowance)
	defer cancel()

	fail := func(reason string) (riAIResult, riAIOutcome) {
		return riAIResult{}, riAIOutcome{Status: RoundAIAdviceFailed, Reason: reason}
	}

	release, err := st.acquire(ctx, cfg.Concurrency)
	if err != nil {
		return fail(riAIReasonTimeout)
	}
	defer release()

	st.storeMu.Lock()
	invalidated := job.writer.epoch != st.epoch
	st.storeMu.Unlock()
	if invalidated {
		return fail(riAIReasonUnavailable)
	}

	if st.breakerOpen() {
		return fail(riAIReasonUnavailable)
	}

	key, err := s.aiKey(cfg)
	if err != nil {
		return fail(riAIReasonUnavailable)
	}

	reserved := job.estimate + cfg.MaxOutputTokens
	if !st.reserve(s.index, cfg, reserved) {
		return riAIResult{}, riAIOutcome{Status: RoundAIAdviceIneligible, Reason: riAIReasonQuota}
	}
	var latency time.Duration
	prompt, completion, outcomeCode := job.estimate, 0, riAIReasonUnavailable
	defer func() { st.finishCall(s.index, reserved, latency, prompt, completion, outcomeCode) }()

	resp, err := riAIChat(ctx, riAIEndpoint{BaseURL: cfg.BaseURL, Key: key, Model: cfg.Model, MaxTokens: cfg.MaxOutputTokens, Timeout: timeout}, job.system, job.user)
	if err != nil {
		var status int
		outcomeCode, status, latency = riAIErrorParts(err)

		st.noteResult(false)
		log.Warn(ctx, "platform ai advisor call failed", log.String("reason", outcomeCode), log.Int("status", status), log.Duration("duration", latency))

		return fail(outcomeCode)
	}

	latency, prompt, completion = resp.Latency, resp.PromptTokens, resp.CompletionTokens
	if prompt == 0 {
		prompt = job.estimate
	}

	if completion == 0 {
		completion = riTokens(riUTF16Length(resp.Content))
	}

	items, summary, err := riAIValidateOutput(resp.Content, job.findings)
	if err != nil {
		outcomeCode = riAIReasonInvalidOutput
		st.noteResult(false)
		log.Warn(ctx, "platform ai advisor output rejected", log.String("reason", riAIReasonInvalidOutput), log.Duration("duration", resp.Latency))

		return fail(riAIReasonInvalidOutput)
	}

	outcomeCode = ""
	st.noteResult(true)

	return riAIResult{Summary: summary, Items: items, GeneratedAt: st.now().UTC(), Trimmed: job.trimmed, CoveredInput: job.coveredInput},
		riAIOutcome{Status: RoundAIAdviceReady}
}

func riAIErrorParts(err error) (code string, status int, latency time.Duration) {
	var ce *riAICallError
	if errors.As(err, &ce) {
		return ce.Reason, ce.Status, ce.Latency
	}

	return riAIReasonUnavailable, 0, 0
}

type riAIModelItem struct {
	Ref        string `json:"ref"`
	Title      string `json:"title"`
	Why        string `json:"why"`
	Action     string `json:"action"`
	Confidence string `json:"confidence"`
}

type riAIEvidence struct {
	Kind           string `json:"kind"`
	Label          string `json:"label"`
	RoundID        string `json:"roundID"`
	Step           int    `json:"step"`
	Position       int    `json:"position"`
	ToStep         int    `json:"toStep,omitempty"`
	Count          int    `json:"count,omitempty"`
	PeakTokens     int    `json:"peakTokens,omitempty"`
	ObservedTokens int    `json:"observedTokens,omitempty"`
}

// riAIEvidenceFor builds the location of a finding. The numbers always come from the finding, never from the model.
func riAIEvidenceFor(f riAIFinding) riAIEvidence {
	step := f.Step
	if f.FromStep > 0 {
		step = f.FromStep
	}

	ev := riAIEvidence{
		Kind: f.Kind, Label: riAISanitizeText(f.Label, 80), RoundID: f.RoundID, Step: step, Position: f.Position,
		Count: f.Count, PeakTokens: f.PeakTokens, ObservedTokens: f.ObservedTokens,
	}
	if riAIPercentage.MatchString(ev.Label) {
		ev.Label = ""
	}

	if f.ToStep > step {
		ev.ToStep = f.ToStep
	}

	return ev
}

type riAIItem struct {
	ID         string         `json:"id"`
	Title      string         `json:"title"`
	Why        string         `json:"why"`
	Action     string         `json:"action"`
	Confidence string         `json:"confidence"`
	Evidence   []riAIEvidence `json:"evidence"`
}

var (
	riAIUnsafeFragments = regexp.MustCompile(`(?i)https?://|\]\(|<|>`)
	riAIHTMLTag         = regexp.MustCompile(`<[^<>]*>`)
	riAIPercentage      = regexp.MustCompile(`(?i)[%％﹪٪‰]|百\s*分\s*[之比点]|(?:^|[^a-z])(?:per[ -]?cent(?:age)?s?|pct)\b`)
	riAICostClaim       = regexp.MustCompile(`(?i)成本|费用|占比|预计影响|\b(?:costs?|savings?|prices?|billing|predicted impact|estimated impact)\b|[$￥¥€£]\s*\p{Nd}|\p{Nd}\s*(?:美元|元|usd\b|dollars?\b)`)
	// Match metrics, not digits in names such as tool-1, window4.js or UTF-8.
	riAIProseMetric = regexp.MustCompile(`(?i)(?:\bsteps?|步骤|#)\s*[:：]?\s*\p{Nd}|第[二三四五六七八九十百千][一二三四五六七八九十百千零]*步|` +
		`\p{Nd}\s*(?:[km千万亿]\s*)?(?:个\s*)?(?:步|次|令牌|(?:(?:input|output|输入|输出)\s*)?tokens?\b)|\btokens?\s*[:=：]\s*\p{Nd}`)
)

// riAISanitizeText removes control characters and link or markup fragments, then truncates to max runes.
func riAISanitizeText(s string, max int) string {
	s = riAIHTMLTag.ReplaceAllString(riAIClean(s, 0), " ")

	for {
		next := riAIUnsafeFragments.ReplaceAllString(s, "")
		if next == s {
			break
		}

		s = next
	}

	return riAIClean(s, max)
}

func riAILevel(s string) string {
	switch v := strings.ToLower(strings.TrimSpace(s)); v {
	case "high", "medium", "low":
		return v
	}

	return ""
}

func riAIStripFence(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "```") {
		s = strings.TrimPrefix(s, "```")
		s = strings.TrimPrefix(s, "json")
		s = strings.TrimSuffix(strings.TrimSpace(s), "```")
	}

	return strings.TrimSpace(s)
}

func riAIInvalidProse(s string) bool {
	return riAIPercentage.MatchString(s) || riAICostClaim.MatchString(s) || riAIProseMetric.MatchString(s)
}

// riAIValidateOutput keeps the first valid action per reference in investigation order.
func riAIValidateOutput(content string, findings map[string]riAIFinding) (json.RawMessage, string, error) {
	var out struct {
		Summary string          `json:"summary"`
		Items   []riAIModelItem `json:"items"`
	}

	if err := json.Unmarshal([]byte(riAIStripFence(content)), &out); err != nil {
		return nil, "", errors.New("output is not valid JSON")
	}

	items := make([]riAIItem, 0, min(len(out.Items), len(findings)))
	seen := map[string]bool{}

	for _, m := range out.Items {
		f, ok := findings[strings.TrimSpace(m.Ref)]
		if !ok || seen[f.ID] {
			continue
		}

		confidence := riAILevel(m.Confidence)
		title := riAISanitizeText(m.Title, 60)
		why := riAISanitizeText(m.Why, 300)
		action := riAISanitizeText(m.Action, 300)

		if confidence == "" || title == "" || action == "" {
			continue
		}

		if riAIInvalidProse(title) || riAIInvalidProse(why) || riAIInvalidProse(action) {
			continue
		}

		seen[f.ID] = true

		items = append(items, riAIItem{
			ID:         f.ID, // replaced by the public item id after sorting
			Title:      title,
			Why:        why,
			Action:     action,
			Confidence: confidence,
			Evidence:   []riAIEvidence{riAIEvidenceFor(f)},
		})
	}

	if len(items) == 0 {
		return nil, "", errors.New("no valid items")
	}

	sort.SliceStable(items, func(i, j int) bool { return findings[items[i].ID].Order < findings[items[j].ID].Order })

	if len(items) > riAIMaxItems {
		items = items[:riAIMaxItems]
	}

	for i := range items {
		items[i].ID = fmt.Sprintf("a%d", i+1)
	}

	raw, err := json.Marshal(items)
	if err != nil {
		return nil, "", err
	}

	summary := riAISanitizeText(out.Summary, 300)
	if riAIInvalidProse(summary) {
		summary = ""
	}

	return raw, summary, nil
}

// riAITestFacts is a hard-coded, customer-free digest source for the admin connection test.
const riAITestFacts = `{"scope":"round","cache":{"breaks":[{"roundID":"gid://axonhub/round/1","step":4,"position":2,"uncachedDelta":21000}]},` +
	`"growth":{"firstInput":18000,"lastInput":96000},"bigBlocks":[{"roundID":"gid://axonhub/round/1","step":2,"position":7,"tokens":14000,"label":"tool_result"}],` +
	`"rounds":[],"findings":[` +
	`{"id":"f1","kind":"cache_break","observedTokens":21000,"roundID":"gid://axonhub/round/1","step":4,"position":2,"label":"unknown"},` +
	`{"id":"f2","kind":"big_block","observedTokens":14000,"roundID":"gid://axonhub/round/1","step":2,"position":7,"label":"tool_result"}]}`

// TestPlatformAIAdvisor sends one synthetic digest through the same client and validation. Platform admin only.
func (s *RoundInsightService) TestPlatformAIAdvisor(ctx context.Context) (*PlatformAIAdvisorTestResult, error) {
	if err := scopes.RequirePlatformAdmin(ctx); err != nil {
		return nil, err
	}

	companyID, err := riAICompany(ctx)
	if err != nil {
		return nil, err
	}

	cfg, err := s.aiSettings(ctx, companyID)
	if err != nil {
		return &PlatformAIAdvisorTestResult{Message: "settings unavailable"}, nil
	}

	if !cfg.configured() {
		return &PlatformAIAdvisorTestResult{Message: "not configured"}, nil
	}

	key, err := s.aiKey(cfg)
	if err != nil {
		return &PlatformAIAdvisorTestResult{Message: "key unavailable"}, nil
	}

	att := &RoundAttribution{Total: 12, Processed: 12, Rounds: 1, Input: 120000, Cached: 90000, CoveredInput: 100000, First: 30000, Repeated: 70000, Facts: objects.JSONRawMessage(riAITestFacts)}

	digest, err := riAIBuildDigest(att, true, 1<<30)
	if err != nil {
		return &PlatformAIAdvisorTestResult{Message: "unavailable"}, nil
	}

	st := s.aiState(companyID)
	timeout := time.Duration(cfg.TimeoutSeconds) * time.Second

	reserved := digest.Tokens + riAIPromptTokens(cfg.PromptSuffix) + cfg.MaxOutputTokens
	if !st.reserve(s.index, cfg, reserved) {
		return &PlatformAIAdvisorTestResult{Message: "daily quota exceeded"}, nil
	}

	resp, err := riAIChat(ctx, riAIEndpoint{BaseURL: cfg.BaseURL, Key: key, Model: cfg.Model, MaxTokens: cfg.MaxOutputTokens, Timeout: timeout},
		riAISystemPrompt("en", cfg.PromptSuffix), riAIUserMessage("en", digest.Text))
	if err != nil {
		code, status, latency := riAIErrorParts(err)

		st.finishCall(s.index, reserved, latency, 0, 0, code)
		log.Warn(ctx, "platform ai advisor test failed", log.String("reason", code), log.Int("status", status), log.Duration("duration", latency))

		msg := "unavailable"

		var ce *riAICallError
		if errors.As(err, &ce) {
			msg = ce.shortMessage()
		}

		return &PlatformAIAdvisorTestResult{LatencyMs: int(latency.Milliseconds()), Message: msg}, nil
	}

	_, _, verr := riAIValidateOutput(resp.Content, digest.Findings)
	valid := verr == nil

	code := ""
	if !valid {
		code = riAIReasonInvalidOutput
	}

	st.finishCall(s.index, reserved, resp.Latency, resp.PromptTokens, resp.CompletionTokens, code)

	msg := "ok"
	if !valid {
		msg = "invalid output"
	}

	return &PlatformAIAdvisorTestResult{
		Success:          true,
		LatencyMs:        int(resp.Latency.Milliseconds()),
		PromptTokens:     resp.PromptTokens,
		CompletionTokens: resp.CompletionTokens,
		OutputValid:      valid,
		Message:          msg,
	}, nil
}
