// 职责: 把已校验的 AI 建议按轮次/会话身份存成加密文件（advice/c<公司 ID>/round、advice/c<公司 ID>/session），并用指纹判断是否仍然有效。
// 关联文件:
//   internal/server/biz/ri_ai_advisor.go
//   internal/server/biz/ri_disk_index.go
//   internal/server/biz/ri_attribution.go
//   internal/server/biz/ri_ai_settings.go
// 遵循的 Rules:
//   .agents/rules/go-general.md
//   .agents/rules/biz-services.md
//   .agents/rules/logging.md
// 注意事项:
//   一个范围一个文件，覆盖写（临时文件加 rename），沿用索引目录的 AEAD 封装，aad 绑定文件名。
//   文件名只由程序生成的哈希组成，不含可读标识；读写前校验文件名格式，目录和文件都用 Lstat 拒绝符号链接。
//   指纹取自授权后落入窗口的有序请求、轮次归属及用量版本；仅当旧快照仍是当前快照的严格前缀时展示旧建议。
//   round 的文件名不含用户，session 的文件名含调用者身份；inspect 在两种文件名里都有，不同权限范围互不覆盖。
//   定稿（final）只对 round 有意义：全部请求已结束且最后一次更新距今不少于 riAIFinalIdle；同格式的 final 记录不再看提示词版本和设置变化。
//   不兼容的记录格式一律按未命中处理，不能作为定稿或 stale 展示；只在下次生成成功时覆盖。
//   文件只含已校验的建议条目（统计与位置），不含会话正文；日志不记录条目内容。

package biz

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/looplj/axonhub/internal/authz"
	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/ent/project"
	"github.com/looplj/axonhub/internal/ent/request"
	"github.com/looplj/axonhub/internal/objects"
	"github.com/looplj/axonhub/internal/scopes"
)

const (
	// riAIFinalIdle is how long a finished round must stay untouched before its advice is final.
	riAIFinalIdle = 30 * time.Minute
	// riAIAdviceRetention is the sliding retention of an advice file, measured from its last modification or refresh.
	riAIAdviceRetention = 90 * 24 * time.Hour
	// riAITouchEvery limits how often a read refreshes a file's mtime.
	riAITouchEvery = time.Hour
	riAIRecordMax  = 256 << 10
	// Older records cannot prove which authorized window and round grouping produced the advice.
	riAIRecordVersion = 3

	riAIKindRound   = "round"
	riAIKindSession = "session"
)

var (
	riAIAdviceKinds = [...]string{riAIKindRound, riAIKindSession}
	riAIAdviceName  = regexp.MustCompile(`^[0-9a-f]{32}\.adv$`)
	riAICompanyDir  = regexp.MustCompile(`^c([1-9][0-9]*)$`)
)

// riAIRecord is the content of one advice file.
type riAIRecord struct {
	V             int             `json:"v"`
	FP            string          `json:"fp"`
	Count         int             `json:"count"`
	Members       string          `json:"members"`
	DH            string          `json:"dh"`
	Final         bool            `json:"final"`
	PromptVersion string          `json:"promptVersion"`
	Language      string          `json:"language"`
	GeneratedAt   time.Time       `json:"generatedAt"`
	Trimmed       bool            `json:"trimmed"`
	CoveredInput  int             `json:"coveredInput"`
	Summary       string          `json:"summary"`
	Items         json.RawMessage `json:"items"`
}

func (r *riAIRecord) result() riAIResult {
	return riAIResult{Summary: r.Summary, Items: r.Items, GeneratedAt: r.GeneratedAt, Trimmed: r.Trimmed, CoveredInput: r.CoveredInput}
}

// riAIScopeInfo is what the fingerprint and file name are made of. It holds no request bodies.
type riAIScopeInfo struct {
	Company     int // owner of Project; pays for the call
	Project     int
	Kind        string
	Identity    string
	Viewer      string
	Inspect     bool
	CallsHash   string
	Members     string
	Count       int
	PrefixHash  func(int) string // request-local; never retained by a worker or cache
	AllDone     bool
	LastUpdated time.Time
}

type (
	riAIScopeFunc       func(ctx context.Context, anchor objects.GUID, session bool) (*riAIScopeInfo, error)
	riAIAttributionFunc func(ctx context.Context, anchor objects.GUID, session bool, since, until *time.Time) (*RoundAttribution, error)
)

func riAIFinishedStatus(status request.Status) bool {
	return status == request.StatusCompleted || status == request.StatusFailed || status == request.StatusCanceled
}

