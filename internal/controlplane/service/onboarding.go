package service

import (
	"context"
	"encoding/json"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
)

type GuideProgress struct {
	Platform    string `json:"platform,omitempty"`
	InstanceID  uint   `json:"instanceId"`
	NodeID      uint   `json:"nodeId"`
	Environment string `json:"environment"`
	SnapshotID  uint   `json:"snapshotId,omitempty"`
	Source      string `json:"source,omitempty"`
	Other       int    `json:"other"`
	Managed     int    `json:"managed"`
	Checked     int    `json:"checked"`
	Configured  bool   `json:"configured"`
	InScope     bool   `json:"inScope"`
	Published   uint   `json:"published,omitempty"`
	Reverted    uint   `json:"reverted,omitempty"`
}

func (s *ReleaseDesk) Progress(ctx context.Context, actor, id uint) (GuideProgress, error) {
	var out GuideProgress
	if id == 0 || s.allowed == nil || !s.allowed(actor, id, false) {
		return out, gitops.ErrForbidden
	}
	db := s.db.WithContext(ctx)
	var i model.Instance
	if err := db.First(&i, id).Error; err != nil {
		return out, gitops.ErrNotFound
	}
	env := deskEnvironment(&i)
	out = GuideProgress{InstanceID: id, NodeID: i.NodeID, Environment: env, Configured: env != "" && i.ImportState == "" && i.WorkDir != "" && i.ProcessType == model.ProcessTypeDaemon && (i.Type == model.InstanceTypeMinecraftJava || isBedrock(&i) && env == "test") && i.ServerPort > 0 && (i.Role == model.InstanceRoleBackend || i.Role == model.InstanceRoleProxy && (slices.Contains(model.ParseTags(i.Tags), "platform:velocity") || validProxyKind(i.ImportedProxyKind))), InScope: env != "" && s.plane.permits(env)}
	if spec, err := parseLaunchSpec(i.LaunchSpec); err == nil && spec != nil {
		out.Platform = spec.CoreKind
	}
	if !out.InScope {
		return out, nil
	}
	if err := db.Model(&model.InstanceSnapshot{}).Where("instance_id=? AND state=?", id, model.SnapshotStateCompleted).Order("id DESC").Limit(1).Select("id").Scan(&out.SnapshotID).Error; err != nil {
		return out, err
	}
	if source, err := s.source.Source(ctx); err == nil && source != nil && source.Enabled && source.State == "ready" {
		out.Source = source.Commit
		var rows []model.GitOpsManagedFile
		if err := db.Where("instance_id=? AND environment=? AND source_id=? AND binding_revision=? AND source_commit=? AND source_tree=?", id, env, source.ID, source.Revision, source.Commit, source.Tree).Find(&rows).Error; err != nil {
			return out, err
		}
		out.Managed = len(rows)
		var all int64
		if err := db.Model(&model.GitOpsManagedFile{}).Where("instance_id=? AND environment=?", id, env).Count(&all).Error; err != nil {
			return out, err
		}
		out.Other = max(0, int(all)-out.Managed)
		var drift []model.GitOpsDrift
		if err := db.Where("instance_id=? AND environment=? AND owner_id=0 AND source_revision=? AND source_type=? AND state IN ?", id, env, source.Commit, "managed_git", []string{"checked", "equivalent"}).Find(&drift).Error; err != nil {
			return out, err
		}
		now := time.Now()
		for _, m := range rows {
			for _, d := range drift {
				if d.SampledAt == nil || d.SampledAt.Before(now.Add(-15*time.Minute)) || d.SampledAt.After(now.Add(time.Minute)) {
					continue
				}
				if d.Path == m.Path && d.ExpectedHash == m.ExpectedHash && validSum(m.ExpectedHash) && (d.State == "checked" && d.ExpectedHash == d.ActualHash || d.State == "equivalent" && d.Reason == "semantic_match" && validSum(d.ExpectedSemanticHash) && d.ExpectedSemanticHash == d.ActualSemanticHash) {
					out.Checked++
					break
				}
			}
		}
	}
	q := func(kind string) *gorm.DB {
		return db.Model(&model.ReleaseOperation{}).Where("instance_id=? AND owner_id=? AND environment=? AND state=? AND kind=?", id, actor, env, "verified", kind).Order("id DESC").Limit(1)
	}
	kind := "test"
	if env == "prod" || env == "staging" {
		kind = "promote"
	}
	if err := q(kind).Select("id").Scan(&out.Published).Error; err != nil {
		return out, err
	}
	if out.Published != 0 {
		if err := q("rollback").Where("parent_id=?", out.Published).Select("id").Scan(&out.Reverted).Error; err != nil {
			return out, err
		}
	}
	return out, nil
}

