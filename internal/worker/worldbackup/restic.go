package worldbackup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	shared "github.com/wcpe/JianManager/internal/platform/worldbackup"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var (
	fullID      = regexp.MustCompile(`^[0-9a-f]{64}$`)
	validRun    = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	validBucket = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	errAuth     = errors.New("仓库授权失败")
	errRepo     = errors.New("仓库不可用")
	errOutput   = errors.New("备份工具输出异常")
)

type runner func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error)

type repository struct {
	ctx                    context.Context
	run                    runner
	dir, host, tag, runTag string
	env                    []string
}

// 严格组装 S3 仓库，不允许地址、桶名或前缀改写后续路径，也不继承节点的其他凭据。
func repositoryEnv(req *workerpb.CreateWorldBackupRequest) ([]string, error) {
	id, err := uuid.Parse(req.InstanceUuid)
	if err != nil || id.String() != req.InstanceUuid || !validRun.MatchString(req.RunId) {
		return nil, errPath
	}
	s := req.Storage
	if s == nil || s.Type != "s3" || !validBucket.MatchString(s.Bucket) || strings.Contains(s.Bucket, "..") {
		return nil, errRepo
	}
	if req.Password == "" || s.AccessKey == "" || s.SecretKey == "" || strings.ContainsAny(req.Password+s.AccessKey+s.SecretKey, "\x00\r\n") {
		return nil, errAuth
	}
	scheme := "http"
	if s.UseSsl {
		scheme = "https"
	}
	endpoint := strings.TrimRight(strings.TrimSpace(s.Endpoint), "/")
	endpoint = strings.TrimPrefix(endpoint, scheme+"://")
	u, err := url.Parse(scheme + "://" + endpoint)
	if err != nil || u.Hostname() == "" || u.Host != endpoint || u.User != nil || strings.ContainsAny(endpoint, `\?#@%`) {
		return nil, errRepo
	}
	prefix := strings.Trim(s.Prefix, "/")
	if prefix != "" && (strings.ContainsAny(prefix, "\\?#%\r\n\x00") || path.Clean(prefix) != prefix || prefix == "." || prefix == ".." || strings.HasPrefix(prefix, "../")) {
		return nil, errRepo
	}
	region := s.Region
	if region == "" {
		region = "us-east-1"
	}
	if !validRun.MatchString(region) {
		return nil, errRepo
	}
	u.Path = "/" + path.Join(s.Bucket, prefix, shared.RepositoryDir, req.InstanceUuid)
	return []string{"RESTIC_REPOSITORY=s3:" + u.String(), "RESTIC_PASSWORD=" + req.Password, "AWS_ACCESS_KEY_ID=" + s.AccessKey, "AWS_SECRET_ACCESS_KEY=" + s.SecretKey, "AWS_DEFAULT_REGION=" + region}, nil
}

// 命令输出设硬上限。持续消费超限部分防止阻塞子进程，拒绝用截断的清单决策。
type boundedOutput struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (b *boundedOutput) Write(p []byte) (int, error) {
	n := min(len(p), b.limit-b.buf.Len())
	if n < len(p) {
		b.truncated = true
	}
	_, _ = b.buf.Write(p[:n])
	return len(p), nil
}