// riAIScopeFromCalls fingerprints the authorized request rows of one round or session.
func riAIScopeFromCalls(calls []riAttributionCall, identity string, session bool) *riAIScopeInfo {
	info := &riAIScopeInfo{Kind: riAIKindRound, Identity: identity, AllDone: true}
	if session {
		info.Kind = riAIKindSession
	}

	info.Count = len(calls)
	info.PrefixHash = func(n int) string {
		sum := riAttributionPrefix(calls[:n])
		return hex.EncodeToString(sum[:])
	}

	members := sha256.New()
	for _, c := range calls {
		r := c.call.req
		fmt.Fprintf(members, "%s:%d:%d:%d\n", c.round.Type, c.round.ID, c.step, r.ID)

		if r.UpdatedAt.After(info.LastUpdated) {
			info.LastUpdated = r.UpdatedAt
		}

		if u := c.call.usage; u != nil {
			if u.UpdatedAt.After(info.LastUpdated) {
				info.LastUpdated = u.UpdatedAt
			}
		}

		if !riAIFinishedStatus(r.Status) {
			info.AllDone = false
		}
	}

	info.CallsHash = info.PrefixHash(len(calls))
	info.Members = hex.EncodeToString(members.Sum(nil))
	if len(calls) > 0 {
		info.Project = calls[0].call.req.ProjectID
	}

	return info
}

// aiScopeInfo authorizes the caller, loads the visible request rows and fingerprints them. It never parses a body.
func (s *RoundInsightService) aiScopeInfo(ctx context.Context, req riAIRequest, snapshot *riAISnapshot) (*riAIScopeInfo, error) {
	p, ok := authz.GetPrincipal(ctx)
	if !ok {
		return nil, nil
	}

	calls, rounds, truncated, identity, err := s.attributionScope(ctx, req.Anchor, req.Session)
	if err != nil || len(calls) == 0 {
		return nil, err
	}

	*snapshot = riAISnapshot{calls, rounds, truncated}
	projectID := calls[0].call.req.ProjectID // the window below may select nothing
	if req.Since != nil || req.Until != nil {
		calls, _ = riAttributionWindow(calls, req.Since, req.Until)
	}
	if !req.Session {
		// Different anchors can identify the same round. Its canonical identity is in the file name.
		calls = append([]riAttributionCall(nil), calls...)
		for i := range calls {
			calls[i].round = objects.GUID{}
		}
	}
	info := riAIScopeFromCalls(calls, identity, req.Session)
	info.Inspect = riCanInspect(ctx)
	info.Project = projectID

	// The rows above passed the caller's own checks; the owner of their department is a host fact.
	info.Company, err = authz.RunAsHost(ctx, s.entFromContext(ctx), "ai-advisor-company", func(hostCtx context.Context) (int, error) {
		p, err := ent.FromContext(hostCtx).Project.Query().Where(project.IDEQ(projectID)).Select(project.FieldCompanyID).Only(hostCtx)
		if err != nil {
			return 0, err
		}

		return p.CompanyID, nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to resolve the company of the round: %w", err)
	}

	if req.Session {
		info.Viewer = fmt.Sprintf("%d:%d:%d:%d", lo.FromPtr(p.UserID), lo.FromPtr(p.APIKeyID), int(p.Type), p.PluginInstallationID)
	}

	return info, nil
}

// fileName is the hash-only name of the scope's advice file. A round's file has no viewer: everyone allowed to
// see the round sees the same advice. Inspect is always part of the name.
func (i *riAIScopeInfo) fileName(language string) string {
	viewer := ""
	if i.Kind == riAIKindSession {
		viewer = i.Viewer
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%d|%s|%s|%s|%t|%s", i.Project, i.Kind, i.Identity, language, i.Inspect, viewer)))

	return hex.EncodeToString(sum[:16]) + ".adv"
}

// Window boundaries matter only when they change the selected calls.
func (i *riAIScopeInfo) fingerprint(n int, sendNames bool) string {
	hash := i.CallsHash
	if n != i.Count {
		hash = i.PrefixHash(n)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%t|%t", hash, i.Inspect, sendNames)))

	return hex.EncodeToString(sum[:])
}

// final reports whether the advice of this scope will not change any more.
func (i *riAIScopeInfo) final(now time.Time) bool {
	return i.Kind == riAIKindRound && i.AllDone && !i.LastUpdated.IsZero() && now.Sub(i.LastUpdated) >= riAIFinalIdle
}

// adviceDir returns the verified advice subdirectory, creating it when asked. A symlink or a directory open
// to other users is refused.
func (d *riDiskIndex) adviceDir(companyID int, kind string, create bool) (string, bool) {
	if d == nil || companyID <= 0 || (kind != riAIKindRound && kind != riAIKindSession) {
		return "", false
	}

	root := filepath.Join(d.root, "advice")
	company := filepath.Join(root, fmt.Sprintf("c%d", companyID))
	dir := filepath.Join(company, kind)

	if create && os.MkdirAll(dir, 0700) != nil {
		return "", false
	}

	for _, p := range []string{root, company, dir} {
		info, err := os.Lstat(p)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return "", false
		}

		if runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
			return "", false
		}
	}

	return dir, true
}

// loadAdvice reads one record. Missing, expired, oversized, non-regular, undecryptable and malformed files are misses.
func (d *riDiskIndex) loadAdvice(companyID int, kind, name string, now time.Time) (*riAIRecord, time.Time, bool) {
	if !riAIAdviceName.MatchString(name) {
		return nil, time.Time{}, false
	}

	dir, ok := d.adviceDir(companyID, kind, false)
	if !ok {
		return nil, time.Time{}, false
	}

	path := filepath.Join(dir, name)

	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > riAIRecordMax+64 || now.Sub(st.ModTime()) > riAIAdviceRetention {
		return nil, time.Time{}, false
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, time.Time{}, false
	}

	plain, err := d.box.Open(nil, nil, data, []byte(name))
	if err != nil {
		return nil, time.Time{}, false
	}

	var rec riAIRecord
	if json.Unmarshal(plain, &rec) != nil || rec.V != riAIRecordVersion || len(rec.Items) == 0 {
		return nil, time.Time{}, false
	}

	return &rec, st.ModTime(), true
}

// saveAdvice replaces the file atomically.
func (d *riDiskIndex) saveAdvice(companyID int, kind, name string, rec *riAIRecord) bool {
	if d == nil || !riAIAdviceName.MatchString(name) {
		return false
	}

	plain, err := json.Marshal(rec)
	if err != nil || len(plain) > riAIRecordMax {
		return false
	}

	dir, ok := d.adviceDir(companyID, kind, true)
	if !ok {
		return false
	}

	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return false
	}

	tmp := f.Name()
	defer os.Remove(tmp)

	_, err = f.Write(d.box.Seal(nil, nil, plain, []byte(name)))
	if e := f.Close(); err != nil || e != nil {
		return false
	}

	return os.Rename(tmp, filepath.Join(dir, name)) == nil
}

