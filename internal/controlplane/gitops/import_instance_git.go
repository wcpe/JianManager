package gitops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/gitopsconfig"
)

// 只从当前 JM 实例计算目录，调用者不能指定路径、实例名或字段白名单。
type instanceImportBinding struct {
	ID, NodeID                uint
	Name, UUID, Tags, WorkDir string
	Role                      model.InstanceRole
	Type                      model.InstanceType
	ServerPort                int
}

func instanceBinding(db *gorm.DB, id uint, lock bool) (instanceImportBinding, error) {
	var row instanceImportBinding
	q := db.Model(&model.Instance{})
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := q.Where("id = ?", id).Take(&row).Error
	return row, err
}

func (b instanceImportBinding) root(env string) string {
	return "environments/" + env + "/instances/" + b.Name + "/"
}

func (b instanceImportBinding) matchesEnvironment(env string) bool {
	tags := model.ParseTags(b.Tags)
	for _, prefix := range []string{"environment:", "namespace:"} {
		if !slices.Contains(tags, prefix+env) {
			return false
		}
		for _, tag := range tags {
			if strings.HasPrefix(tag, prefix) && tag != prefix+env {
				return false
			}
		}
	}
	return b.Type == model.InstanceTypeMinecraftJava && importSegment(b.Name) && b.WorkDir != "" && b.ServerPort > 0 &&
		(b.Role == model.InstanceRoleBackend || (b.Role == model.InstanceRoleProxy && slices.Contains(tags, "platform:velocity")))
}

func InstanceBindingDigest(uuid string, node uint, workDir string) string {
	return ManifestDigest([]byte(fmt.Sprintf("jm-binding-v1\x00%s\x00%d\x00%s", uuid, node, workDir)))
}

func (b instanceImportBinding) validate(env, text string) error {
	var d struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Metadata   struct{ ID, Environment, Namespace, Role string }
		Spec       struct {
			ServerPort     int    `yaml:"serverPort"`
			RuntimeBinding string `yaml:"runtimeBinding"`
			RuntimePath    string `yaml:"runtimePath"`
			Beacon         struct {
				Namespace string
				ServerID  string `yaml:"serverId"`
			}
			Sync struct {
				FilesRoot    string   `yaml:"filesRoot"`
				AllowedPaths []string `yaml:"allowedPaths"`
			}
		}
	}
	dec := yaml.NewDecoder(strings.NewReader(text))
	if dec.Decode(&d) != nil || dec.Decode(new(any)) != io.EOF || d.APIVersion != "jianmanager.io/v1alpha1" || d.Kind != "MinecraftInstance" ||
		d.Metadata.ID != b.Name || d.Metadata.Role != string(b.Role) || d.Metadata.Namespace != env || d.Metadata.Environment != env ||
		d.Spec.Beacon.Namespace != env || strings.TrimSpace(d.Spec.Beacon.ServerID) == "" || !((d.Spec.RuntimeBinding == "" && d.Spec.RuntimePath == b.WorkDir && b.WorkDir != "") || (d.Spec.RuntimePath == "" && b.UUID != "" && b.NodeID != 0 && d.Spec.RuntimeBinding == InstanceBindingDigest(b.UUID, b.NodeID, b.WorkDir))) ||
		d.Spec.ServerPort != b.ServerPort || d.Spec.Sync.FilesRoot != "files" {
		return ErrSourceChanged
	}
	paths := []string{gitopsconfig.Properties, gitopsconfig.Directory + "/**"}
	if b.Role == model.InstanceRoleProxy {
		paths = []string{gitopsconfig.Velocity}
	}
	if !slices.Equal(d.Spec.Sync.AllowedPaths, paths) {
		return ErrAllowlistViolation
	}
	return nil
}

func (s *ImportDriftService) readInstanceGit(ctx context.Context, p *importPlan) error {
	b, err := instanceBinding(s.db.WithContext(ctx), p.batch.InstanceID, false)
	if err != nil {
		return importDBError(err)
	}
	if !b.matchesEnvironment(p.batch.Environment) {
		return ErrTargetUnsupported
	}
	p.instance = &b
	root := b.root(p.batch.Environment)
	declaration := root + "instance.yaml"
	prefix := root + "files/"
	accept := func(name string) bool {
		if name == declaration {
			return true
		}
		path, ok := strings.CutPrefix(name, prefix)
		if !ok || !gitopsconfig.SamplePath(path) || IsTopologyPath(path) {
			return false
		}
		return (b.Role == model.InstanceRoleProxy) == (path == gitopsconfig.Velocity)
	}
	files, err := s.gitReader.ReadImportFiles(ctx, p.source, accept)
	if errors.Is(err, ErrInvalidReference) {
		return ErrSensitivePath
	}
	if err != nil {
		return err
	}
	if err = b.validate(p.batch.Environment, files[declaration]); err != nil {
		return err
	}
	for name, text := range files {
		if !accept(name) {
			return ErrInvalidPath
		}
		if name == declaration {
			continue
		}
		if err = p.add(strings.TrimPrefix(name, prefix), ImportSourceInstanceGit, text, nil); err != nil {
			return err
		}
	}
	if len(p.paths) == 0 {
		return ErrSourceChanged
	}
	return nil
}

// instanceConfigOwners 将具名实例的 files/ 限定在对应目标。旧版平铺配置与拓扑声明仍走原有路径。
func (s *ManifestService) instanceConfigOwners(ctx context.Context, in ManifestCreateRequest, files map[string]string) (map[string]uint, error) {
	base := "environments/" + in.Environment + "/instances/"
	owners := make(map[string]uint)
	index := make(map[string]instanceImportBinding)
	for path := range files {
		rel, ok := strings.CutPrefix(path, base)
		if !ok {
			continue
		}
		name, target, ok := strings.Cut(rel, "/")
		target, nested := strings.CutPrefix(target, "files/")
		if !ok || !nested {
			continue
		}
		if !importSegment(name) || !gitopsconfig.SamplePath(target) || IsTopologyPath(target) {
			return nil, ErrInvalidPath
		}
		if len(index) == 0 {
			var selected []instanceImportBinding
			if err := s.db.WithContext(ctx).Model(&model.Instance{}).Where("id IN ?", in.TargetIDs).Find(&selected).Error; err != nil {
				return nil, err
			}
			if len(selected) != len(in.TargetIDs) {
				return nil, ErrTargetUnsupported
			}
			for _, b := range selected {
				if _, found := index[b.Name]; found {
					return nil, ErrTargetUnsupported
				}
				index[b.Name] = b
			}
		}
		// 零值表示文件属于本次发布以外的实例，不应回退为环境级配置。
		b, chosen := index[name]
		if chosen {
			if !b.matchesEnvironment(in.Environment) || (b.Role == model.InstanceRoleProxy) != (target == gitopsconfig.Velocity) {
				return nil, ErrTargetUnsupported
			}
			if err := b.validate(in.Environment, files[b.root(in.Environment)+"instance.yaml"]); err != nil {
				return nil, err
			}
		}
		owners[path] = b.ID
	}
	return owners, nil
}

// MatchesInstanceEnvironment 复用导入规则，要求两个环境标签一致且实例角色受支持。
func MatchesInstanceEnvironment(inst model.Instance, env string) bool {
	return (instanceImportBinding{Name: inst.Name, Tags: inst.Tags, Type: inst.Type, Role: inst.Role, WorkDir: inst.WorkDir, ServerPort: inst.ServerPort}).matchesEnvironment(env)
}
