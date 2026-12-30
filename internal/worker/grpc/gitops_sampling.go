package grpc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/status"

	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

const (
	sampleMaxEntries = 1024
	sampleChanged    = "SOURCE_CHANGED"
	sampleLimit      = "PAYLOAD_TOO_LARGE"
	sampleDenied     = "ALLOWLIST_VIOLATION"
	sampleSensitive  = "SENSITIVE_PATH"
	sampleReadError  = "READ_FAILED"
	sampleRestarted  = "INSTANCE_RESTARTED"
)

// 节点进程重启后，即使实例仍停机、工作目录也相同，旧样本也须重新验证。
var sampleBootID = uuid.NewString()

// SampleGitOpsConfig 独立于文件管理器，只做有界只读操作，失败时不返回路径、原文或部分结果。
func (s *Server) SampleGitOpsConfig(ctx context.Context, req *workerpb.SampleGitOpsConfigRequest) (*workerpb.SampleGitOpsConfigResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fail := func(code string) (*workerpb.SampleGitOpsConfigResponse, error) {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		return &workerpb.SampleGitOpsConfigResponse{ErrorCode: code}, nil
	}
	if ctx.Err() != nil {
		return fail(sampleReadError)
	}
	if req.GetInstanceUuid() == "" || req.AllowlistRevision != gitopsconfig.Revision || len(req.Paths) > gitopsconfig.MaxFiles ||
		req.IncludeContent && len(req.Paths) != 1 || req.GenerationOnly && len(req.Paths) != 0 {
		return fail(sampleDenied)
	}
	// 真值为目标文件，假值只允许经过该父目录，不能把同名普通文件当成请求正文。
	wanted := make(map[string]bool, len(req.Paths))
	for _, name := range req.Paths {
		if _, exists := wanted[name]; exists || !gitopsconfig.SamplePath(name) {
			return fail(sampleDenied)
		}
		wanted[name] = true
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if wanted[dir] {
				return fail(sampleDenied)
			}
			wanted[dir] = false
		}
	}
	inst, ok := s.manager.ConfigSampleSnapshot(req.InstanceUuid)
	if !ok || inst.WorkDir == "" {
		return fail(sampleReadError)
	}
	if inst.State != process.StateStopped && (inst.State != process.StateRunning || inst.StartedAt.IsZero()) {
		return fail(sampleRestarted)
	}

	out := &workerpb.SampleGitOpsConfigResponse{Generation: configGeneration(req.InstanceUuid, inst)}
	if req.GenerationOnly {
		return out, nil
	}
	// 两遍分别打开实例根，核对文件集合、文件身份、纳秒时间和完整摘要，避免同秒同大小改写漏报。
	first, code := scanSample(ctx, inst.WorkDir, wanted, false)
	if code != "" {
		return fail(code)
	}
	second, code := scanSample(ctx, inst.WorkDir, wanted, req.IncludeContent)
	if code != "" {
		return fail(code)
	}
	if !first.sameFiles(second) {
		return fail(sampleChanged)
	}
	if current, exists := s.manager.ConfigSampleSnapshot(req.InstanceUuid); !exists || current != inst {
		return fail(sampleRestarted)
	}
	if ctx.Err() != nil {
		return fail(sampleReadError)
	}
	out.Files = second.files
	slices.SortFunc(out.Files, func(a, b *workerpb.GitOpsConfigFile) int { return strings.Compare(a.Path, b.Path) })
	return out, nil
}

type sampledFile struct {
	info fs.FileInfo
	hash string
}

type configScan struct {
	ctx            context.Context
	root           *os.Root
	wanted         map[string]bool
	content        bool
	entries, bytes int
	world          string
	seen           map[string]sampledFile
	files          []*workerpb.GitOpsConfigFile
}

func (scan *configScan) sameFiles(other *configScan) bool {
	if len(scan.seen) != len(other.seen) {
		return false
	}
	for name, f := range scan.seen {
		g, ok := other.seen[name]
		if !ok || f.hash != g.hash || !sameSampleFile(f.info, g.info) {
			return false
		}
	}
	return true
}

func sameSampleFile(a, b fs.FileInfo) bool {
	return os.SameFile(a, b) && a.Mode() == b.Mode() && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func closeSample(handle io.Closer, code *string) {
	if err := handle.Close(); err != nil && *code == "" {
		*code = sampleReadError
	}
}

func scanSample(ctx context.Context, workDir string, wanted map[string]bool, content bool) (result *configScan, code string) {
	info, err := os.Lstat(workDir)
	if err != nil || !info.IsDir() {
		return nil, sampleReadError
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, sampleReadError
	}
	defer closeSample(root, &code)
	current, err := root.Stat(".")
	if err != nil || !os.SameFile(info, current) {
		return nil, sampleChanged
	}
	scan := &configScan{ctx: ctx, root: root, wanted: wanted, content: content, seen: make(map[string]sampledFile)}
	// 显式代理单文件采样，不扩大默认采集范围。
	if wanted[gitopsconfig.Velocity] {
		if len(wanted) != 1 {
			return nil, sampleDenied
		}
		if code := scan.visit(gitopsconfig.Velocity, false); code != "" {
			return nil, code
		}
		return scan, ""
	}
	// 不遍历实例根；只读两个固定入口。即使只回读子文件，也要先识别当前自定义世界目录。
	if code := scan.visit(gitopsconfig.Properties, true); code != "" {
		return nil, code
	}
	if _, selected := wanted[gitopsconfig.Directory]; len(wanted) == 0 || selected {
		if code := scan.visit(gitopsconfig.Directory, true); code != "" {
			return nil, code
		}
	}
	return scan, ""
}

func (scan *configScan) visit(name string, optional bool) string {
	if scan.ctx.Err() != nil {
		return sampleReadError
	}
	info, err := scan.root.Lstat(name)
	if optional && errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		return sampleReadError
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return sampleSensitive
	}
	if file, selected := scan.wanted[name]; selected && file == info.IsDir() {
		return sampleDenied
	}
	if info.IsDir() {
		if name == gitopsconfig.Properties {
			return sampleDenied
		}
		return scan.directory(name, info)
	}
	if name == gitopsconfig.Directory || !gitopsconfig.SamplePath(name) {
		if scan.wanted[name] {
			return sampleDenied
		}
		return ""
	}
	if !info.Mode().IsRegular() {
		return sampleSensitive
	}
	return scan.file(name, info)
}