func (d *riDiskIndex) touchAdvice(companyID int, kind, name string, now time.Time) {
	if !riAIAdviceName.MatchString(name) {
		return
	}

	dir, ok := d.adviceDir(companyID, kind, false)
	if !ok {
		return
	}

	path := filepath.Join(dir, name)
	if st, err := os.Lstat(path); err == nil && st.Mode().IsRegular() {
		_ = os.Chtimes(path, now, now)
	}
}

// adviceCompanies lists the companies that have an advice directory.
func (d *riDiskIndex) adviceCompanies() []int {
	if d == nil {
		return nil
	}

	entries, err := os.ReadDir(filepath.Join(d.root, "advice"))
	if err != nil {
		return nil
	}

	var ids []int

	for _, e := range entries {
		if m := riAICompanyDir.FindStringSubmatch(e.Name()); m != nil && e.IsDir() {
			if id, err := strconv.Atoi(m[1]); err == nil {
				ids = append(ids, id)
			}
		}
	}

	return ids
}

// removeAdvice deletes the advice files of one company, or of every company when companyID is 0; with
// olderThan > 0 only those whose mtime is older than that.
func (d *riDiskIndex) removeAdvice(companyID int, olderThan time.Duration, now time.Time) int {
	companies := []int{companyID}
	if companyID == 0 {
		companies = d.adviceCompanies()
	}

	removed := 0

	for _, id := range companies {
		for _, kind := range riAIAdviceKinds {
			if dir, ok := d.adviceDir(id, kind, false); ok {
				removed += riAIRemoveFiles(dir, olderThan, now)
			}
		}
	}

	return removed
}

