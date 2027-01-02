package service

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"github.com/wcpe/JianManager/internal/platform/pluginconfig"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ReleaseDesk struct {
	adminReview       func(uint, []uint) bool
	ArchiveAccess     func(user, group uint, review bool) bool
	AgentWriteAllowed func(uint, uint, string, string) bool
	snapshots         *SnapshotService
	files             *FileService
	plane             *Deployment
	db                *gorm.DB
	ws                *gitops.WorkspaceService
	source            *gitops.Service
	assets            *AssetService
	catalog           *ArtifactCatalogService
	node              deskNode
	allowed           func(actor, target uint, review bool) bool
}

type deskNode interface {
	Inspect(context.Context, *model.Instance) (string, error)
	Read(context.Context, *model.Instance, string) (deskValue, error)
	Prepare(context.Context, *model.Instance, deskFile) error
	Write(context.Context, *model.Instance, deskFile) error
	Stop(context.Context, *model.Instance, string) error
	Start(context.Context, *model.Instance) error
	Verify(context.Context, *model.Instance, string, []deskFile) (string, error)
}

type DeskRequest struct {
	Paths          []string   `json:"paths,omitempty"`
	SourceRevision uint64     `json:"sourceRevision,omitempty"`
	Proof          *TestProof `json:"proof,omitempty"`
	shared         *model.Instance
	Target         uint   `json:"target"`
	Kind           string `json:"kind"`
	Reason         string `json:"reason"`
	WorkspaceID    uint   `json:"workspaceId"`
	Commit         string `json:"commit"`
	ParentID       uint   `json:"parentId"`
	Path           string `json:"path"`
	Content        string `json:"content"`
	Before         string `json:"before"`
	Live           bool   `json:"live"`
}

func missingDeskFile(name string) deskValue {
	return deskValue{Missing: true, SHA256: deskDigest([]string{"missing", name})}
}

type deskValue struct {
	Missing bool     `json:"missing,omitempty"`
	SHA256  string   `json:"sha256"`
	Text    string   `json:"text,omitempty"`
	Jar     *DeskJar `json:"jar,omitempty"`
}
type deskFile struct {
	Path   string    `json:"path"`
	Before deskValue `json:"before"`
	After  deskValue `json:"after"`
}
type deskPlan struct {
	Independent     bool   `json:"independent,omitempty"`
	SourceRevision  uint64 `json:"sourceRevision,omitempty"`
	WindowID        uint   `json:"windowId,omitempty"`
	WindowRevision  uint64 `json:"windowRevision,omitempty"`
	attempted       map[string]bool
	StandaloneStart bool       `json:"standaloneStart,omitempty"`
	Proof           *TestProof `json:"proof,omitempty"`
	NodeID          uint       `json:"nodeId,omitempty"`
	Binding         string
	Generation      string
	Role            model.InstanceRole
	Live            bool
	Files           []deskFile
	Source          string
}
type DeskDetail struct {
	CanSelfReview bool `json:"canSelfReview,omitempty"`
	model.ReleaseOperation
	Live  bool       `json:"live"`
	Files []deskFile `json:"files"`
}
type DeskVersion struct {
	Commit         string    `json:"commit"`
	SnapshotDigest string    `json:"snapshotDigest"`
	CreatedAt      time.Time `json:"createdAt"`
}

func (s *ReleaseDesk) target(actor, id uint, review bool) (*model.Instance, string, error) {
	if id == 0 || actor == 0 || s.allowed == nil || !s.allowed(actor, id, review) {
		return nil, "", gitops.ErrForbidden
	}
	var i model.Instance
	if s.db.First(&i, id).Error != nil || i.UUID == "" || i.NodeID == 0 || !deskName.MatchString(i.Name) || i.Type != model.InstanceTypeMinecraftJava && !(deskEnvironment(&i) == "test" && isBedrock(&i)) || i.ImportState != "" || i.RuntimeDriftPID != 0 {
		return nil, "", ErrDeskBlocked
	}
	env := deskEnvironment(&i)
	if !s.plane.permits(env) {
		return nil, "", ErrPlaneMismatch
	}
	if env == "" || !slices.Contains([]model.InstanceRole{model.InstanceRoleBackend, model.InstanceRoleProxy}, i.Role) {
		return nil, "", ErrDeskBlocked
	}
	return &i, env, nil
}

func deskDigest(value any) string {
	b, _ := json.Marshal(value)
	return gitops.ManifestDigest(b)
}
func deskBinding(i *model.Instance) string {
	return deskDigest([]any{i.ID, i.UUID, i.NodeID, i.Name, i.WorkDir, i.ServerPort, i.LifecycleRevision, i.Status, i.Tags, i.StartCommand, i.ProcessType, i.Role, i.Type})
}

func operationDigest(o *model.ReleaseOperation) string {
	return deskDigest([]any{o.OwnerID, o.InstanceID, o.InstanceName, o.Environment, o.Kind, o.Reason, o.Commit, o.ParentID, o.Plan, o.ExpiresAt.Unix()})
}
func (s *ReleaseDesk) Versions(ctx context.Context, actor, ws uint) ([]DeskVersion, error) {
	if _, err := s.ws.GetWorkspace(ctx, ws, actor); err != nil {
		return nil, err
	}
	items := []DeskVersion{}
	err := s.db.WithContext(ctx).Model(&model.GitOpsWorkspaceCommit{}).Select("commit_sha AS `commit`, snapshot_digest, created_at").Where("workspace_id = ? AND author_id = ? AND snapshot_digest <> ''", ws, actor).Order("id DESC").Limit(50).Scan(&items).Error
	return items, err
}