func (job *stagingDir) execute(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "restic", args...)
	release, err := job.holdForCommand(cmd)
	if err != nil {
		return nil, err
	}
	defer release()
	cmd.WaitDelay = 3 * time.Second
	cmd.Dir, cmd.Env = dir, env
	stdout := &boundedOutput{limit: 16 << 20}
	stderr := &boundedOutput{limit: 64 << 10}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			return nil, err
		}
		// 仅在进程内归类，原始输出可能包含地址、对象键或授权信息。
		msg := strings.ToLower(stderr.buf.String() + "\n" + stdout.buf.String())
		switch {
		case exit.ExitCode() == 12, strings.Contains(msg, "wrong password"), strings.Contains(msg, "access denied"), strings.Contains(msg, "accessdenied"), strings.Contains(msg, "invalidaccesskeyid"), strings.Contains(msg, "signaturedoesnotmatch"), strings.Contains(msg, "forbidden"):
			return nil, errAuth
		case strings.Contains(msg, "no space left"), strings.Contains(msg, "disk quota exceeded"):
			return nil, syscall.ENOSPC
		case exit.ExitCode() == 10, exit.ExitCode() == 11:
			return nil, errRepo
		}
		return nil, errOutput
	}
	// 工具可能跳过无法解码的快照并只打印警告。这样的清单不能证明旧快照已不存在。
	if stdout.truncated || args[0] == "snapshots" && (stderr.truncated || len(bytes.TrimSpace(stderr.buf.Bytes())) != 0) {
		return nil, errOutput
	}
	return stdout.buf.Bytes(), nil
}

func (r *repository) command(name string, args ...string) ([]byte, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	argv := []string{name, "--json", "--no-cache", "-o", "s3.bucket-lookup=path"}
	return r.run(r.ctx, r.dir, r.env, append(argv, args...)...)
}

func (r *repository) identity() (string, error) {
	data, err := r.command("cat", "config")
	if err != nil {
		return "", err
	}
	var cfg struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &cfg) != nil || !fullID.MatchString(cfg.ID) {
		return "", errRepo
	}
	return cfg.ID, nil
}

type summary struct {
	Type        string `json:"message_type"`
	ID          string `json:"snapshot_id"`
	Count       *int64 `json:"total_files_processed"`
	Bytes       *int64 `json:"total_bytes_processed"`
	Added       *int64 `json:"data_added"`
	AddedPacked *int64 `json:"data_added_packed"`
}

