// 职责: 在专用持久卷复用轮次边界与短预览，不保存请求、返回正文或附件。
// 关联文件:
//   internal/server/biz/round_sessions.go
//   internal/server/biz/ri_preheat.go
//   internal/server/biz/cc_links.go
// 注意事项: 命中前仍按调用者权限查请求。索引只作可重建缓存，失败回退实时解析。
//   Claude Code 委派记录用独立的 cc-turn-v1- 前缀和结构，不读写 turn-v1- 文件：
//   后者可能已存有 Harness 解析器对同一请求的结果，里面没有委派信息。

package biz

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/looplj/axonhub/internal/ent"
	"github.com/looplj/axonhub/internal/log"
	"github.com/looplj/axonhub/internal/objects"
)

type riCacheRound struct {
	Project int
	ID      objects.GUID
}
type riDiskIndex struct {
	root        string
	box         cipher.AEAD
	mu          sync.Mutex
	nextCleanup time.Time
}
type riAssignment struct {
	ID, Name string
	Digest   [32]byte
}
type riTurnRecord struct {
	Ordinal          int
	Query            string
	Digest, Parent   [32]byte
	Title, Auxiliary bool
	Assignments      []riAssignment
}

func (s *RoundInsightService) configureIndex() {
	if dir := os.Getenv("IQLATER_ROUND_INDEX_DIR"); dir != "" {
		if err := s.enableIndex(dir); err != nil {
			log.Warn(context.Background(), "round_index.unavailable", log.Cause(err))
		}
	}
}
func (s *RoundInsightService) enableIndex(dir string) error {
	if !filepath.IsAbs(dir) {
		return fmt.Errorf("index requires absolute path")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("private directory required")
	}
	path := filepath.Join(dir, ".local-key")
	key, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return err
		}
		f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if e != nil {
			return e
		}
		_, e = f.Write(key)
		if closeErr := f.Close(); closeErr != nil {
			return closeErr
		}
		if e != nil {
			return e
		}
	} else if err != nil {
		return err
	}
	if len(key) != 32 {
		return fmt.Errorf("invalid index key length")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return err
	}
	s.index = &riDiskIndex{root: dir, box: box}
	return nil
}
func (k turnCacheKey) filename() string {
	return fmt.Sprintf("turn-v1-%d-%d-%d.idx", k.project, k.id, k.updated)
}
func (d *riDiskIndex) load(k turnCacheKey) (harnessTurnInfo, bool) {
	var zero harnessTurnInfo
	if d == nil || k.updated <= 0 {
		return zero, false
	}
	name := k.filename()
	path := filepath.Join(d.root, name)
	st, err := os.Stat(path)
	if err != nil || st.Size() > 64<<10 || time.Since(st.ModTime()) > 8*24*time.Hour {
		return zero, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return zero, false
	}
	raw, err := d.box.Open(nil, nil, data, []byte(name))
	if err != nil {
		return zero, false
	}
	var r riTurnRecord
	if json.Unmarshal(raw, &r) != nil {
		return zero, false
	}
	// Older previews can start with a client-injected skill body or local
	// image path. Re-read only those requests, keeping unrelated hot entries.
	if riCodexSkillName.MatchString(r.Query) || strings.HasPrefix(r.Query, "<image name=[Image #") || strings.HasPrefix(r.Query, "</image>") {
		return zero, false
	}
	v := harnessTurnInfo{ordinal: r.Ordinal, query: r.Query, digest: r.Digest, parentTask: r.Parent, title: r.Title, auxiliary: r.Auxiliary}
	for _, a := range r.Assignments {
		v.assignments = append(v.assignments, delegation{a.ID, a.Name, a.Digest})
	}
	return v, true
}
func (d *riDiskIndex) save(k turnCacheKey, v harnessTurnInfo) {
	if d == nil || k.updated <= 0 {
		return
	}
	name := k.filename()
	r := riTurnRecord{Ordinal: v.ordinal, Query: v.query, Digest: v.digest, Parent: v.parentTask, Title: v.title, Auxiliary: v.auxiliary}
	for _, a := range v.assignments {
		r.Assignments = append(r.Assignments, riAssignment{a.id, a.name, a.digest})
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 60<<10 {
		return
	}
	data := d.box.Seal(nil, nil, raw, []byte(name))
	f, err := os.CreateTemp(d.root, ".pending-")
	if err != nil {
		return
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(data)
	if e := f.Close(); err != nil || e != nil {
		return
	}
	if os.Rename(tmp, filepath.Join(d.root, name)) != nil {
		return
	}
}

type riCCDelegation struct {
	ToolUseID, Name string
	Digest          [32]byte
}
type riCCSkill struct{ ToolUseID, Skill string }
type riCCTurnRecord struct {
	Delegations []riCCDelegation
	Skills      []riCCSkill
	AgentIDs    map[string]string
	Forked      []string
}

func (k turnCacheKey) ccFilename() string {
	return fmt.Sprintf("cc-turn-v1-%d-%d-%d.idx", k.project, k.id, k.updated)
}

func (d *riDiskIndex) readSealed(name string) ([]byte, bool) {
	path := filepath.Join(d.root, name)
	st, err := os.Stat(path)
	if err != nil || st.Size() > 64<<10 || time.Since(st.ModTime()) > 8*24*time.Hour {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	raw, err := d.box.Open(nil, nil, data, []byte(name))
	return raw, err == nil
}

func (d *riDiskIndex) writeSealed(name string, raw []byte) {
	data := d.box.Seal(nil, nil, raw, []byte(name))
	f, err := os.CreateTemp(d.root, ".pending-")
	if err != nil {
		return
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(data)
	if e := f.Close(); err != nil || e != nil {
		return
	}
	_ = os.Rename(tmp, filepath.Join(d.root, name))
}

const riBlobMaxSize = 4 << 20

var riBlobKind = regexp.MustCompile(`^[a-z][a-z0-9-]{0,23}$`)

// seal and open encrypt small private values (for example the platform AI key)
// with the same private-directory key. aad binds a value to its purpose.
func (d *riDiskIndex) seal(aad string, plain []byte) []byte {
	if d == nil {
		return nil
	}
	return d.box.Seal(nil, nil, plain, []byte(aad))
}

func (d *riDiskIndex) open(aad string, sealed []byte) ([]byte, error) {
	if d == nil {
		return nil, fmt.Errorf("index unavailable")
	}
	return d.box.Open(nil, nil, sealed, []byte(aad))
}

func (d *riDiskIndex) blobName(kind, key string) (string, bool) {
	if !riBlobKind.MatchString(kind) {
		return "", false
	}
	sum := sha256.Sum256([]byte(kind + "\x00" + key))
	return "blob-" + kind + "-" + hex.EncodeToString(sum[:16]) + ".idx", true
}

// loadBlob returns an encrypted derived value written by saveBlob. The caller
// must already have authorized the request that produced key: this store is a
// rebuildable cache, never an access-control boundary.
func (d *riDiskIndex) loadBlob(kind, key string, maxAge time.Duration) ([]byte, bool) {
	if d == nil {
		return nil, false
	}
	name, ok := d.blobName(kind, key)
	if !ok {
		return nil, false
	}
	path := filepath.Join(d.root, name)
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > riBlobMaxSize+64 || (maxAge > 0 && time.Since(st.ModTime()) > maxAge) {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	plain, err := d.box.Open(nil, nil, data, []byte(name))
	if err != nil {
		return nil, false
	}
	return plain, true
}

func (d *riDiskIndex) saveBlob(kind, key string, plain []byte) bool {
	if d == nil || len(plain) == 0 || len(plain) > riBlobMaxSize {
		return false
	}
	name, ok := d.blobName(kind, key)
	if !ok {
		return false
	}
	f, err := os.CreateTemp(d.root, ".pending-")
	if err != nil {
		return false
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	_, err = f.Write(d.box.Seal(nil, nil, plain, []byte(name)))
	if e := f.Close(); err != nil || e != nil {
		return false
	}
	return os.Rename(tmp, filepath.Join(d.root, name)) == nil
}

func (d *riDiskIndex) loadCC(k turnCacheKey) (ccTurn, bool) {
	var zero ccTurn
	if d == nil || k.updated <= 0 {
		return zero, false
	}
	raw, ok := d.readSealed(k.ccFilename())
	if !ok {
		return zero, false
	}
	var r riCCTurnRecord
	if json.Unmarshal(raw, &r) != nil {
		return zero, false
	}
	v := ccTurn{agentIDs: r.AgentIDs}
	for _, x := range r.Delegations {
		v.delegations = append(v.delegations, ccDelegation{x.ToolUseID, x.Name, x.Digest})
	}
	for _, x := range r.Skills {
		v.skills = append(v.skills, ccSkillCall{x.ToolUseID, x.Skill})
	}
	for _, id := range r.Forked {
		if v.forked == nil {
			v.forked = make(map[string]bool)
		}
		v.forked[id] = true
	}
	return v, true
}

func (d *riDiskIndex) saveCC(k turnCacheKey, v ccTurn) {
	if d == nil || k.updated <= 0 {
		return
	}
	r := riCCTurnRecord{AgentIDs: v.agentIDs}
	for _, x := range v.delegations {
		r.Delegations = append(r.Delegations, riCCDelegation{x.toolUseID, x.name, x.digest})
	}
	for _, x := range v.skills {
		r.Skills = append(r.Skills, riCCSkill{x.toolUseID, x.skill})
	}
	for id := range v.forked {
		r.Forked = append(r.Forked, id)
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 60<<10 {
		return
	}
	d.writeSealed(k.ccFilename(), raw)
}

func (d *riDiskIndex) prune() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if time.Now().Before(d.nextCleanup) {
		return
	}
	d.nextCleanup = time.Now().Add(6 * time.Hour)
	d.pruneAdvice()
	entries, err := os.ReadDir(d.root)
	if err != nil {
		return
	}
	for _, e := range entries {
		blob := strings.HasPrefix(e.Name(), "blob-")
		indexed := blob || strings.HasPrefix(e.Name(), "turn-v1-") || strings.HasPrefix(e.Name(), "cc-turn-v1-")
		if !indexed || !strings.HasSuffix(e.Name(), ".idx") || !e.Type().IsRegular() {
			continue
		}
		limit := 8 * 24 * time.Hour
		if blob {
			limit = 31 * 24 * time.Hour
		}
		if st, err := e.Info(); err == nil && time.Since(st.ModTime()) > limit {
			_ = os.Remove(filepath.Join(d.root, e.Name()))
		}
	}
}
func (s *RoundInsightService) primeTurns(ctx context.Context, client *ent.Client, rows []*ent.Request) (int, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	s.index.prune()
	calls := make([]*riCall, 0, len(rows))
	for _, r := range rows {
		if r.ProjectID != rows[0].ProjectID {
			return 0, fmt.Errorf("mixed projects")
		}
		calls = append(calls, &riCall{req: r})
	}
	_, count, err := s.turnInfos(ctx, client, calls)
	return count, err
}