func (s *ReleaseDesk) List(ctx context.Context, actor, id uint) ([]model.ReleaseOperation, error) {
	if s.allowed == nil || (!s.allowed(actor, id, true) && !s.allowed(actor, id, false)) {
		return nil, gitops.ErrForbidden
	}
	rows := []model.ReleaseOperation{}
	q := s.db.WithContext(ctx).Omit("plan").Where("instance_id = ?", id)
	if !s.allowed(actor, id, true) {
		q = q.Where("owner_id = ?", actor)
	}
	err := q.Order("id DESC").Limit(60).Find(&rows).Error
	return rows, err
}

func (s *ReleaseDesk) Detail(ctx context.Context, actor, id uint) (DeskDetail, error) {
	var o model.ReleaseOperation
	var plan deskPlan
	if id == 0 || s.db.WithContext(ctx).First(&o, id).Error != nil || s.allowed == nil || !s.allowed(actor, o.InstanceID, o.OwnerID != actor) {
		return DeskDetail{}, gitops.ErrForbidden
	}
	if !s.plane.permits(o.Environment) || operationDigest(&o) != o.Digest || json.Unmarshal([]byte(o.Plan), &plan) != nil {
		return DeskDetail{}, ErrDeskBlocked
	}
	return DeskDetail{ReleaseOperation: o, Live: plan.Live, Files: plan.Files, CanSelfReview: actor == o.OwnerID && o.State == "review" && s.maySelfReview(actor, o.InstanceID)}, nil
}

func deskText(p, body string) (deskValue, error) {
	if err := deskConfig(p, body); err != nil {
		return deskValue{}, err
	}
	if pluginconfig.ValidPath(p) {
		if _, err := pluginBody(p, body, "test", "validation"); err != nil {
			return deskValue{}, err
		}
	}
	return deskValue{SHA256: gitops.ManifestDigest([]byte(body)), Text: body}, nil
}

func (s *ReleaseDesk) Live(ctx context.Context, actor, id uint, name string) (deskValue, error) {
	inst, _, err := s.target(actor, id, false)
	if err != nil {
		return deskValue{}, err
	}
	if !deskAllowed(inst, name) || strings.HasSuffix(name, ".jar") {
		return deskValue{}, gitops.ErrInvalidPath
	}
	v, err := s.node.Read(ctx, inst, name)
	if v.Missing {
		return deskValue{}, gitops.ErrNotFound
	}
	return v, err
}

func deskAllowed(i *model.Instance, name string) bool {
	if !deskPath(name) {
		return false
	}
	if i.Role == model.InstanceRoleProxy && i.ImportedProxyKind != "" && i.ImportedProxyKind != "velocity" && name == gitopsconfig.Velocity {
		return false
	}
	if path.Dir(name) == "plugins" && strings.HasSuffix(name, ".jar") {
		return validatePluginFileName("plugins", path.Base(name)) == nil && gitops.ValidRemotePath(name+".json")
	}
	if pluginconfig.ValidPath(name) {
		return true
	}
	return gitopsconfig.SamplePath(name) && (i.Role == model.InstanceRoleProxy) == (name == gitopsconfig.Velocity)
}

// Decode a single-target whole-file declaration. A field-level declaration
// belongs to the four-layer workflow and cannot be flattened by this endpoint.
func deskDeclaration(p, body, target string, approved bool) (deskValue, error) {
	// A protected main-branch declaration can list several targets. Extract only
	// the explicit instance mapping. Never edit multi-target declarations here.
	if !approved && !singlePluginFile(p, body, target) {
		return deskValue{}, gitops.ErrInvalidReference
	}
	parsed, err := pluginconfig.Parse(p, body)
	if err != nil || !parsed.Applies(target) {
		return deskValue{}, gitops.ErrInvalidReference
	}
	var doc struct {
		Mode                        string
		Global, Types, Environments any
		Instances                   map[string]struct{ Values yaml.Node }
	}
	if yaml.Unmarshal([]byte(body), &doc) != nil || doc.Mode != pluginconfig.File || doc.Global != nil || doc.Types != nil || doc.Environments != nil || len(doc.Instances) != len(parsed.Targets()) {
		return deskValue{}, ErrDeskBlocked
	}
	v := doc.Instances[target].Values
	if v.Kind != yaml.MappingNode {
		return deskValue{}, ErrDeskBlocked
	}
	raw, err := yaml.Marshal(&v)
	if err != nil {
		return deskValue{}, ErrDeskBlocked
	}
	return deskText(p, string(raw))
}

func (s *ReleaseDesk) committed(ctx context.Context, owner uint, i *model.Instance, in DeskRequest) (map[string]deskValue, error) {
	ws, err := s.ws.GetWorkspace(ctx, in.WorkspaceID, owner)
	if err != nil || ws.HeadCommit != in.Commit || ws.State != "ready" {
		return nil, gitops.ErrRevisionConflict
	}
	var c model.GitOpsWorkspaceCommit
	if s.db.WithContext(ctx).Where("workspace_id = ? AND author_id = ? AND commit_sha = ?", ws.ID, owner, in.Commit).First(&c).Error != nil || c.Tree != ws.HeadTree || gitops.ManifestDigest([]byte(c.ChangedFiles)) != c.SnapshotDigest {
		return nil, ErrDeskBlocked
	}
	var files map[string]string
	if json.Unmarshal([]byte(c.ChangedFiles), &files) != nil || len(files) == 0 || len(files) > maxDeskEntries {
		return nil, ErrDeskBlocked
	}
	env := deskEnvironment(i)
	cfg := repoConfig(env, i.Name, "")
	jars := repoJar(env, i.Name, "")
	jars = strings.TrimSuffix(jars, ".json")
	values := map[string]deskValue{}
	plugins := map[string]bool{}
	for key, raw := range files {
		var p string
		var val deskValue
		switch {
		case strings.HasPrefix(key, cfg):
			p = strings.TrimPrefix(key, cfg)
			val, err = deskText(p, raw)
		case strings.HasPrefix(key, jars) && strings.HasSuffix(key, ".jar.json"):
			p = strings.TrimSuffix(strings.TrimPrefix(key, jars), ".json")
			var j DeskJar
			if json.Unmarshal([]byte(raw), &j) != nil || !validSum(j.SHA256) || !safeRuntimePluginField(j.Plugin) || !safeRuntimePluginField(j.Version) || plugins[strings.ToLower(j.Plugin)] {
				return nil, ErrInvalidPluginAsset
			}
			plugins[strings.ToLower(j.Plugin)] = true
			val = deskValue{Jar: &j, SHA256: j.SHA256}
		case pluginconfig.TargetPath(key) != "":
			p = pluginconfig.TargetPath(key)
			val, err = deskDeclaration(p, raw, env+"/"+i.Name, false)
		default:
			return nil, gitops.ErrInvalidPath
		}
		if err != nil || !deskAllowed(i, p) || values[p].SHA256 != "" || (val.Jar != nil) != strings.HasSuffix(p, ".jar") {
			return nil, ErrDeskBlocked
		}
		values[p] = val
	}
	return values, nil
}