// The declaration carries a binding digest, not the host's directory.
type GuideSeed struct {
	WorkspaceID uint     `json:"workspaceId"`
	Revision    uint64   `json:"revision"`
	NodeID      uint     `json:"nodeId"`
	Paths       []string `json:"paths"`
	Jars        []string `json:"jars"`
	Digest      string   `json:"digest"`
}
type GuideDraft struct {
	Paths    []string `json:"paths"`
	Digest   string   `json:"digest"`
	Revision uint64   `json:"revision"`
}

var privateGuideText = regexp.MustCompile(`(?i)(?:^|[\s:=,\["'])(?:[/\\]|[a-z]:[/\\])|(?:[[:alpha:]]:[/\\]|/(?:home|users|var|srv|opt|root|etc|private|mnt)/|https?://|(?:[0-9]{1,3}\.){3}[0-9]{1,3}|[[:alnum:]._-]+@[[:alnum:]-]+\.)`)

func (s *ReleaseDesk) GuideDraft(ctx context.Context, actor, id uint, in GuideSeed) (GuideDraft, error) {
	var out GuideDraft
	i, env, e := s.target(actor, id, false)
	if e != nil || i.NodeID != in.NodeID || len(in.Paths) == 0 || len(in.Paths) > 64 || len(in.Jars) > 16 {
		return out, ErrDeskBlocked
	}
	g, e := s.Progress(ctx, actor, id)
	if e != nil || !g.Configured || g.Source == "" || g.SnapshotID == 0 {
		return out, ErrDeskBlocked
	}
	w, e := s.ws.GetWorkspace(ctx, in.WorkspaceID, actor)
	if e != nil || w.Revision != in.Revision || w.State != "ready" || w.HeadCommit != g.Source {
		return out, gitops.ErrRevisionConflict
	}
	rows, e := s.ws.Files(ctx, w.ID, actor, "")
	if e != nil {
		return out, e
	}
	prefix := "environments/" + env + "/instances/" + i.Name + "/"
	for _, f := range rows {
		if strings.HasPrefix(f.Path, prefix) || strings.HasPrefix(f.Path, "release-artifacts/"+env+"/"+i.Name+"/") {
			return out, gitops.ErrMergeConflict
		}
	}
	typ := "minecraft-paper"
	if i.Role == model.InstanceRoleProxy && i.ImportedProxyKind != "" && i.ImportedProxyKind != "velocity" {
		return out, ErrDeskBlocked
	}
	for _, tag := range model.ParseTags(i.Tags) {
		if strings.HasPrefix(tag, "platform:") && i.Role == model.InstanceRoleBackend {
			typ = "minecraft-" + strings.TrimPrefix(tag, "platform:")
		}
	}
	if i.Role == model.InstanceRoleProxy {
		typ = "proxy-velocity"
	} else if slices.Contains(model.ParseTags(i.Tags), "platform:folia") {
		typ = "minecraft-folia"
	}
	paths := []string{"server.properties", "config/**"}
	if i.Role == model.InstanceRoleProxy {
		paths = []string{"velocity.toml"}
	}
	decl := map[string]any{"apiVersion": "jianmanager.io/v1alpha1", "kind": "MinecraftInstance", "metadata": map[string]string{"id": i.Name, "environment": env, "namespace": env, "role": string(i.Role)}, "spec": map[string]any{"type": typ, "serverPort": i.ServerPort, "runtimeBinding": gitops.InstanceBindingDigest(i.UUID, i.NodeID, i.WorkDir), "beacon": map[string]string{"namespace": env, "serverId": i.Name}, "sync": map[string]any{"filesRoot": "files", "allowedPaths": paths}}}
	yamlBody, e := yaml.Marshal(decl)
	if e != nil {
		return out, ErrDeskBlocked
	}
	files := map[string]string{prefix + "instance.yaml": string(yamlBody)}
	count := 0
	for _, name := range in.Paths {
		if !deskAllowed(i, name) || !gitopsconfig.SamplePath(name) {
			return out, gitops.ErrInvalidPath
		}
		r, e := s.node.Read(ctx, i, name)
		if e != nil || r.Missing || r.Jar != nil || deskConfig(name, r.Text) != nil || privateGuideText.MatchString(r.Text) || r.SHA256 != gitops.ManifestDigest([]byte(r.Text)) {
			return out, gitops.ErrInvalidReference
		}
		count += len(r.Text)
		if count > gitopsconfig.MaxBytes {
			return out, gitops.ErrPayloadTooLarge
		}
		files[prefix+"files/"+name] = r.Text
	}
	for _, name := range in.Jars {
		if !deskAllowed(i, name) || !strings.HasSuffix(name, ".jar") {
			return out, gitops.ErrInvalidPath
		}
		_, jar, e := s.guidePlugin(ctx, i, name)
		if e != nil {
			return out, e
		}
		ref, _ := json.MarshalIndent(jar, "", "  ")
		files[repoJar(env, i.Name, name)] = string(ref) + "\n"
	}
	if len(files) != 1+len(in.Paths)+len(in.Jars) {
		return out, gitops.ErrInvalidRequest
	}
	for key := range files {
		if !gitops.ValidRemotePath(key) || gitops.ValidateRemoteText(files[key]) != nil {
			return out, gitops.ErrInvalidReference
		}
		out.Paths = append(out.Paths, key)
	}
	slices.Sort(out.Paths)
	out.Digest = deskDigest([]any{w.ID, w.Revision, actor, deskBinding(i), g.Source, files})
	out.Revision = w.Revision
	if in.Digest == "" {
		return out, nil
	}
	if out.Digest != in.Digest {
		return GuideDraft{}, gitops.ErrInputChanged
	}
	fresh, scope, e := s.target(actor, id, false)
	if e != nil || scope != env || deskBinding(fresh) != deskBinding(i) {
		return GuideDraft{}, gitops.ErrInputChanged
	}
	for _, p := range in.Jars {
		var jar DeskJar
		if json.Unmarshal([]byte(files[repoJar(env, i.Name, p)]), &jar) != nil {
			return GuideDraft{}, ErrInvalidPluginAsset
		}
		data, live, e := s.guidePlugin(ctx, i, p)
		if e != nil || live != jar {
			return GuideDraft{}, gitops.ErrInputChanged
		}
		if e = s.ingestJar(ctx, actor, p, data, jar); e != nil {
			return GuideDraft{}, e
		}
	}
	updated, e := s.ws.WriteDraftSet(ctx, w.ID, actor, in.Revision, files)
	if e == nil {
		out.Revision = updated.Revision
	}
	return out, e
}

