package gitops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/wcpe/JianManager/internal/platform/localpath"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

// A mirror is chosen by the installation owner. API callers never supply
// filesystem paths, executables, arbitrary refs, or remote transport settings.
type localMirror struct{ dir, repo, git string }

func NewConfigured(db *gorm.DB, client func() *http.Client, dir, repo string) (*Service, error) {
	if dir == "" && repo == "" {
		return New(db, client), nil
	}
	m, err := openMirror(dir, repo)
	if err != nil {
		return nil, err
	}
	return newService(db, client, slog.Default(), m), nil
}
func openMirror(dir, repo string) (*localMirror, error) {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok || !validRepo(owner, name) || dir == "" {
		return nil, ErrInvalidRequest
	}
	abs, e := filepath.Abs(dir)
	if e != nil {
		return nil, ErrInvalidRequest
	}
	real, e := filepath.EvalSymlinks(abs)
	// Windows can expand short names and change volume/path casing even
	// without a link. Check each component before accepting a canonical path.
	if e != nil || !localpath.Direct(abs) {
		return nil, ErrInvalidRequest
	}
	bin, e := exec.LookPath("git")
	if e != nil || !filepath.IsAbs(bin) {
		return nil, errUnavailable
	}
	m := &localMirror{dir: real, repo: repo, git: bin}
	b, e := m.run(context.Background(), 128, "rev-parse", "--is-bare-repository", "--show-object-format")
	if e != nil || strings.Join(strings.Fields(string(b)), " ") != "true sha1" {
		return nil, ErrInvalidRequest
	}
	return m, nil
}
func (m *localMirror) allows(b model.GitOpsBinding) bool {
	return b.Owner+"/"+b.Repo == m.repo && b.Branch == "main" && b.TokenEnv == "" && b.WebhookEnv == ""
}
func (m *localMirror) run(ctx context.Context, max int64, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, githubTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, m.git, append([]string{"--no-pager", "--no-replace-objects", "--git-dir=" + m.dir}, args...)...)
	cmd.Env = []string{"LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_ALLOW_PROTOCOL="}
	if runtime.GOOS == "windows" {
		for _, k := range []string{"PATH", "SYSTEMROOT", "WINDIR", "TEMP", "TMP"} {
			if v := os.Getenv(k); v != "" {
				cmd.Env = append(cmd.Env, k+"="+v)
			}
		}
	}
	cmd.Dir = m.dir
	pipe, e := cmd.StdoutPipe()
	if e != nil || cmd.Start() != nil {
		return nil, errUnavailable
	}
	b, e := io.ReadAll(io.LimitReader(pipe, max+1))
	if e != nil || int64(len(b)) > max {
		cancel()
		_ = cmd.Wait()
		return nil, ErrPayloadTooLarge
	}
	if cmd.Wait() != nil {
		return nil, ErrNotFound
	}
	return b, nil
}
func (m *localMirror) head(ctx context.Context, b model.GitOpsBinding) (revision, *bool, error) {
	if !m.allows(b) {
		return revision{}, nil, ErrForbidden
	}
	out, err := m.run(ctx, 256, "log", "-1", "--no-show-signature", "--format=%H %T", "refs/heads/main", "--")
	parts := strings.Fields(string(out))
	if err != nil || len(parts) != 2 || !objectID.MatchString(parts[0]) || !objectID.MatchString(parts[1]) {
		return revision{}, nil, errNotFound
	}
	protected := true
	return revision{parts[0], parts[1]}, &protected, nil
}

// Translate only the three immutable object reads into the existing validators.
func (m *localMirror) read(ctx context.Context, source model.GitOpsSource, endpoint string, dest any) error {
	if !m.allows(source.GitOpsBinding) {
		return ErrForbidden
	}
	kind, oid, ok := strings.Cut(endpoint, "/")
	if kind == "trees" {
		oid = strings.TrimSuffix(oid, "?recursive=1")
	}
	if !ok || !objectID.MatchString(oid) {
		return ErrInvalidRequest
	}
	var value any
	switch kind {
	case "commits":
		raw, e := m.run(ctx, 16384, "log", "-1", "--no-show-signature", "--format=%H %T %ct %P", oid, "--")
		if e != nil {
			return e
		}
		v := strings.Fields(string(raw))
		if len(v) < 3 || v[0] != oid {
			return errInvalidResponse
		}
		stamp, e := strconv.ParseInt(v[2], 10, 64)
		if e != nil {
			return errInvalidResponse
		}
		c := gitCommit{gitObject: gitObject{SHA: oid}, Tree: gitObject{SHA: v[1]}, Parents: []gitObject{}}
		c.Committer.Date = time.Unix(stamp, 0).UTC()
		for _, p := range v[3:] {
			c.Parents = append(c.Parents, gitObject{SHA: p})
		}
		value = c
	case "trees":
		raw, e := m.run(ctx, 4<<20, "ls-tree", "-rtlz", oid)
		if e != nil {
			return e
		}
		entries := []gitTreeEntry{}
		for _, row := range bytes.Split(raw, []byte{0}) {
			if len(row) == 0 {
				continue
			}
			fields, name, ok := bytes.Cut(row, []byte{'\t'})
			meta := strings.Fields(string(fields))
			if !ok || !utf8.Valid(name) || len(meta) != 4 || len(entries) >= 10000 {
				return errInvalidResponse
			}
			item := gitTreeEntry{gitObject: gitObject{SHA: meta[2]}, Mode: meta[0], Type: meta[1], Path: string(name)}
			if item.Type == "blob" {
				size, e := strconv.ParseInt(meta[3], 10, 64)
				if e != nil || size < 0 {
					return errInvalidResponse
				}
				item.Size = &size
			}
			entries = append(entries, item)
		}
		value = map[string]any{"tree": entries, "sha": oid, "truncated": false}
	case "blobs":
		raw, e := m.run(ctx, maxRemoteFileSize, "cat-file", "blob", oid)
		if e != nil {
			return e
		}
		value = map[string]any{"sha": oid, "size": len(raw), "encoding": "base64", "content": base64.StdEncoding.EncodeToString(raw)}
	default:
		return ErrForbidden
	}
	data, e := json.Marshal(value)
	if e != nil || json.Unmarshal(data, dest) != nil {
		return errInvalidResponse
	}
	return nil
}

// SetupMirror exposes only the configured logical repository and verified local head.
func (s *Service) SetupMirror(ctx context.Context) (string, string, error) {
	if !s.Mirror() {
		return "", "", ErrForbidden
	}
	m := s.github.mirror
	owner, repo, _ := strings.Cut(m.repo, "/")
	rev, _, err := m.head(ctx, model.GitOpsBinding{Owner: owner, Repo: repo, Branch: "main"})
	return m.repo, rev.commit, err
}