// Resolve only from the freshly checked binding. For promotion we compare
// the tested edits to the production edits before freezing production bytes.
func (s *ReleaseDesk) approvedFiles(ctx context.Context, i *model.Instance, files []deskFile) (string, map[string]deskValue, error) {
	if s.source == nil {
		return "", nil, gitops.ErrSourceUnavailable
	}
	src, err := s.source.Source(ctx)
	if err != nil || src == nil || !src.Enabled || src.State != "ready" || src.Commit == "" {
		return "", nil, gitops.ErrSourceChanged
	}
	env := deskEnvironment(i)
	selected := map[string]deskFile{}
	for _, f := range files {
		name := repoConfig(env, i.Name, f.Path)
		if f.After.Jar != nil {
			name = repoJar(env, i.Name, f.Path)
		}
		selected[name] = f
	}
	bodies, err := s.source.ReadImportFiles(ctx, *src, func(p string) bool { _, ok := selected[p]; return ok })
	if err != nil {
		return "", nil, gitops.ErrSourceChanged
	}
	approved := map[string]deskValue{}
	for k, f := range selected {
		raw, ok := bodies[k]
		if f.After.Missing && !ok {
			approved[f.Path] = missingDeskFile(f.Path)
			continue
		}
		if !ok || f.After.Missing {
			return "", nil, gitops.ErrSourceChanged
		}
		var v deskValue
		if f.After.Jar != nil {
			var j DeskJar
			if json.Unmarshal([]byte(raw), &j) != nil || j != *f.After.Jar {
				return "", nil, gitops.ErrSourceChanged
			}
			v = f.After
		} else if pluginconfig.ValidPath(f.Path) {
			v, err = deskDeclaration(f.Path, raw, env+"/"+i.Name, true)
		} else {
			v, err = deskText(f.Path, raw)
		}
		if err != nil {
			return "", nil, gitops.ErrSourceChanged
		}
		approved[f.Path] = v
	}
	return src.Commit, approved, nil
}
func (s *ReleaseDesk) checkGit(ctx context.Context, i *model.Instance, files []deskFile) (string, error) {
	sha, values, err := s.approvedFiles(ctx, i, files)
	if err != nil {
		return "", err
	}
	for _, f := range files {
		if values[f.Path].SHA256 != f.After.SHA256 {
			return "", gitops.ErrSourceChanged
		}
	}
	return sha, nil
}

func (s *ReleaseDesk) Request(ctx context.Context, actor uint, in DeskRequest) (DeskDetail, error) {
	return s.prepareRequest(ctx, actor, in, true)
}