// GuideInventory returns relative names only. Reading the actual text for a
// baseline is a separate, explicit operation. Never return rejected filenames.
type GuideInventory struct {
	Paths   []string `json:"paths"`
	Jars    []string `json:"jars"`
	Omitted int      `json:"omitted"`
}

func (s *ReleaseDesk) Inventory(ctx context.Context, actor, id uint) (GuideInventory, error) {
	var out GuideInventory
	i, _, err := s.target(actor, id, false)
	if err != nil {
		return out, err
	}
	if s.files == nil {
		return out, ErrDeskBlocked
	}
	root := gitopsconfig.Properties
	if i.Role == model.InstanceRoleProxy {
		root = gitopsconfig.Velocity
	}
	if info, e := s.files.CheckPathAccess(id, root); e == nil && info.Exists && info.Readable && !info.IsDir {
		out.Paths = append(out.Paths, root)
	}
	dirs := []string{"plugins"}
	if i.Role == model.InstanceRoleBackend {
		dirs = append(dirs, "config")
	}
	for j := 0; j < len(dirs) && j < 32; j++ {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		dir := dirs[j]
		rows, err := s.files.ListFiles(id, dir)
		if err != nil {
			out.Omitted++
			continue
		}
		for _, f := range rows {
			name := dir + "/" + f.Name
			if strings.Contains(f.Name, "/") || !deskPath(name) || privateGuideText.MatchString(name) {
				out.Omitted++
				continue
			}
			if f.IsDir && dir != "plugins" && len(dirs) < 32 && gitopsconfig.SamplePath(name+"/file.yml") {
				dirs = append(dirs, name)
				continue
			}
			if f.IsDir || !deskAllowed(i, name) {
				out.Omitted++
				continue
			}
			if strings.HasSuffix(name, ".jar") && f.Size > 0 && f.Size <= MaxPluginUploadBytes {
				out.Jars = append(out.Jars, name)
			} else if gitopsconfig.SamplePath(name) && f.Size <= gitopsconfig.MaxFileBytes {
				out.Paths = append(out.Paths, name)
			} else {
				out.Omitted++
			}
		}
	}
	slices.Sort(out.Jars)
	slices.Sort(out.Paths)
	return out, nil
}
func (s *ReleaseDesk) guidePlugin(ctx context.Context, i *model.Instance, name string) ([]byte, DeskJar, error) {
	var empty DeskJar
	if s.files == nil || !deskAllowed(i, name) || !strings.HasSuffix(name, ".jar") {
		return nil, empty, ErrInvalidPluginAsset
	}
	sum, err := s.files.HashFile(i.ID, name)
	if err != nil || !validSum(sum) {
		return nil, empty, ErrInvalidPluginAsset
	}
	stream, err := s.files.DownloadFile(ctx, i.ID, name)
	if err != nil {
		return nil, empty, ErrDeskBlocked
	}
	var bytes []byte
	for {
		chunk, e := stream.Recv()
		if e == io.EOF {
			break
		}
		if e != nil || chunk == nil || len(chunk.Content) > MaxPluginUploadBytes-len(bytes) || chunk.TotalSize > MaxPluginUploadBytes {
			return nil, empty, ErrInvalidPluginAsset
		}
		bytes = append(bytes, chunk.Content...)
	}
	jar, e := identifyDeskJar(bytes)
	if e != nil || jar.SHA256 != sum {
		return nil, empty, ErrInvalidPluginAsset
	}
	return bytes, jar, nil
}

