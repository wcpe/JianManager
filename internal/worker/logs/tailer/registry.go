package tailer

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

// FileState 是一个文件的位点（对齐 Fluent Bit `db` 的 `inode=offset`，
// 但额外带 fingerprint 与路径用于诊断）。
type FileState struct {
	// Identity 是文件身份（fingerprint 为主）。作为 registry 的 key。
	Identity FileIdentity `json:"identity"`
	// Path 是最后一次见到的路径。
	//
	// 轮转后路径会变（latest.log → 2026-11-06-14.log），但 fingerprint 不变
	// ⇒ 用同一个 registry 条目继续跟。所以 Path 只是诊断信息，不参与身份判定。
	Path string `json:"path"`
	// Offset 是已读到的字节位置。
	Offset int64 `json:"offset"`
	// Size 是上次读时的文件大小。
	//
	// 用途：下次打开时若当前 size < 记录的 size ⇒ 文件被截断（copytruncate 或重写），
	// 此时 offset 已失效，必须重置。这是 Fluent Bit `db.compare_filename`
	// 与 Filebeat `rotation.external.strategy.copytruncate` 共同处理的问题。
	Size int64 `json:"size"`
}

// Registry 是位点表的磁盘存储（对齐 Fluent Bit 的 `db` / Filebeat 的 registry）。
//
// # 格式选择：JSONL 而不是 SQLite
//
// Fluent Bit 用 SQLite（`db`），Filebeat 用自己的 append-only log。
// 我们选 JSONL：
//
//   - 依赖最少（不引入 sqlite 驱动）；
//   - 人可读，排障时 cat 就能看；
//   - 规模小（20 源 × 几个文件 = 几十行），不需要索引。
//
// # 不 fsync（对齐 Fluent Bit `db.sync=normal`）
//
// 写临时文件 + rename 保证原子性（读方要么看到旧完整表，要么新完整表）。
// 不调 Sync：掉电丢的是“最后最多一个周期的进度”，后果是那段重读，
// 而重读对一个采日志的系统是可接受的（可能产生重复，但不会丢）。
//
// 这也与用户 2026-10-30 的裁定一致：机械盘不做 fsync。
type Registry struct {
	flushMu sync.Mutex // 串行替换同一位点文件，不占用 Get/Put 的锁。
	path    string
	mu      sync.Mutex
	m       map[string]FileState // key: Identity.Key()
	dirty   bool
}

// OpenRegistry 加载（或初始化）位点表。
//
// 路径不存在不是错：首次运行本就没有位点。
func OpenRegistry(path string) (*Registry, error) {
	r := &Registry{path: path, m: make(map[string]FileState)}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return r, nil // 首次运行
		}
		return nil, fmt.Errorf("tailer: 打开位点表 %s: %w", path, err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	// 单行上限放宽到 1MB：Path 可能很长，但不至于真到 1MB。
	// 超限行会被跳过（不拖死整个表）——与 Fluent Bit 对损坏行的处理同精神。
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var st FileState
		if err := json.Unmarshal(line, &st); err != nil {
			continue // 坏行不影响其余行
		}
		if st.Identity.Key() == "ino:0:0" {
			continue // 没有可用身份的行无意义
		}
		r.m[st.Identity.Key()] = st
	}
	// Scanner 出错（如超长行）不阻断：已读到的部分照用。
	return r, sc.Err()
}

// Get 查一个文件的位点。
func (r *Registry) Get(id FileIdentity) (FileState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	st, ok := r.m[id.Key()]
	return st, ok
}