func (s *ReleaseDesk) prepareRequest(ctx context.Context, actor uint, in DeskRequest, persist bool) (DeskDetail, error) {
	i, env, err := s.target(actor, in.Target, false)
	if err != nil {
		return DeskDetail{}, err
	}
	reason := strings.TrimSpace(in.Reason)
	if len(reason) < 4 || len(reason) > 256 || gitopsconfig.ValidateSampleText(reason) != nil || strings.ContainsAny(reason, "\r\n/\\") {
		return DeskDetail{}, gitops.ErrInvalidRequest
	}
	now := time.Now().UTC().Truncate(time.Second)
	if opHold(s.db, i.ID) || isBedrock(i) && !slices.Contains([]string{"stop", "start", "restart"}, in.Kind) {
		return DeskDetail{}, ErrDeskBlocked
	}
	o := model.ReleaseOperation{OwnerID: actor, InstanceID: i.ID, InstanceName: i.Name, Environment: env, Kind: in.Kind, Reason: reason, CreatedAt: now, ExpiresAt: now.Add(24 * time.Hour)}
	plan := deskPlan{NodeID: i.NodeID, Binding: deskBinding(i), Role: i.Role, Live: in.Live}
	if in.Live && in.Kind != "emergency" && in.Kind != "rollback" {
		return DeskDetail{}, ErrDeskBlocked
	}
	desired := map[string]deskValue{}
	tested := map[string]deskFile{}
	expected := map[string]string{}
	switch in.Kind {
	case "test", "emergency":
		if in.Kind == "test" && env != "test" || in.Kind == "emergency" && env != "prod" {
			return DeskDetail{}, ErrDeskBlocked
		}
		if len(in.Paths) > 0 {
			if in.Kind != "test" {
				return DeskDetail{}, gitops.ErrInvalidRequest
			}
			desired, err = s.sourceTest(ctx, i, in)
			if err != nil {
				return DeskDetail{}, err
			}
			plan.Source, plan.SourceRevision, o.Commit = in.Commit, in.SourceRevision, in.Commit
			break
		}
		if in.Kind == "emergency" {
			o.ExpiresAt = now.Add(30 * time.Minute)
		}
		if in.Kind == "emergency" && in.Path != "" {
			if !deskAllowed(i, in.Path) || !validSum(in.Before) || strings.HasSuffix(in.Path, ".jar") {
				return DeskDetail{}, gitops.ErrInvalidPath
			}
			desired[in.Path], err = deskText(in.Path, in.Content)
			expected[in.Path] = in.Before
		} else {
			base := i
			if in.shared != nil {
				if env != "test" || deskEnvironment(in.shared) != "test" || in.shared.Role != i.Role {
					return DeskDetail{}, ErrDeskBlocked
				}
				base = in.shared
			}
			desired, err = s.committed(ctx, actor, base, in)
			if in.shared != nil && i.ID != base.ID {
				// Never copy a test listener, forwarding or environment binding.
				for name := range desired {
					if name == gitopsconfig.Properties || name == gitopsconfig.Velocity {
						return DeskDetail{}, ErrDeskBlocked
					}
				}
			}
			o.Commit = in.Commit
		}
		if err != nil {
			return DeskDetail{}, err
		}
	case "promote", "rollback":
		if in.Kind == "promote" && s.plane != nil {
			if in.ParentID != 0 || (env != "prod" && env != "staging") {
				return DeskDetail{}, ErrTestProof
			}
			files, e := s.plane.verify(in.Proof, i, now)
			if e != nil {
				return DeskDetail{}, e
			}
			view, errView := s.SourceView(ctx)
			if errView != nil || view.State != "ready" {
				return DeskDetail{}, gitops.ErrSourceChanged
			}
			plan.SourceRevision = view.Revision
			plan.Proof = in.Proof
			o.Commit = in.Proof.Claims.Commit
			plan.Source, desired, err = s.approvedFiles(ctx, i, files)
			if err != nil {
				return DeskDetail{}, err
			}
			for _, f := range files {
				tested[f.Path] = f
			}
			break
		}
		old, err := s.Detail(ctx, actor, in.ParentID)
		if err != nil || old.OwnerID != actor || len(old.Files) == 0 || persist && old.WaveID != 0 {
			return DeskDetail{}, ErrDeskBlocked
		}
		var parent deskPlan
		if json.Unmarshal([]byte(old.Plan), &parent) != nil || i.Role != parent.Role {
			return DeskDetail{}, ErrDeskBlocked
		}
		o.ParentID, o.Commit = old.ID, old.Commit
		// Inverting a reviewed Git rollout must not silently reduce its approval level.
		if in.Kind == "rollback" && (parent.SourceRevision != 0 || parent.Independent || parent.WindowID != 0) {
			plan.Independent = true
		}
		if in.Kind == "promote" {
			if env != "prod" || old.Environment != "test" || old.Kind != "test" || old.State != "verified" || old.Receipt == "" {
				return DeskDetail{}, ErrDeskBlocked
			}
			plan.Source, desired, err = s.approvedFiles(ctx, i, old.Files)
			if err != nil {
				return DeskDetail{}, err
			}
			for _, f := range old.Files {
				tested[f.Path] = f
			}
		} else {
			if old.InstanceID != i.ID || old.Environment != env || !slices.Contains([]string{"verified", "pending_restart", "failed"}, old.State) || in.Live && !old.Live {
				return DeskDetail{}, ErrDeskBlocked
			}
			for _, f := range old.Files {
				desired[f.Path] = f.Before
				expected[f.Path] = f.After.SHA256
			}
		}
	case "restart", "stop", "start":
		if !slices.Contains([]string{"test", "staging", "prod"}, env) || in.Live {
			return DeskDetail{}, ErrDeskBlocked
		}
		o.ExpiresAt = now.Add(15 * time.Minute)
	default:
		return DeskDetail{}, gitops.ErrInvalidRequest
	}
	idle := i.Status == model.InstanceStatusStopped || in.Kind == "start" && i.Status == model.InstanceStatusCrashed
	if !idle && i.Status != model.InstanceStatusRunning || in.Kind == "start" && !idle || (in.Kind == "restart" || in.Kind == "stop" || in.Live) && i.Status != model.InstanceStatusRunning {
		return DeskDetail{}, ErrDeskBlocked
	}
	if in.Live && len(desired) != 1 {
		return DeskDetail{}, ErrDeskBlocked
	}
	plan.StandaloneStart = in.Kind == "start"
	if plan.Generation, err = s.inspectPlan(ctx, i, plan); err != nil || plan.Generation == "" {
		return DeskDetail{}, ErrDeskBlocked
	}
	modified := 0
	total := 0
	for name, want := range desired {
		if !deskAllowed(i, name) || in.Live && want.Jar != nil {
			return DeskDetail{}, ErrDeskBlocked
		}
		before, err := s.node.Read(ctx, i, name)
		if err != nil || !validSum(before.SHA256) || !before.Missing && !want.Missing && (before.Jar == nil) != (want.Jar == nil) || (before.Missing || want.Missing) && strings.HasSuffix(name, ".jar") && env != "test" {
			return DeskDetail{}, ErrDeskBlocked
		}
		if in.Live && (before.Missing || want.Missing) || want.Missing && in.Kind != "rollback" {
			return DeskDetail{}, ErrDeskBlocked
		}
		if prior, ok := tested[name]; ok && want.Jar == nil {
			if before.Missing || prior.Before.Missing {
				if !before.Missing || !prior.Before.Missing || prior.After.SHA256 != want.SHA256 || !pluginconfig.ValidPath(name) {
					return DeskDetail{}, gitops.ErrInputChanged
				}
			} else if plan.Proof != nil {
				if gitopsconfig.PromotionDigest(name, before.Text, want.Text) != prior.After.SHA256 {
					return DeskDetail{}, gitops.ErrInputChanged
				}
			} else if !gitopsconfig.SamePromotion(name, prior.Before.Text, prior.After.Text, before.Text, want.Text) {
				return DeskDetail{}, gitops.ErrInputChanged
			}
		}
		if before.Jar != nil && want.Jar != nil && before.Jar.Plugin != want.Jar.Plugin {
			return DeskDetail{}, ErrInvalidPluginAsset
		}
		if expected[name] != "" && before.SHA256 != expected[name] && !(in.Kind == "rollback" && before.SHA256 == want.SHA256) {
			return DeskDetail{}, gitops.ErrInputChanged
		}
		total += len(before.Text) + len(want.Text)
		if total > 2*gitopsconfig.MaxBytes {
			return DeskDetail{}, gitops.ErrPayloadTooLarge
		}
		if before.SHA256 != want.SHA256 {
			modified++
		}
		plan.Files = append(plan.Files, deskFile{Path: name, Before: before, After: want})
	}
	if len(desired) > 0 && modified == 0 && in.Kind != "test" {
		return DeskDetail{}, gitops.ErrInputChanged
	}
	slices.SortFunc(plan.Files, func(a, b deskFile) int { return strings.Compare(a.Path, b.Path) })
	if err = s.preflight(ctx, i, plan, actor, 0); err != nil {
		return DeskDetail{}, err
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		return DeskDetail{}, err
	}
	o.Plan = string(raw)
	o.Digest = operationDigest(&o)
	o.State = "review"
	if env == "test" && plan.SourceRevision == 0 && !plan.Independent {
		o.State = "ready"
	}
	if !persist {
		return DeskDetail{ReleaseOperation: o, Live: in.Live, Files: plan.Files}, nil
	}
	if err = s.db.WithContext(ctx).Create(&o).Error; err != nil {
		return DeskDetail{}, err
	}
	return DeskDetail{ReleaseOperation: o, Live: in.Live, Files: plan.Files}, nil
}

