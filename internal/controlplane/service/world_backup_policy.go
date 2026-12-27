package service

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/platform/worldbackup"
)

var (
	ErrInvalidWorldPolicy       = errors.New("世界备份策略或存储渠道无效")
	ErrWorldPolicyChanged       = errors.New("世界备份策略已变更")
	ErrRetentionConfirmRequired = errors.New("启用或收紧保留策略需要确认")
	worldPasswordName           = regexp.MustCompile(`^JM_WORLD_BACKUP_[A-Z0-9_]+$`)
)

// WorldBackupPolicyInput 仅接受渠道和密码引用，不能从请求指定地址、明文、仓库或快照标识。
type WorldBackupPolicyInput struct {
	Revision         int      `json:"revision"`
	Enabled          bool     `json:"enabled"`
	StorageID        uint     `json:"storageId"`
	WorldDirs        []string `json:"worldDirs"`
	PluginDirs       []string `json:"pluginDirs"`
	PasswordEnv      string   `json:"passwordEnv"`
	IntervalMinutes  int      `json:"intervalMinutes"`
	KeepLast         int      `json:"keepLast"`
	ConfirmRetention bool     `json:"confirmRetention"`
}

func validWorldPolicy(p *model.WorldBackupPolicy) bool {
	return p.Revision > 0 && p.StorageID > 0 && p.IntervalMinutes >= 15 && p.IntervalMinutes <= 43200 &&
		p.KeepLast >= 0 && p.KeepLast <= 1000 && len(p.PasswordEnv) <= 255 && worldPasswordName.MatchString(p.PasswordEnv) &&
		worldbackup.ValidateDirs(p.WorldDirs, p.PluginDirs) == nil
}

func nextWorldRun(p *model.WorldBackupPolicy, now time.Time) *time.Time {
	if !p.Enabled {
		return nil
	}
	due := now.UTC().Add(time.Duration(p.IntervalMinutes) * time.Minute)
	return &due
}

// worldStorageHost 仅比较登记地址，不解析域名或探测网络。标准端口与省略端口归到同一落点。
func worldStorageHost(endpoint string) string {
	endpoint = strings.TrimSpace(endpoint)
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return host + ":" + port
	}
	return host
}

// worldStorage 核验备份与任一制品渠道的前缀均不交叠。保存和派发均调用，避免后改渠道绕过检查。
func (r worldBackupStore) worldStorage(p *model.WorldBackupPolicy, instanceUUID string) (*model.BackupStorage, string, error) {
	st, err := NewBackupStorageService(r.db).GetByID(p.StorageID)
	if errors.Is(err, ErrStorageNotFound) {
		return nil, "", ErrInvalidWorldPolicy
	}
	if err != nil {
		return nil, "", err
	}
	host := worldStorageHost(st.Endpoint)
	prefix := strings.Trim(st.Prefix, "/")
	if st.Type != model.BackupStorageS3 || host == "" || st.Bucket == "" || strings.ContainsAny(st.Bucket, "/\\?#@") ||
		(prefix != "" && (path.Clean(prefix) != prefix || prefix == "." || prefix == ".." || strings.HasPrefix(prefix, "../") || strings.ContainsAny(prefix, "\\?#"))) ||
		validateCredentialRefs(st) != nil || st.AccessKeyEnv == "" || st.SecretKeyEnv == "" ||
		strings.TrimSpace(st.AccessKeyEnv) == "${"+p.PasswordEnv+"}" || strings.TrimSpace(st.SecretKeyEnv) == "${"+p.PasswordEnv+"}" {
		return nil, "", ErrInvalidWorldPolicy
	}
	var channels []model.ArtifactStorageChannel
	if err := r.db.Select("endpoint", "bucket", "prefix").Where("type = ?", model.ArtifactStorageS3).Find(&channels).Error; err != nil {
		return nil, "", err
	}
	for _, c := range channels {
		if worldStorageHost(c.Endpoint) != host || !strings.EqualFold(c.Bucket, st.Bucket) {
			continue
		}
		other := strings.Trim(path.Clean("/"+c.Prefix), "/")
		if prefix == "" || other == "" || strings.HasPrefix(prefix+"/", other+"/") || strings.HasPrefix(other+"/", prefix+"/") {
			return nil, "", ErrInvalidWorldPolicy
		}
	}
	location := host + "/" + path.Join(st.Bucket, prefix, worldbackup.RepositoryDir, instanceUUID)
	return st, location, nil
}

// GetPolicy 在授权范围内区分实例不存在与策略尚未配置。
func (s *WorldBackupService) GetPolicy(instanceID uint) (*model.WorldBackupPolicy, error) {
	if _, err := s.store.instance(instanceID); err != nil {
		return nil, err
	}
	return s.store.policy(instanceID)
}

// PutPolicy 用客户端看到的修订作比较并交换。收紧数量或切换清理目标时均要求再次确认。
func (s *WorldBackupService) PutPolicy(instanceID uint, in WorldBackupPolicyInput, actor uint) (*model.WorldBackupPolicy, error) {
	if in.PluginDirs == nil {
		in.PluginDirs = []string{}
	}
	p := &model.WorldBackupPolicy{InstanceID: instanceID, Revision: in.Revision + 1, Enabled: in.Enabled, StorageID: in.StorageID, WorldDirs: in.WorldDirs, PluginDirs: in.PluginDirs, PasswordEnv: in.PasswordEnv, IntervalMinutes: in.IntervalMinutes, KeepLast: in.KeepLast}
	if !validWorldPolicy(p) {
		return nil, ErrInvalidWorldPolicy
	}
	err := s.store.db.Transaction(func(tx *gorm.DB) error {
		r := worldBackupStore{db: tx}
		inst, err := r.instance(instanceID)
		if err != nil {
			return err
		}
		old, err := r.policy(instanceID)
		if err != nil {
			return err
		}
		if old == nil && in.Revision != 0 || old != nil && old.Revision != in.Revision {
			return ErrWorldPolicyChanged
		}
		_, p.Location, err = r.worldStorage(p, inst.UUID)
		if err != nil {
			return err
		}
		if p.KeepLast > 0 && !in.ConfirmRetention && (old == nil || old.KeepLast == 0 || p.KeepLast < old.KeepLast || old.StorageID != p.StorageID || old.Location != p.Location) {
			return ErrRetentionConfirmRequired
		}
		p.NextRunAt = nextWorldRun(p, time.Now())
		var result *gorm.DB
		if old == nil {
			result = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(p)
		} else {
			p.LastSuccessAt = old.LastSuccessAt
			result = tx.Model(&model.WorldBackupPolicy{}).Where("instance_id = ? AND revision = ?", instanceID, in.Revision).Select("*").Omit("instance_id", "last_success_at").Updates(p)
		}
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWorldPolicyChanged
		}
		return NewAuditService(tx).Record(actor, "world_backup.policy", "instance", fmt.Sprint(instanceID), fmt.Sprintf(`{"revision":%d,"storageId":%d,"enabled":%t,"keepLast":%d,"confirmed":%t}`, p.Revision, p.StorageID, p.Enabled, p.KeepLast, in.ConfirmRetention), "")
	})
	if err != nil {
		return nil, err
	}
	return p, nil
}