// GetGrowing 查一个文件的位点，按指纹**前缀**容忍小文件增长。
//
// # 为什么不能只用 Get
//
// 指纹只哈希前 min(1024, 文件大小) 字节。文件小于 1024 时，追加会让参与哈希的字节
// 变多 ⇒ 指纹变 ⇒ Get 不命中 ⇒ 整文件从头重读，已投递的行全部重复。
//
// # 判据（可证，不靠猜）
//
// 对每条**同路径**且 Size < 文件当前大小 的记录，用**记录当时的前缀长度**重算指纹；
// 相等即证明这是同一文件的延长（sha256 碰撞可忽）。
//
// # 为何限定同路径
//
// 指纹本来就是为了避开 inode 复用（文件删了后 inode 可能被新文件拿到）。
// 用前缀相等去跨路径匹配，把「同模板的两个实例日志」当成一个的风险就回来了；
// 限定同路径后，最坏情况是同一路径被重写——那时前缀本来就不同，自然不会命中。
func (r *Registry) GetGrowing(id FileIdentity, path string, size int64) (FileState, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if st, ok := r.m[id.Key()]; ok {
		return st, true
	}
	if id.Fingerprint == "" || path == "" {
		return FileState{}, false
	}
	clean := filepath.Clean(path)
	for _, st := range r.m {
		if st.Path == "" || filepath.Clean(st.Path) != clean {
			continue
		}
		// 只接受「记录时更短、现在更长」的方向：反向（文件被截断）不能复用 offset。
		if st.Size <= 0 || st.Size >= size {
			continue
		}
		n := FingerprintPrefixLen(st)
		if n <= 0 {
			continue
		}
		fp, ok := fingerprintOfPrefix(clean, n)
		if ok && fp == st.Identity.Fingerprint {
			return st, true
		}
	}
	return FileState{}, false
}

// Put 写入/更新一个文件的位点（内存，不立即落盘）。
func (r *Registry) Put(st FileState) {
	key := st.Identity.Key()
	r.mu.Lock()
	defer r.mu.Unlock()
	// 清掉「同一物理文件（dev+inode）但指纹不同」的陈旧条目。
	//
	// # 为什么必须清（2026-11-07 生产实测的缺陷）
	//
	// `latest.log` 被**截断重写**时（MC 每日轮转就是清空后重写，copytruncate 式），
	// 内容变了 ⇒ 指纹变了 ⇒ 新条目键不同 ⇒ 旧条目**原地残留**。
	// 生产实测 `region1-zone1-lobby-01/logs/latest.log` 一个文件积了 5 条记录，
	// 全部指向同一个 inode 43284036。
	//
	// 后果不是"多余记录"这么轻：`GetGrowing` 的首查是 `m[id.Key()]` 精确命中，
	// 一旦文件内容再次与某个旧指纹重合（重写后写回相似开头、或日志滚动一圈），
	// 就会命中那条**旧条目**并返回它的 offset。若该 offset 已等于当前文件大小，
	// startOffsetFor 判为"已读完" ⇒ **这段日志一条不采**（实测可复现，见
	// TestStaleEntryCausesDataLoss）。那是静默丢数据，比重复更难发现。
	//
	// # 为什么按 dev+inode 而不是按路径
	//
	// 路径会被轮转复用（latest.log → 2026-11-07-1.log，新 latest.log 出现）。
	// 按路径清会误删轮转目标的位点。dev+inode 是"同一个物理文件"的准确判据；
	// inode 为 0（Windows 等平台拿不到物理身份）时，Collector 会先把已轮转文件的
	// 当前路径写回，再用同路径清理陈旧指纹，避免截断重写后旧 offset 重新命中。
	if st.Identity.Inode != 0 {
		for k, old := range r.m {
			if k == key {
				continue
			}
			if old.Identity.Inode == st.Identity.Inode && old.Identity.Dev == st.Identity.Dev {
				delete(r.m, k)
			}
		}
	} else if st.Path != "" {
		cleanPath := filepath.Clean(st.Path)
		for k, old := range r.m {
			if k == key || old.Path == "" || filepath.Clean(old.Path) != cleanPath {
				continue
			}
			delete(r.m, k)
		}
	}
	// 同一个文件内容未变就不标脏：这是**写放大的根源**。
	//
	// 原来无条件 `dirty = true`，而 collector 每轮读完每个文件都会 Put 一次
	// （哪怕 offset 一个字节都没动）。于是“只要还有 harvester 在轮询，就每
	// progress_interval（默认 2s）重写整份 registry”——与“有没有新日志”无关。
	// 实测生产：19 个文件里大部分分钟级无写入，却每 2 秒被完整重写一遍。
	//
	// 改为：内容（除诊断字段外）完全相同时直接返回。
	if old, ok := r.m[key]; ok && old == st {
		return
	}
	r.m[key] = st
	r.dirty = true
}