func (s *ReleaseDesk) preflight(ctx context.Context, i *model.Instance, p deskPlan, owner, reviewer uint) error {
	if p.Binding != deskBinding(i) || !s.allowed(owner, i.ID, false) || reviewer != 0 && (!s.allowed(reviewer, i.ID, true) || owner == reviewer && !s.maySelfReview(owner, i.ID)) {
		return gitops.ErrForbidden
	}
	if p.Proof != nil {
		if _, err := s.plane.verify(p.Proof, i, time.Now()); err != nil {
			return err
		}
	}
	if p.Independent {
		if err := s.nodeReady(ctx, i); err != nil {
			return err
		}
	}
	if p.Source != "" {
		if p.SourceRevision != 0 {
			source, err := s.SourceView(ctx)
			if err != nil || source.Revision != p.SourceRevision || source.Commit != p.Source {
				return gitops.ErrSourceChanged
			}
		}
		if err := s.nodeReady(ctx, i); err != nil {
			return err
		}
		head, err := s.checkGit(ctx, i, p.Files)
		if err != nil || head != p.Source {
			return gitops.ErrSourceChanged
		}
	}
	for _, f := range p.Files {
		if !deskAllowed(i, f.Path) {
			return ErrDeskBlocked
		}
		if err := s.node.Prepare(ctx, i, f); err != nil {
			return err
		}
		value, err := s.node.Read(ctx, i, f.Path)
		if err != nil || value.SHA256 != f.Before.SHA256 {
			return gitops.ErrInputChanged
		}
	}
	if g, err := s.inspectPlan(ctx, i, p); err != nil || g != p.Generation {
		return gitops.ErrInputChanged
	}
	return nil
}

type DeskAction struct {
	Digest       string `json:"digest"`
	Confirmation string `json:"confirmation"`
}

func (s *ReleaseDesk) Act(ctx context.Context, actor, id uint, action string, in DeskAction) (DeskDetail, error) {
	return s.act(ctx, actor, id, action, in, 0)
}