func riAIRemoveFiles(dir string, olderThan time.Duration, now time.Time) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}

	removed := 0

	for _, e := range entries {
		if !e.Type().IsRegular() || !strings.HasSuffix(e.Name(), ".adv") {
			continue
		}

		if olderThan > 0 {
			if info, err := e.Info(); err != nil || now.Sub(info.ModTime()) <= olderThan {
				continue
			}
		}

		if os.Remove(filepath.Join(dir, e.Name())) == nil {
			removed++
		}
	}

	return removed
}

// pruneAdvice drops advice files that were not written or read within the retention.
func (d *riDiskIndex) pruneAdvice() { d.removeAdvice(0, riAIAdviceRetention, time.Now()) }

// pruneDue reports whether prune would do work now, so callers can skip starting a goroutine.
func (d *riDiskIndex) pruneDue() bool {
	if d == nil {
		return false
	}

	d.mu.Lock()
	defer d.mu.Unlock()

	return !time.Now().Before(d.nextCleanup)
}

type riAIStoreEntry struct {
	rec     *riAIRecord
	loaded  time.Time
	touched time.Time
}

func riAIStoreKey(kind, name string) string { return kind + "/" + name }

// Keep a write watermark only while requests or workers for this file are alive.
type riAIWriter struct {
	name             string
	epoch, seq       uint64
	users, published uint64
}

func (st *riAIState) beginWrite(name string, epoch uint64) riAIWriter {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	slot := st.writers[name]
	if slot == nil {
		slot = &riAIWriter{name: name}
		st.writers[name] = slot
	}
	slot.users++
	slot.seq++
	return riAIWriter{name: name, epoch: epoch, seq: slot.seq}
}

func (st *riAIState) endWrite(w riAIWriter) {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	slot := st.writers[w.name]
	slot.users--
	if slot.users == 0 {
		delete(st.writers, w.name)
	}
}

func (st *riAIState) publish(index *riDiskIndex, w riAIWriter, kind string, rec *riAIRecord) {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	slot := st.writers[w.name]
	if w.epoch != st.epoch || w.seq <= slot.published {
		return
	}
	slot.published = w.seq
	st.writeRecord(index, kind, w.name, rec)
}

// readRecord returns the stored advice of a scope, from memory first and then from its file.
func (st *riAIState) readRecord(index *riDiskIndex, kind, name string) (*riAIRecord, bool) {
	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	now := st.now()
	key := riAIStoreKey(kind, name)

	st.mu.Lock()
	if e, ok := st.cache.Get(key); ok && e.rec.V == riAIRecordVersion && now.Sub(e.loaded) < riAICacheTTL {
		st.mu.Unlock()

		return e.rec, true
	}
	st.mu.Unlock()

	rec, mtime, ok := index.loadAdvice(st.company, kind, name, now)
	if !ok {
		return nil, false
	}

	st.mu.Lock()
	st.cache.Add(key, &riAIStoreEntry{rec: rec, loaded: now, touched: mtime})
	st.mu.Unlock()

	return rec, true
}

// touchRecord slides the retention of a file that was just served, at most once per riAITouchEvery.
func (st *riAIState) touchRecord(index *riDiskIndex, kind, name string) {
	now := st.now()

	st.mu.Lock()
	e, ok := st.cache.Get(riAIStoreKey(kind, name))
	due := ok && now.Sub(e.touched) >= riAITouchEvery

	if due {
		e.touched = now
	}
	st.mu.Unlock()

	if due {
		index.touchAdvice(st.company, kind, name, now)
	}
}

// writeRecord stores a record in memory and, when a private directory exists, on disk.
func (st *riAIState) writeRecord(index *riDiskIndex, kind, name string, rec *riAIRecord) {
	now := st.now()

	index.saveAdvice(st.company, kind, name, rec)

	st.mu.Lock()
	st.cache.Add(riAIStoreKey(kind, name), &riAIStoreEntry{rec: rec, loaded: now, touched: now})
	st.mu.Unlock()
}

// PurgePlatformAIAdvice deletes the stored advice files of the current company and their in-memory copies. Platform admin only.
func (s *RoundInsightService) PurgePlatformAIAdvice(ctx context.Context) (int, error) {
	if err := scopes.RequirePlatformAdmin(ctx); err != nil {
		return 0, err
	}

	companyID, err := riAICompany(ctx)
	if err != nil {
		return 0, err
	}

	st := s.aiState(companyID)

	st.storeMu.Lock()
	defer st.storeMu.Unlock()
	st.epoch++
	st.mu.Lock()
	st.cache.Purge()
	st.failures = map[string]riAIFailure{}
	st.mu.Unlock()

	return s.index.removeAdvice(companyID, 0, time.Now()), nil
}