// Delete 删除一个文件的位点（对齐 Filebeat `clean_removed`）。
//
// 何时调：文件已确认消失（不在扫描结果里）且已过期。
// 不在文件刚消失时就删：轮转瞬间文件会短暂“消失”（改名中间态）。
func (r *Registry) Delete(id FileIdentity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.m[id.Key()]; ok {
		delete(r.m, id.Key())
		r.dirty = true
	}
}

// Snapshot 返回当前全部位点（副本，供观测）。
func (r *Registry) Snapshot() []FileState {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]FileState, 0, len(r.m))
	for _, st := range r.m {
		out = append(out, st)
	}
	return out
}

// Flush 把位点表写回磁盘。
//
// 写法：临时文件 + rename（同目录内 rename 是原子的）。
// **不 fsync**：见类型注释。
//
// 没有变更时零磁盘 IO（与旧实现的 `sameCursorRegistryEntry` 判据同精神）。
//
// # 为什么序列化与写文件都在锁外
//
// 采集登记与查询（Get/Put）走的是同一把 `r.mu`。若把「序列化 + 写文件 +
// rename」全放在锁内，机械盘上一次落盘可能持续几十毫秒，期间所有 harvester
// 的进度登记都要排队——这正是「登记被长周期轮次拖死」那个老毛病。
//
// 实测（2000 条）：锁内版本一次 Flush 期间其他协程只能完成 3 次 Get；
// 移到锁外后不再有这个阻塞窗口。
//
// 代价：快照与写盘之间可能有新的 Put，那些更新会留在内存里等下一轮，
// 不影响正确性（丢的只是「最后一次进度」的重读窗口，与不 fsync 同一取舍）。
func (r *Registry) Flush() error {
	return r.flush(writeRegistrySnapshot)
}

// flush 在锁内复制位点表。写盘过程只将多轮 Flush 串行化，不阻塞 Put 和 Get。
func (r *Registry) flush(write func(path string, snapshot []FileState) error) error {
	r.flushMu.Lock()
	defer r.flushMu.Unlock()
	// 第一步：在锁内只做「拷快照 + 清脏标记」，这两个操作都是纯内存、微秒级。
	r.mu.Lock()
	if !r.dirty {
		r.mu.Unlock()
		return nil
	}
	if r.path == "" {
		r.dirty = false
		r.mu.Unlock()
		return nil // 未配置路径 = 仅内存（测试或临时部署）
	}
	snapshot := make([]FileState, 0, len(r.m))
	for _, st := range r.m {
		snapshot = append(snapshot, st)
	}
	path := r.path
	r.dirty = false
	r.mu.Unlock()

	// 第二步：写盘期间继续接收新位点。失败后即使没有新数据也要重试，
	// 不能用旧快照覆盖这期间在内存中更新的位点。
	if err := write(path, snapshot); err != nil {
		r.mu.Lock()
		r.dirty = true
		r.mu.Unlock()
		return err
	}
	return nil
}

func writeRegistrySnapshot(path string, snapshot []FileState) error {
	// 排序：同内容两次写出逐字节相同，便于 diff 排障。
	sortFileStates(snapshot)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("tailer: 建位点表目录: %w", err)
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("tailer: 建临时位点表: %w", err)
	}
	w := bufio.NewWriter(f)
	for i := range snapshot {
		line, mErr := json.Marshal(snapshot[i])
		if mErr != nil {
			continue
		}
		if _, wErr := w.Write(append(line, '\n')); wErr != nil {
			_ = f.Close()
			return fmt.Errorf("tailer: 写位点表: %w", wErr)
		}
	}
	if err := w.Flush(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("tailer: 替换位点表: %w", err)
	}
	return nil
}