func (s *ReleaseDesk) act(ctx context.Context, actor, id uint, action string, in DeskAction, waveID uint) (DeskDetail, error) {
	o, err := s.Detail(ctx, actor, id)
	if err != nil {
		return DeskDetail{}, err
	}
	if opHold(s.db, o.InstanceID) && action != "cancel" && action != "reject" {
		return DeskDetail{}, ErrDeskBlocked
	}
	if o.WaveID != waveID && action != "sync" {
		return DeskDetail{}, ErrDeskBlocked
	}
	if o.Digest != in.Digest {
		return DeskDetail{}, gitops.ErrInputChanged
	}
	i, env, err := s.target(o.OwnerID, o.InstanceID, false)
	if err != nil || env != o.Environment {
		return DeskDetail{}, ErrDeskBlocked
	}
	var p deskPlan
	if err = json.Unmarshal([]byte(o.Plan), &p); err != nil {
		return DeskDetail{}, ErrDeskBlocked
	}
	if p.WindowID != 0 && (action == "approve" || action == "execute") {
		w, e := s.windowReady(ctx, p.WindowID, o.OwnerID, i.ID, p.WindowRevision, "")
		if e != nil || o.ID != w.OrderID || o.Kind != "test" || env != "test" || action == "execute" && (o.ReviewerID == 0 || o.ReviewerID == o.OwnerID && !s.maySelfReview(o.OwnerID, i.ID)) {
			return DeskDetail{}, ErrDeskBlocked
		}
	}
	update := map[string]any{}
	switch action {
	case "cancel":
		if actor != o.OwnerID || !slices.Contains([]string{"ready", "review"}, o.State) {
			return DeskDetail{}, gitops.ErrForbidden
		}
		update["state"] = "cancelled"
	case "approve", "reject":
		if o.State != "review" || (o.OwnerID == actor && !s.maySelfReview(actor, i.ID)) || !s.allowed(actor, i.ID, true) || !time.Now().Before(o.ExpiresAt) {
			return DeskDetail{}, gitops.ErrForbidden
		}
		update["state"] = "rejected"
		if action == "approve" {
			if err = s.preflight(ctx, i, p, o.OwnerID, actor); err != nil {
				return DeskDetail{}, err
			}
			update["state"] = "ready"
		}
		update["reviewer_id"] = actor
	case "sync":
		if !o.NeedsSync || actor != o.OwnerID {
			return DeskDetail{}, ErrDeskBlocked
		}
		// A failed operation may have stopped before the first write. Reconcile
		// only recorded originals or candidates, never arbitrary live content.
		observed := slices.Clone(o.Files)
		for idx, f := range observed {
			v, e := s.node.Read(ctx, i, f.Path)
			if e != nil || (v.SHA256 != f.After.SHA256 && (o.State != "failed" || v.SHA256 != f.Before.SHA256)) {
				return DeskDetail{}, gitops.ErrInputChanged
			}
			if v.SHA256 != f.After.SHA256 {
				observed[idx].After = f.Before
			}
		}
		if _, err = s.checkGit(ctx, i, observed); err != nil {
			return DeskDetail{}, err
		}
		for _, f := range observed {
			v, e := s.node.Read(ctx, i, f.Path)
			if e != nil || v.SHA256 != f.After.SHA256 {
				return DeskDetail{}, gitops.ErrInputChanged
			}
		}
		update["needs_sync"] = false
	case "execute":
		if actor != o.OwnerID || o.State != "ready" || !time.Now().Before(o.ExpiresAt) || in.Confirmation != i.Name || (env == "prod" || env == "staging" || p.SourceRevision != 0 || p.Independent) && (o.ReviewerID == 0 || o.ReviewerID == actor && !s.maySelfReview(actor, i.ID)) {
			return DeskDetail{}, gitops.ErrForbidden
		}
		if err = s.preflight(ctx, i, p, o.OwnerID, o.ReviewerID); err != nil {
			return DeskDetail{}, err
		}
		update["state"] = "running"
	default:
		return DeskDetail{}, gitops.ErrInvalidRequest
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if action == "approve" && !time.Now().Before(o.ExpiresAt) {
			return gitops.ErrApprovalStale
		}
		if action == "execute" {
			var current model.Instance
			if tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, i.ID).Error != nil || p.Binding != deskBinding(&current) || !time.Now().Before(o.ExpiresAt) {
				return gitops.ErrInputChanged
			}
			if s.snapshots != nil {
				if p.WindowID != 0 {
					locked := tx.Model(&model.ServiceWindow{}).Where("id=? AND order_id=? AND busy='' AND revision=? AND state='backed_up' AND held_target=?", p.WindowID, id, p.WindowRevision, i.ID).Update("busy", "release")
					if locked.Error != nil || locked.RowsAffected != 1 {
						return ErrDeskBlocked
					}
				} else {
					var held int64
					if tx.Model(&model.ServiceWindow{}).Where("held_target=? OR held_gateway=?", i.ID, i.ID).Count(&held).Error != nil || held != 0 {
						return ErrDeskBlocked
					}
				}
			}
			var count int64
			if tx.Model(&model.ReleaseOperation{}).Where("instance_id = ? AND state = ?", i.ID, "running").Count(&count).Error != nil || count != 0 {
				return ErrDeskBlocked
			}
			if o.Kind == "promote" {
				var unresolved []model.ReleaseOperation
				if tx.Where("instance_id = ? AND needs_sync = ?", i.ID, true).Find(&unresolved).Error != nil {
					return ErrDeskBlocked
				}
				for _, prev := range unresolved {
					var pending deskPlan
					if operationDigest(&prev) != prev.Digest || json.Unmarshal([]byte(prev.Plan), &pending) != nil {
						return ErrDeskBlocked
					}
					for _, a := range pending.Files {
						for _, b := range p.Files {
							if a.Path == b.Path {
								return gitops.ErrInputChanged
							}
						}
					}
				}
			}
			if tx.Table("delivery_batches b").Joins("JOIN delivery_targets t ON t.batch_id=b.id").Where("t.target_id = ? AND b.state IN ?", i.ID, []string{"preparing", "applying"}).Count(&count).Error != nil || count != 0 {
				return ErrDeskBlocked
			}
		}
		res := tx.Model(&model.ReleaseOperation{}).Where("id = ? AND state = ? AND digest = ? AND reviewer_id = ?", id, o.State, o.Digest, o.ReviewerID).Updates(update)
		if res.Error != nil || res.RowsAffected != 1 {
			return gitops.ErrRevisionConflict
		}
		return nil
	})
	if err != nil {
		return DeskDetail{}, err
	}
	if action == "execute" {
		// After the claim a disconnected browser must not cause a second stop.
		run, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
		defer cancel()
		if p.WindowID != 0 {
			p.attempted = map[string]bool{}
		}
		state, receipt, runErr := s.apply(run, i, &o.ReleaseOperation, p)
		updates := map[string]any{"state": state, "receipt": receipt}
		if runErr == nil && state == "verified" {
			updates["verified_at"] = time.Now().UTC().Truncate(time.Second)
		}
		if runErr != nil {
			updates["state"] = "failed"
			switch runErr {
			case errPlayersOnline:
				updates["failure"] = "PLAYERS_ONLINE"
			case errPlayerCountUnavailable:
				updates["failure"] = "PLAYER_COUNT_UNAVAILABLE"
			default:
				updates["failure"] = "RECHECK_FILES_AND_PROCESS"
			}
		}
		if o.Kind == "emergency" || o.Kind == "rollback" && env == "prod" {
			updates["needs_sync"] = true
		}
		var windowUpdate map[string]any
		if p.WindowID != 0 {
			windowUpdate = map[string]any{"busy": "", "revision": p.WindowRevision + 1, "state": "running", "failure": "", "verified_run": receipt, "ready_at": time.Now().UTC()}
			if runErr != nil {
				rollbackID, restored, err := s.recoverBundle(run, &o.ReleaseOperation, p, p.attempted)
				updates["recovery_id"] = rollbackID
				if err == nil {
					updates["failure"] = "AUTO_RESTORED"
					windowUpdate["verified_run"] = restored
					windowUpdate["failure"] = "AUTO_RESTORED"
				} else {
					windowUpdate["state"] = "blocked"
					windowUpdate["verified_run"] = ""
					windowUpdate["failure"] = "RECOVERY_BLOCKED"
				}
			}
		}
		if err = s.db.Transaction(func(tx *gorm.DB) error {
			if windowUpdate != nil {
				r := tx.Model(&model.ServiceWindow{}).Where("id=? AND busy='release' AND order_id=?", p.WindowID, id).Updates(windowUpdate)
				if r.Error != nil || r.RowsAffected != 1 {
					return ErrDeskBlocked
				}
			}
			res := tx.Model(&model.ReleaseOperation{}).Where("id = ? AND state = ?", id, "running").Updates(updates)
			if res.Error != nil || res.RowsAffected != 1 {
				return ErrDeskBlocked
			}
			if runErr == nil && o.Kind == "rollback" && env == "prod" {
				return tx.Model(&model.ReleaseOperation{}).Where("id = ? AND instance_id = ?", o.ParentID, i.ID).UpdateColumn("needs_sync", false).Error
			}
			return nil
		}); err != nil {
			return DeskDetail{}, err
		}
	}
	return s.Detail(ctx, actor, id)
}

