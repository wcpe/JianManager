package gitops

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wcpe/JianManager/internal/platform/managedsvc"
)

type pullCipher interface {
	Encrypt(string) (string, error)
	Decrypt(string) (string, error)
}
type PullStatus struct {
	Enabled     bool       `json:"enabled"`
	Busy        bool       `json:"busy"`
	Revision    uint64     `json:"revision"`
	LastOK      *time.Time `json:"lastOK,omitempty"`
	LastAttempt *time.Time `json:"lastAttempt,omitempty"`
	Commit      string     `json:"commit,omitempty"`
	Error       string     `json:"error,omitempty"`
}
type pullState struct {
	Repository string
	Ciphertext string
	Status     PullStatus
}
type MirrorPull struct {
	gate    sync.Mutex
	mu      sync.Mutex
	status  PullStatus
	state   pullState
	path    string
	service *Service
	cipher  pullCipher
	denied  func() bool
	fetch   func(context.Context, string) (string, error)
}

var errPull = errors.New("pull unavailable")

func (s *Service) NewMirrorPull(ctx context.Context, dir string, enc pullCipher, denied func() bool) (*MirrorPull, error) {
	if !s.Mirror() || enc == nil || denied == nil {
		return nil, errPull
	}
	m := s.github.mirror
	p := &MirrorPull{service: s, cipher: enc, path: filepath.Join(dir, "mirror-pull.json"), denied: denied, fetch: m.fetchGitHub}
	p.state.Repository = m.repo
	if info, err := os.Lstat(p.path); err == nil {
		if !info.Mode().IsRegular() || !managedsvc.PrivateInput(p.path, info) || info.Size() > 16384 {
			return nil, errPull
		}
		raw, e := os.ReadFile(p.path)
		if e != nil || json.Unmarshal(raw, &p.state) != nil || p.state.Repository != m.repo || p.state.Status.Enabled != (p.state.Ciphertext != "") {
			return nil, errPull
		}
		p.status = p.state.Status
	} else if !os.IsNotExist(err) {
		return nil, errPull
	}
	go func() {
		timer := time.NewTimer(5 * time.Minute)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
				if st := p.Status(); st.Enabled && !st.Busy {
					_ = p.Apply(ctx, st.Revision, "refresh", "")
				}
				timer.Reset(5 * time.Minute)
			}
		}
	}()
	return p, nil
}
func (p *MirrorPull) Status() PullStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}
func (p *MirrorPull) publish(s PullStatus) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status = s
}
func (p *MirrorPull) write(next pullState) error {
	raw, e := json.Marshal(next)
	if e != nil {
		return errPull
	}
	f, e := os.CreateTemp(filepath.Dir(p.path), ".pull-*")
	if e != nil {
		return errPull
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	if closeErr := f.Close(); e != nil || closeErr != nil || os.Rename(f.Name(), p.path) != nil {
		return errPull
	}
	p.state = next
	return nil
}
func (p *MirrorPull) Apply(ctx context.Context, rev uint64, action, token string) error {
	if !p.gate.TryLock() {
		return ErrRevisionConflict
	}
	defer p.gate.Unlock()
	next := p.state
	if rev != next.Status.Revision {
		return ErrRevisionConflict
	}
	if action == "remove" {
		if token != "" {
			return ErrInvalidRequest
		}
		next = pullState{Repository: next.Repository, Status: PullStatus{Revision: rev + 1}}
		if err := p.write(next); err != nil {
			return err
		}
		p.publish(next.Status)
		return nil
	}
	if action != "connect" && action != "refresh" {
		return ErrInvalidRequest
	}
	if p.denied() {
		return ErrForbidden
	}
	if action == "refresh" {
		if !next.Status.Enabled || token != "" {
			return ErrInvalidRequest
		}
		var e error
		token, e = p.cipher.Decrypt(next.Ciphertext)
		if e != nil {
			return errPull
		}
	}
	if len(token) < 16 || len(token) > 512 || strings.IndexFunc(token, func(r rune) bool { return r < 33 || r > 126 }) >= 0 {
		return ErrInvalidRequest
	}
	st := next.Status
	st.Busy = true
	p.publish(st)
	defer func() { p.publish(p.state.Status) }()
	bounded, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	head, e := p.fetch(bounded, token)
	now := time.Now().UTC()
	next.Status.LastAttempt = &now
	if e != nil || !objectID.MatchString(head) || p.denied() {
		// A rejected replacement must not mark the existing credential as broken.
		if action == "refresh" {
			next.Status.Error = "FETCH_FAILED"
			_ = p.write(next)
		}
		return errPull
	}
	if action == "connect" {
		encrypted, e := p.cipher.Encrypt(token)
		if e != nil || encrypted == "" {
			return errPull
		}
		next.Ciphertext = encrypted
		next.Status.Revision++
	}
	next.Status.Enabled = true
	next.Status.LastOK = &now
	next.Status.Commit = head
	next.Status.Error = ""
	if e = p.write(next); e != nil {
		return e
	}
	_ = p.service.Sync(ctx)
	return nil
}

// Fixed destination and refspec. The authorization value never goes into argv,
// a remote URL, repository configuration or a client-visible error.
func (m *localMirror) fetchGitHub(ctx context.Context, token string) (string, error) {
	head, e := m.run(ctx, 128, "rev-parse", "refs/heads/main")
	if e != nil {
		return "", errPull
	}
	url := "https://github.com/" + m.repo + ".git"
	cmd := exec.CommandContext(ctx, m.git, "--no-replace-objects", "--git-dir="+m.dir, "-c", "http.followRedirects=false", "-c", "credential.helper=", "-c", "fetch.fsckObjects=true", "fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-maintenance", url, "refs/heads/main:refs/remotes/incoming/main")
	cmd.Dir = m.dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http." + url + ".extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if cmd.Run() != nil {
		return "", errPull
	}
	return m.advance(ctx, strings.TrimSpace(string(head)))
}

func (m *localMirror) advance(ctx context.Context, previous string) (string, error) {
	raw, e := m.run(ctx, 128, "rev-parse", "refs/remotes/incoming/main")
	head := strings.TrimSpace(string(raw))
	if e != nil || !objectID.MatchString(head) || !objectID.MatchString(previous) {
		return "", errPull
	}
	if _, e = m.run(ctx, 256, "merge-base", "--is-ancestor", previous, head); e != nil {
		return "", errPull
	}
	files, e := m.run(ctx, 8<<20, "ls-tree", "-rz", head)
	if e != nil {
		return "", errPull
	}
	for _, row := range strings.Split(string(files), "\x00") {
		if row == "" {
			continue
		}
		mode, name, ok := strings.Cut(row, "\t")
		if !ok || (!strings.HasPrefix(mode, "100644 blob ") && !strings.HasPrefix(mode, "100755 blob ")) {
			return "", errPull
		}
		name = strings.ToLower(name)
		for _, root := range []string{"environments/", "release-artifacts/"} {
			if strings.HasPrefix(name, root) && !strings.HasPrefix(name, root+"prod/") {
				return "", errPull
			}
		}
		for _, suffix := range []string{".jar", ".key", ".pem", ".p12", ".db", ".sqlite", ".env"} {
			if strings.HasSuffix(name, suffix) {
				return "", errPull
			}
		}
	}
	if _, e = m.run(ctx, 256, "update-ref", "refs/heads/main", head, previous); e != nil {
		return "", errPull
	}
	return head, nil
}