type GuideBinding struct {
	NodeID      uint   `json:"nodeId"`
	Name        string `json:"name"`
	Environment string `json:"environment"`
	Platform    string `json:"platform"`
}

// Bind an idle import or complete matching legacy labels. Keep unrelated labels and use a
// compare-and-swap so an operator cannot overwrite another panel action.
func (s *ReleaseDesk) BindGuide(ctx context.Context, actor, id uint, b GuideBinding) (GuideProgress, error) {
	var i model.Instance
	db := s.db.WithContext(ctx)
	if s.plane == nil || !s.plane.permits(b.Environment) || !s.allowed(actor, id, false) || id == 0 || b.NodeID == 0 || db.First(&i, id).Error != nil || i.NodeID != b.NodeID || i.Name != b.Name || !deskName.MatchString(i.Name) || i.Status != model.InstanceStatusStopped || i.ImportState != "" || i.RuntimeDriftPID != 0 || i.ProcessType != model.ProcessTypeDaemon || i.Type != model.InstanceTypeMinecraftJava && !(isBedrock(&i) && b.Platform == "bedrock" && b.Environment == "test") || i.WorkDir == "" || i.ServerPort <= 0 || !s.plane.accepts(&i) {
		return GuideProgress{}, ErrDeskBlocked
	}
	if spec, e := parseLaunchSpec(i.LaunchSpec); e != nil || spec != nil && spec.CoreKind != "" && spec.CoreKind != "unknown" && spec.CoreKind != b.Platform {
		return GuideProgress{}, ErrDeskBlocked
	}
	if !(isBedrock(&i) && b.Environment == "test" && b.Platform == "bedrock" || i.Role == model.InstanceRoleBackend && slices.Contains([]string{"paper", "folia", "spigot", "purpur", "vanilla", "fabric", "quilt", "forge", "neoforge"}, b.Platform) || i.Role == model.InstanceRoleProxy && validProxyKind(b.Platform) && (i.ImportedProxyKind == "" || i.ImportedProxyKind == b.Platform)) {
		return GuideProgress{}, ErrDeskBlocked
	}
	tags := model.ParseTags(i.Tags)
	if len(tags) == 0 && i.Tags != "" && i.Tags != "[]" && i.Tags != "null" {
		return GuideProgress{}, ErrDeskBlocked
	}
	// 旧实例可补齐缺失的维度，不允许覆盖既有路由或重复接管。
	for _, t := range tags {
		key, val, _ := strings.Cut(t, ":")
		switch strings.ToLower(strings.TrimSpace(key)) {
		case "namespace", "environment", "env":
			if val != b.Environment {
				return GuideProgress{}, ErrDeskBlocked
			}
		case "platform":
			if t != "platform:"+b.Platform {
				return GuideProgress{}, ErrDeskBlocked
			}
		}
	}
	if deskEnvironment(&i) != "" && slices.Contains(tags, "platform:"+b.Platform) {
		return GuideProgress{}, ErrDeskBlocked
	}
	raw, _ := json.Marshal(model.NormalizeTags(append(tags, "namespace:"+b.Environment, "environment:"+b.Environment, "env:"+b.Environment, "platform:"+b.Platform)))
	proposal := i
	proposal.Tags = string(raw)
	if deskEnvironment(&proposal) != b.Environment || !s.plane.accepts(&proposal) {
		return GuideProgress{}, ErrDeskBlocked
	}
	res := db.Model(&model.Instance{}).Where("id=? AND node_id=? AND name=? AND status=? AND lifecycle_revision=? AND COALESCE(tags,'')=? AND updated_at=?", id, i.NodeID, i.Name, i.Status, i.LifecycleRevision, i.Tags, i.UpdatedAt).Update("tags", proposal.Tags)
	if res.Error != nil || res.RowsAffected != 1 {
		return GuideProgress{}, gitops.ErrInputChanged
	}
	return s.Progress(ctx, actor, id)
}

func isBedrock(i *model.Instance) bool {
	if i == nil || i.Type != model.InstanceTypeGeneric || i.Kind != model.InstanceKindBinary || i.StartCommand != "./bedrock_server" || !(i.WorkDirInPlace || strings.HasPrefix(i.WorkDir, "var/servers/")) || i.Role != model.InstanceRoleBackend || !strings.HasPrefix(i.Name, "test-") {
		return false
	}
	spec, e := parseLaunchSpec(i.LaunchSpec)
	if e != nil || spec == nil || spec.CoreKind != "bedrock" {
		return false
	}
	cmd, e := deriveStartCommand(spec)
	return e == nil && cmd == i.StartCommand
}