func (s *ReleaseDesk) apply(ctx context.Context, i *model.Instance, o *model.ReleaseOperation, p deskPlan) (string, string, error) {
	previous := p.Generation
	var done []string
	fail := func() (string, string, error) { return "failed", strings.Join(done, ","), ErrDeskBlocked }
	authorized := func() bool {
		return ctx.Err() == nil && s.allowed(o.OwnerID, i.ID, false) && ((o.Environment != "prod" && o.Environment != "staging" && p.WindowID == 0 && p.SourceRevision == 0 && !p.Independent) || o.ReviewerID != 0 && (o.OwnerID != o.ReviewerID || s.maySelfReview(o.OwnerID, i.ID)) && s.allowed(o.ReviewerID, i.ID, true))
	}
	if !authorized() {
		return fail()
	}
	// Re-read after the claim: approval, another instance and Git may all
	// have changed during the first preflight.
	if err := s.preflight(ctx, i, p, o.OwnerID, o.ReviewerID); err != nil || !authorized() || !time.Now().Before(o.ExpiresAt) {
		return fail()
	}
	if !p.Live && i.Status == model.InstanceStatusRunning {
		if err := s.node.Stop(ctx, i, previous); err != nil {
			if err == errPlayersOnline || err == errPlayerCountUnavailable {
				return "failed", "", err
			}
			return fail()
		}
		done = append(done, "stopped")
	}
	if o.Kind == "stop" {
		return "stopped", "stopped", nil
	}
	for _, f := range p.Files {
		if !authorized() {
			return fail()
		}
		if f.Before.SHA256 != f.After.SHA256 {
			actual, e := s.node.Read(ctx, i, f.Path)
			if e != nil || actual.SHA256 != f.Before.SHA256 {
				return fail()
			}
			if p.attempted != nil {
				p.attempted[f.Path] = true
			}
			if s.node.Write(ctx, i, f) != nil {
				return fail()
			}
		}
		v, e := s.node.Read(ctx, i, f.Path)
		if e != nil || v.SHA256 != f.After.SHA256 {
			return fail()
		}
		done = append(done, f.Path)
	}
	if p.Live {
		return "pending_restart", strings.Join(done, ","), nil
	}
	if !authorized() {
		return fail()
	}
	var startErr error
	if worker, ok := s.node.(*deskWorker); ok && p.StandaloneStart {
		if o.Kind != "start" || len(p.Files) != 0 || !canColdStart(i) {
			return fail()
		}
		startErr = worker.start(ctx, i, true)
	} else {
		startErr = s.node.Start(ctx, i)
	}
	if startErr != nil {
		return fail()
	}
	generation, err := s.node.Verify(ctx, i, previous, p.Files)
	if err != nil || generation == previous || !validSum(generation) {
		return fail()
	}
	return "verified", generation, nil
}