func (r *repository) backup(m manifest) (summary, error) {
	// 只在私有暂存根内备份相对路径。强制读取文件内容，去重由仓库按内容执行。
	data, err := r.command("backup", "--quiet", "--force", "--host", r.host, "--tag", r.tag, "--tag", r.runTag, "--", ".")
	if err != nil {
		return summary{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var result summary
	for {
		var msg summary
		err := dec.Decode(&msg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil || msg.Type == "error" || result.Type != "" {
			return summary{}, errOutput
		}
		if msg.Type == "summary" {
			result = msg
		}
	}
	if !fullID.MatchString(result.ID) || result.Count == nil || *result.Count != m.files || result.Bytes == nil || *result.Bytes != m.bytes || result.Added == nil || *result.Added < 0 {
		return summary{}, errOutput
	}
	// 压缩后的对象大小更接近实际新增传输量；老工具缺失字段时退回源逻辑字节统计。
	if result.AddedPacked == nil || *result.AddedPacked < 0 {
		result.AddedPacked = result.Added
	}
	return result, nil
}

type snapshot struct {
	ID   string   `json:"id"`
	Host string   `json:"hostname"`
	Tags []string `json:"tags"`
}

func (r *repository) owns(s snapshot) bool {
	if s.Host != r.host || !slices.Contains(s.Tags, r.tag) {
		return false
	}
	// 同时声称属于多个实例的快照归属不明，不能纳入自动清理。
	for _, tag := range s.Tags {
		if strings.HasPrefix(tag, "jm-instance=") && tag != r.tag {
			return false
		}
	}
	return true
}

// snapshots 对账时不传任何筛选条件，避免将异标签、异主机误判为缺失。
// 没有历史需要对账时按新快照完整标识读取，避免拉取全仓清单。
func (r *repository) snapshots(current string, all bool) (map[string]snapshot, error) {
	var args []string
	if !all {
		args = []string{current}
	}
	data, err := r.command("snapshots", args...)
	if err != nil {
		return nil, err
	}
	var list []snapshot
	if json.Unmarshal(data, &list) != nil {
		return nil, errOutput
	}
	inventory := make(map[string]snapshot, len(list))
	for _, s := range list {
		if !fullID.MatchString(s.ID) || inventory[s.ID].ID != "" {
			return nil, errOutput
		}
		inventory[s.ID] = s
	}
	if s := inventory[current]; !r.owns(s) || !slices.Contains(s.Tags, r.runTag) {
		return nil, errOutput
	}
	return inventory, nil
}

func (r *repository) retain(req *workerpb.CreateWorldBackupRequest, res *workerpb.CreateWorldBackupResponse, inventory map[string]snapshot) error {
	if len(req.KnownSnapshotIds) == 0 {
		return nil
	}
	if req.ExpectedRepositoryId != res.RepositoryId {
		return errRepo
	}
	remaining := req.KeepLast - 1
	seen := make(map[string]bool, len(req.KnownSnapshotIds))
	var missing, remove []string
	for _, id := range req.KnownSnapshotIds {
		if !fullID.MatchString(id) || id == res.SnapshotId {
			return errOutput
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		s, exists := inventory[id]
		switch {
		case !exists:
			missing = append(missing, id)
		case !r.owns(s):
			continue
		case remaining > 0:
			remaining--
		default:
			remove = append(remove, id)
		}
	}
	if len(missing)+len(remove) == 0 {
		return nil
	}
	// 每批操作前核实仓库身份。即使仅对账历史缺失项，也需要再次确认仓库身份。
	if id, err := r.identity(); err != nil || id != res.RepositoryId {
		return errRepo
	}
	if len(remove) == 0 {
		res.RemovedSnapshotIds = missing
		return nil
	}
	var forgetErr error
	attempted := 0
	for batch := range slices.Chunk(remove, 128) {
		if attempted > 0 {
			if id, err := r.identity(); err != nil || id != res.RepositoryId {
				return errRepo
			}
		}
		attempted += len(batch)
		if _, forgetErr = r.command("forget", batch...); forgetErr != nil {
			break
		}
	}
	// 多批共享一次终态清单。命令部分失败时仍只回传已证实缺失的已知项。
	after, err := r.snapshots(res.SnapshotId, true)
	if err != nil {
		return err
	}
	if id, err := r.identity(); err != nil || id != res.RepositoryId {
		return errRepo
	}
	for _, id := range append(missing, remove[:attempted]...) {
		if _, exists := after[id]; exists {
			forgetErr = errOutput
		} else {
			res.RemovedSnapshotIds = append(res.RemovedSnapshotIds, id)
		}
	}
	return forgetErr
}

func failureCode(err error, fallback string) string {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "INTERRUPTED"
	case errors.Is(err, syscall.ENOSPC), errors.Is(err, syscall.EDQUOT):
		return "INSUFFICIENT_SPACE"
	case errors.Is(err, errPath):
		return "INVALID_PATH"
	case errors.Is(err, errChanged):
		return "SOURCE_CHANGED"
	case errors.Is(err, errAuth):
		return "AUTH_FAILED"
	case errors.Is(err, errRepo):
		return "REPOSITORY_UNAVAILABLE"
	case errors.Is(err, exec.ErrNotFound), errors.Is(err, exec.ErrDot):
		return "TOOL_MISSING"
	default:
		return fallback
	}
}

func newRepository(ctx context.Context, req *workerpb.CreateWorldBackupRequest, job string, env []string, run runner) *repository {
	// 工具的临时文件与待上传目录分离，避免把本次工具缓存纳入快照。
	tmp := filepath.Join(job, "tmp")
	env = append(env, "HOME="+tmp, "TMPDIR="+tmp, "TEMP="+tmp, "TMP="+tmp, "RESTIC_CACHE_DIR="+tmp)
	return &repository{ctx: ctx, run: run, dir: filepath.Join(job, "data"), host: "jm-" + req.InstanceUuid, tag: "jm-instance=" + req.InstanceUuid, runTag: "jm-run=" + req.RunId, env: env}
}
