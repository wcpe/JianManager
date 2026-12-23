package model

import (
	"time"

	"gorm.io/gorm"
)

// ClientChannel 客户端分发频道：每服/每整合包一个，作为 manifest/制品端点的对外标识与路由键。
// ChannelID 为运营者指定的 slug（URL 段），CurrentVersion 为 latest 版本指针占位（编排）。
type ClientChannel struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// ChannelID 频道 slug：对外标识与端点路径段，全局唯一。约束 `^[a-z0-9][a-z0-9-]{1,63}$`。
	ChannelID string `gorm:"column:channel_id;type:varchar(64);uniqueIndex;not null" json:"channelId"`
	// Name 展示名。
	Name string `gorm:"type:varchar(128);not null" json:"name"`
	// Description 描述，可空。
	Description string `gorm:"type:varchar(512)" json:"description"`
	// InstanceID MCP 密钥安全面使用的受控实例绑定；0 表示未绑定，metadata/reveal 将失败关闭。
	InstanceID uint `gorm:"column:instance_id;index" json:"instanceId,omitempty"`
	// CurrentVersion 当前 latest 版本指针占位；0=未发布。此处仅建字段，编排另见。
	CurrentVersion int `gorm:"default:0;not null" json:"currentVersion"`
	// Deprecated: PinnedCoreVersion 原为频道 pin 的 updater-core 版本号（初版，已随反转废弃，改写）。
	// updater-core 现由 CP 内嵌默认版本自动驱动 manifest agent.core，运营不再 pin/管理。保留此列（加性、默认 0）
	// 仅为兼容存量库、避免无谓迁移；不再被任何运营端点写入、不参与 manifest 生成。
	PinnedCoreVersion int `gorm:"default:0;not null" json:"-"`
	// SelectedCoreSHA256 频道选定的 updater-core 归档制品 sha256（见 updater-arch-simplification spec §D）。
	// 指向 type=client-updater-core 的 Asset.SHA256；空=未选定（coreEndpoint 回退最新归档版本）。
	// 运营经 PUT /client-channels/:id/updater-core/selected 切换，客户端下次启动查 coreEndpoint 即用选定版本。
	SelectedCoreSHA256 string `gorm:"column:selected_core_sha256;type:char(64)" json:"-"`
	// SelectedCoreVersion 是频道级 core 分发版本号，每次切换选定 SHA 时递增。
	// 楔子只按 version 递增决定是否下载，所以选回旧 SHA 回滚时不能返回旧 Asset.Version。
	SelectedCoreVersion  int            `gorm:"column:selected_core_version;default:0;not null" json:"-"`
	ProtectionMode       string         `gorm:"column:protection_mode;type:varchar(32);default:normal;not null" json:"protectionMode"`
	ProtectionPolicyJSON string         `gorm:"column:protection_policy_json;type:text" json:"-"`
	ProtectionUpdatedAt  *time.Time     `gorm:"column:protection_updated_at" json:"protectionUpdatedAt"`
	CreatedAt            time.Time      `json:"createdAt"`
	UpdatedAt            time.Time      `json:"updatedAt"`
	DeletedAt            gorm.DeletedAt `gorm:"index" json:"-"`
}

// ClientPullKey 频道拉取密钥：玩家侧 updater 拉 manifest/制品时经请求头携带。
// 半公开凭据（随整包分发会泄露）——仅作鉴权路由 + 吊销，不作内容可信依据（内容可信靠 manifest 签名）。
// 鉴权只用 KeyHash（SHA-256）比对；另存 AES-256-GCM 可逆加密副本 KeyEnc供管理员查看明文。
// （拉取密钥可逆加密 + 管理员可查看，修订决策①的「只存哈希」）。
type ClientPullKey struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// ChannelID 所属频道 slug（随频道删除级联清理）。
	ChannelID string `gorm:"column:channel_id;type:varchar(64);index;not null" json:"channelId"`
	// Name 密钥名（识别用途，如「正式包」「灰度」）。
	Name string `gorm:"type:varchar(128);not null" json:"name"`
	// KeyHash 拉取密钥明文的 SHA-256 十六进制小写。**鉴权依据**，库内不存明文。
	KeyHash string `gorm:"column:key_hash;type:char(64);uniqueIndex;not null" json:"-"`
	// KeyEnc 拉取密钥明文的 AES-256-GCM 可逆加密副本（base64(nonce‖密文)）。
	// 仅供平台管理员经 reveal 端点查看明文，不参与鉴权、绝不序列化给客户端。空=不可查看
	// （存量老密钥 / 创建时未配 JIANMANAGER_CLIENT_KEY_ENC_SECRET 的密钥）。加性列、默认空。
	// 密钥发出后永久使用；管理员可经编辑端点改值（重算 KeyHash + 重写 KeyEnc），不再提供轮换。
	KeyEnc string `gorm:"column:key_enc;type:text" json:"-"`
	// KeyPrefix 明文前缀（如 jmck_ab12），仅供列表识别，不足以重建密钥。
	KeyPrefix string `gorm:"column:key_prefix;type:varchar(16);not null" json:"keyPrefix"`
	// Revealable 是否可查看明文（派生字段，不落库；= KeyEnc 非空）。
	// 供前端对存量「只有哈希」的老密钥禁用「查看」并提示；不泄露密文本身。
	Revealable bool `gorm:"-" json:"revealable"`
	// Revoked 吊销标记；true 即鉴权失败。
	Revoked bool `gorm:"default:false;index;not null" json:"revoked"`
	// ExpiresAt 可选过期时间；到期即鉴权失败。
	ExpiresAt *time.Time `json:"expiresAt"`
	// LastUsedAt 最近一次鉴权命中时间（统计用，弱一致）。
	LastUsedAt         *time.Time `json:"lastUsedAt"`
	SecurityState      string     `gorm:"column:security_state;type:varchar(32);default:normal;not null" json:"securityState"`
	ThrottlePolicyJSON string     `gorm:"column:throttle_policy_json;type:text" json:"-"`
	SecurityNote       string     `gorm:"column:security_note;type:varchar(512)" json:"securityNote"`
	SecurityUpdatedAt  *time.Time `gorm:"column:security_updated_at" json:"securityUpdatedAt"`
	CreatedAt          time.Time  `json:"createdAt"`
	// RevokedAt 吊销时间。
	RevokedAt *time.Time `json:"revokedAt"`
}

// ValidChannelID 校验频道 slug 合法性：仅小写字母/数字/连字符，首字符为字母或数字，长度 2-64。
func ValidChannelID(s string) bool {
	if len(s) < 2 || len(s) > 64 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-' && i > 0:
		default:
			return false
		}
	}
	return true
}