// A crash can leave partial writes. Never retry an unacknowledged operation on boot.
func (s *ReleaseDesk) Recover() error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		if tx.Migrator().HasTable(&model.OperationPlan{}) {
			// Never replay a gate change or a stop on restart. Keep holds, revoke
			// delegation, discard stale confirmations and require a human retry.
			if e := tx.Model(&model.OperationPlan{}).Where("busy <> ''").Updates(map[string]any{"busy": "", "delegated": false, "failure": "CHECK_STATE", "revision": gorm.Expr("revision+1")}).Error; e != nil {
				return e
			}
		}
		if tx.Migrator().HasTable(&model.ArchiveJob{}) {
			if e := tx.Model(&model.ArchiveJob{}).Where("state=?", "running").Updates(map[string]any{"state": "interrupted", "revision": gorm.Expr("revision+1")}).Error; e != nil {
				return e
			}
		}
		if tx.Migrator().HasTable(&model.ServiceWindow{}) {
			if err := tx.Model(&model.ServiceWindow{}).Where("busy <> ''").Updates(map[string]any{"busy": "", "state": "blocked", "revision": gorm.Expr("revision+1"), "failure": "CHECK_STATE"}).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&model.ReleaseOperation{}).Where("state=? AND environment=? AND kind IN ?", "running", "prod", []string{"emergency", "rollback"}).UpdateColumn("needs_sync", true).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.ReleaseOperation{}).Where("state = ?", "running").Updates(map[string]any{"state": "failed", "failure": "RECHECK_FILES_AND_PROCESS"}).Error; err != nil {
			return err
		}
		if !tx.Migrator().HasTable(&model.ReleaseWave{}) {
			return nil
		}
		var waves []model.ReleaseWave
		if err := tx.Where("state IN ?", []string{"running", "pausing"}).Find(&waves).Error; err != nil {
			return err
		}
		for _, w := range waves {
			// A crash can fall between saving a verified child and advancing the parent.
			// Only count a contiguous sequence with matching plans and real receipts.
			var rows []model.ReleaseOperation
			if err := tx.Where("wave_id=?", w.ID).Order("sequence,id").Find(&rows).Error; err != nil {
				return err
			}
			pos := 0
			summaries := make([]DeskDetail, len(rows))
			for j, r := range rows {
				summaries[j].ReleaseOperation = r
				if r.Sequence == j && j == pos && r.Environment == w.Environment && r.OwnerID == w.OwnerID && r.State == "verified" && validSum(r.Receipt) && r.Digest == operationDigest(&r) {
					pos++
				}
			}
			state := "blocked"
			if len(rows) > 0 && w.Digest == waveDigest(w, summaries) && pos == len(rows) {
				state = "verified"
				if w.ParentID != 0 {
					if err := tx.Model(&model.ReleaseWave{}).Where("id=? AND state=?", w.ParentID, "reversing").Update("state", "reverted").Error; err != nil {
						return err
					}
				}
			}
			if err := tx.Model(&w).Updates(map[string]any{"position": pos, "state": state}).Error; err != nil {
				return err
			}
		}
		return nil
	})
}

// Backport writes only to an unchanged, private Git workspace. Publishing or
// clearing the reconciliation flag is a separate operation.
func (s *ReleaseDesk) Backport(ctx context.Context, actor, id, workspace uint, revision uint64, digest string) (*model.GitOpsWorkspace, error) {
	o, err := s.Detail(ctx, actor, id)
	if err != nil || actor != o.OwnerID || !o.NeedsSync || o.Digest != digest || !slices.Contains([]string{"pending_restart", "verified"}, o.State) {
		return nil, ErrDeskBlocked
	}
	i, env, err := s.target(actor, o.InstanceID, false)
	if err != nil || i.Name != o.InstanceName || env != "prod" {
		return nil, ErrDeskBlocked
	}
	ws, err := s.ws.GetWorkspace(ctx, workspace, actor)
	if err != nil || ws.Revision != revision || ws.State != "ready" {
		return nil, gitops.ErrRevisionConflict
	}
	src, err := s.source.Source(ctx)
	if err != nil || src == nil || src.State != "ready" || ws.HeadCommit != src.Commit || ws.HeadTree != src.Tree {
		return nil, gitops.ErrSourceChanged
	}
	old, err := s.ws.Files(ctx, workspace, actor, "")
	if err != nil {
		return nil, err
	}
	rows := map[string]string{}
	for _, f := range old {
		rows[f.Path] = f.Content
	}
	changes := map[string]string{}
	for _, f := range o.Files {
		if f.After.Missing || !deskAllowed(i, f.Path) {
			return nil, ErrDeskBlocked
		}
		actual, err := s.node.Read(ctx, i, f.Path)
		if err != nil || actual.SHA256 != f.After.SHA256 {
			return nil, gitops.ErrInputChanged
		}
		key := repoConfig(env, i.Name, f.Path)
		value := f.After.Text
		if f.After.Jar != nil {
			key = repoJar(env, i.Name, f.Path)
			body, _ := json.MarshalIndent(f.After.Jar, "", "  ")
			value = string(body) + "\n"
		} else if pluginconfig.ValidPath(f.Path) {
			if current, exists := rows[key]; exists && !singlePluginFile(f.Path, current, env+"/"+i.Name) {
				return nil, gitops.ErrMergeConflict
			}
			value, err = pluginBody(f.Path, value, env, i.Name)
			if err != nil {
				return nil, err
			}
		}
		changes[key] = value
	}
	return s.ws.WriteDraftSet(ctx, ws.ID, actor, revision, changes)
}

// A newly imported idle instance has no previous Java generation. A standalone
// start uses the stopped binding and Worker preflight, never a synthetic exit
// receipt. Every operation that writes files still requires safe lifecycle proof.
func (s *ReleaseDesk) inspectPlan(ctx context.Context, i *model.Instance, p deskPlan) (string, error) {
	n, native := s.node.(*deskWorker)
	if !p.StandaloneStart || !native {
		return s.node.Inspect(ctx, i)
	}
	if len(p.Files) > 0 || p.Live || !canColdStart(i) {
		return "", ErrDeskBlocked
	}
	now, _, e := n.bound(i)
	if e != nil || deskBinding(now) != p.Binding || now.PID != 0 || now.RuntimeDriftPID != 0 {
		return "", ErrDeskBlocked
	}
	if e := n.inst.preflightStartContext(ctx, now); e != nil {
		return "", e
	}
	return "stopped:" + p.Binding, nil
}

func canColdStart(i *model.Instance) bool {
	return i != nil && i.PID == 0 && i.RuntimeDriftPID == 0 && (i.Status == model.InstanceStatusStopped || i.Status == model.InstanceStatusCrashed)
}

// SetAdminReview 由控制面注入实时身份与目标检查，未装配时坚持独立复核。
func (s *ReleaseDesk) SetAdminReview(check func(uint, []uint) bool) { s.adminReview = check }
func (s *ReleaseDesk) maySelfReview(actor uint, ids ...uint) bool {
	if s.adminReview == nil || s.allowed == nil || actor == 0 || len(ids) == 0 || !s.adminReview(actor, ids) {
		return false
	}
	for _, id := range ids {
		if !s.allowed(actor, id, false) || !s.allowed(actor, id, true) {
			return false
		}
	}
	return true
}