func (scan *configScan) directory(name string, info fs.FileInfo) (code string) {
	if strings.Count(name, "/") >= gitopsconfig.MaxDepth {
		return sampleLimit
	}
	if !gitopsconfig.SamplePath(name + "/check.yml") {
		return ""
	}
	world := scan.world
	base := strings.ToLower(path.Base(name))
	isWorld := world != "" && (base == world || base == world+"_nether" || base == world+"_the_end")
	// 不能只看目录名：多世界插件使用的名称未必出现在主配置里。
	if !isWorld {
		for _, marker := range []string{"level.dat", "level.dat_old", "session.lock", "uid.dat"} {
			_, err := scan.root.Lstat(name + "/" + marker)
			if err == nil {
				isWorld = true
				break
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return sampleReadError
			}
		}
	}
	if isWorld {
		if _, selected := scan.wanted[name]; selected {
			return sampleSensitive
		}
		return ""
	}
	dir, err := scan.root.Open(name)
	if err != nil {
		return sampleReadError
	}
	defer closeSample(dir, &code)
	opened, err := dir.Stat()
	if err != nil || !sameSampleFile(info, opened) {
		return sampleChanged
	}
	entries, err := dir.ReadDir(sampleMaxEntries - scan.entries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return sampleReadError
	}
	scan.entries += len(entries)
	if scan.entries > sampleMaxEntries {
		return sampleLimit
	}
	for _, e := range entries {
		child := name + "/" + e.Name()
		if _, selected := scan.wanted[child]; len(scan.wanted) > 0 && !selected {
			continue
		}
		if !e.IsDir() && !gitopsconfig.SamplePath(child) && e.Type()&os.ModeSymlink == 0 {
			continue
		}
		if code := scan.visit(child, false); code != "" {
			return code
		}
	}
	after, err := scan.root.Lstat(name)
	if err != nil || !sameSampleFile(info, after) {
		return sampleChanged
	}
	scan.seen[name] = sampledFile{info: info}
	return ""
}

func (scan *configScan) file(name string, info fs.FileInfo) (code string) {
	collect := len(scan.wanted) == 0 || scan.wanted[name]
	if info.Size() < 0 || info.Size() > gitopsconfig.MaxFileBytes || collect && (len(scan.files) >= gitopsconfig.MaxFiles || scan.bytes+int(info.Size()) > gitopsconfig.MaxBytes) {
		return sampleLimit
	}
	f, err := scan.root.Open(name)
	if err != nil {
		return sampleReadError
	}
	defer closeSample(f, &code)
	opened, err := f.Stat()
	if err != nil || !sameSampleFile(info, opened) {
		return sampleChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, info.Size()+1))
	if err != nil {
		return sampleReadError
	}
	after, err := scan.root.Lstat(name)
	if err != nil || int64(len(data)) != info.Size() || !sameSampleFile(info, after) {
		return sampleChanged
	}
	digest := sha256.Sum256(data)
	hash := hex.EncodeToString(digest[:])
	scan.seen[name] = sampledFile{info: info, hash: hash}
	text := string(data)
	if name == gitopsconfig.Properties {
		world, ok := sampleWorld(text)
		if !ok {
			return sampleSensitive
		}
		scan.world = world
	}
	if !collect {
		return ""
	}
	if err := gitopsconfig.ValidateSampleText(text); err != nil {
		return sampleSensitive
	}
	file := &workerpb.GitOpsConfigFile{SemanticSha256: gitopsconfig.SemanticDigest(name, text), Path: name, SizeBytes: info.Size(), ModTime: info.ModTime().Unix(), Sha256: hash}
	if scan.content {
		file.Content = data
	}
	scan.files = append(scan.files, file)
	scan.bytes += len(data)
	return ""
}

// 配置中路径可能包含目录前缀。键或世界值若需要转义或续行才能解释，不猜测它的真实位置。
func sampleWorld(text string) (string, bool) {
	world := ""
	for line := range strings.SplitSeq(strings.ReplaceAll(text, "\r", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '!' || line[0] == '#' {
			continue
		}
		pos := strings.IndexAny(line, "=: \t\f")
		if pos < 0 {
			pos = len(line)
		}
		key := line[:pos]
		if strings.Contains(key, `\`) {
			return "", false
		}
		if !strings.EqualFold(key, "level-name") {
			continue
		}
		value := strings.TrimSpace(line[pos:])
		if value != "" && (value[0] == ':' || value[0] == '=') {
			value = strings.TrimSpace(value[1:])
		}
		if value == "" || strings.ContainsAny(value, `\:`) || !fs.ValidPath(value) || value == "." || world != "" {
			return "", false
		}
		world = strings.ToLower(path.Base(value))
	}
	return world, true
}

func configGeneration(id string, inst process.ConfigSampleState) string {
	gen := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", sampleBootID, id, inst.WorkDir, inst.State, inst.StartedAt.UnixNano())))
	return hex.EncodeToString(gen[:])
}
