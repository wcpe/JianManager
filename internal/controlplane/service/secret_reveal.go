package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	secretRevealTTLSeconds = 120
	secretRefPrefix        = "pull-key/"
)

var (
	ErrSecretRevealInvalid     = errors.New("密钥揭示凭据无效或已失效")
	ErrSecretRefInvalid        = errors.New("密钥引用非法")
	ErrSecretNotRevealable     = errors.New("密钥不可揭示")
	ErrSecretRevealUnavailable = errors.New("密钥揭示服务不可用")
)

// SecretMetadata 是普通 MCP 响应中唯一允许出现的密钥信息，不含哈希与密文。
type SecretMetadata struct {
	Ref        string     `json:"ref"`
	ChannelID  string     `json:"channelId"`
	KeyID      uint       `json:"keyId"`
	Name       string     `json:"name"`
	KeyPrefix  string     `json:"keyPrefix"`
	Revealable bool       `json:"revealable"`
	Revoked    bool       `json:"revoked"`
	ExpiresAt  *time.Time `json:"expiresAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// SecretRevealGrantResult 只返回一次性凭据的元数据，不返回明文。
type SecretRevealGrantResult struct {
	Status    string    `json:"status"`
	RevealID  string    `json:"revealId"`
	SecretRef string    `json:"secretRef"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// SecretRevealConsumed 只由成功消费的一次响应返回明文；不得写入数据库、日志或审批结果。
type SecretRevealConsumed struct {
	SecretRef  string    `json:"secretRef"`
	Value      string    `json:"value"`
	ConsumedAt time.Time `json:"consumedAt"`
}

// SecretRevealService 管理 MCP 密钥 metadata 与一次揭示凭据。
type SecretRevealService struct {
	db      *gorm.DB
	channel *ClientChannelService
	now     func() time.Time
}

// NewSecretRevealService 创建密钥揭示服务；channel 必须已注入 KeyEncryptor 才能揭示。
func NewSecretRevealService(db *gorm.DB, channel *ClientChannelService) *SecretRevealService {
	return &SecretRevealService{db: db, channel: channel, now: time.Now}
}

// ParseSecretRef 解析受控密钥引用：pull-key/<channelID>/<keyID>。
func ParseSecretRef(ref string) (channelID string, keyID uint, ok bool) {
	parts := strings.Split(strings.TrimSpace(ref), "/")
	if len(parts) != 3 || parts[0] != "pull-key" || !model.ValidChannelID(parts[1]) {
		return "", 0, false
	}
	id, err := strconv.ParseUint(parts[2], 10, 64)
	if err != nil || id == 0 {
		return "", 0, false
	}
	return parts[1], uint(id), true
}

func secretRefOf(channelID string, keyID uint) string {
	return secretRefPrefix + channelID + "/" + strconv.FormatUint(uint64(keyID), 10)
}

// MetadataList 列出指定实例绑定频道的密钥元数据；未绑定频道不会进入安全面。永不返回明文、哈希或密文。
func (s *SecretRevealService) MetadataList(instanceID uint, channelID string) ([]SecretMetadata, error) {
	if s == nil || s.db == nil || s.channel == nil || instanceID == 0 {
		return nil, ErrSecretRevealUnavailable
	}
	channels, err := s.channel.ListChannels()
	if err != nil {
		return nil, err
	}
	out := make([]SecretMetadata, 0)
	for _, ch := range channels {
		if ch.InstanceID != instanceID || (channelID != "" && ch.ChannelID != channelID) {
			continue
		}
		keys, kerr := s.channel.ListKeys(ch.ChannelID)
		if kerr != nil {
			return nil, kerr
		}
		for _, k := range keys {
			out = append(out, SecretMetadata{
				Ref: secretRefOf(ch.ChannelID, k.ID), ChannelID: ch.ChannelID, KeyID: k.ID,
				Name: k.Name, KeyPrefix: k.KeyPrefix, Revealable: k.Revealable,
				Revoked: k.Revoked, ExpiresAt: k.ExpiresAt, CreatedAt: k.CreatedAt,
			})
		}
	}
	return out, nil
}

// RequestReveal 为当前 Agent Token 创建短 TTL、Token 绑定的一次性揭示凭据；不读取或返回明文。
func (s *SecretRevealService) RequestReveal(p *AgentPrincipal, instanceID uint, secretRef, reason, idempotencyKey string) (*SecretRevealGrantResult, error) {
	if s == nil || s.db == nil || s.channel == nil || p == nil || p.TokenID == 0 || instanceID == 0 {
		return nil, ErrSecretRevealUnavailable
	}
	channelID, keyID, ok := ParseSecretRef(secretRef)
	if !ok {
		return nil, ErrSecretRefInvalid
	}
	channel, err := s.channel.GetChannel(channelID)
	if err != nil || channel.InstanceID != instanceID {
		return nil, ErrSecretRefInvalid
	}
	keys, err := s.channel.ListKeys(channelID)
	if err != nil {
		return nil, ErrSecretRefInvalid
	}
	var found *model.ClientPullKey
	for i := range keys {
		if keys[i].ID == keyID {
			found = &keys[i]
			break
		}
	}
	if found == nil || found.Revoked || !found.Revealable {
		return nil, ErrSecretNotRevealable
	}
	if found.ExpiresAt != nil && !s.now().Before(*found.ExpiresAt) {
		return nil, ErrSecretNotRevealable
	}
	idempotencyKey = strings.TrimSpace(idempotencyKey)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, ErrSecretRevealUnavailable
	}
	plain := base64.RawURLEncoding.EncodeToString(raw)
	hash := sha256.Sum256([]byte(plain))
	now := s.now().UTC()
	expiresAt := now.Add(secretRevealTTLSeconds * time.Second)
	row := model.AgentSecretRevealGrant{
		GrantHash: hex.EncodeToString(hash[:]), TokenID: p.TokenID, InstanceID: instanceID,
		ChannelID: channelID, KeyID: keyID, KeyHash: found.KeyHash, IdempotencyKey: idempotencyKey, SecretRef: secretRefOf(channelID, keyID),
		ExpiresAt: expiresAt, CreatedAt: now,
	}
	if err := s.db.Create(&row).Error; err != nil {
		return nil, ErrSecretRevealUnavailable
	}
	return &SecretRevealGrantResult{Status: "reveal_pending", RevealID: plain, SecretRef: row.SecretRef, ExpiresAt: expiresAt}, nil
}

// Consume 只允许原 Token 一次性消费未过期凭据；明文仅存在于本次返回值，消费状态以 CAS 落库。
func (s *SecretRevealService) Consume(p *AgentPrincipal, instanceID uint, revealID string) (*SecretRevealConsumed, error) {
	if s == nil || s.db == nil || s.channel == nil || p == nil || p.TokenID == 0 || instanceID == 0 {
		return nil, ErrSecretRevealInvalid
	}
	revealID = strings.TrimSpace(revealID)
	if revealID == "" {
		return nil, ErrSecretRevealInvalid
	}
	hash := sha256.Sum256([]byte(revealID))
	digest := hex.EncodeToString(hash[:])
	now := s.now().UTC()
	var row model.AgentSecretRevealGrant
	if err := s.db.Where("grant_hash = ? AND token_id = ? AND instance_id = ?", digest, p.TokenID, instanceID).First(&row).Error; err != nil {
		return nil, ErrSecretRevealInvalid
	}
	if !now.Before(row.ExpiresAt) || row.ConsumedAt != nil {
		return nil, ErrSecretRevealInvalid
	}
	channel, err := s.channel.GetChannel(row.ChannelID)
	if err != nil || channel.InstanceID != instanceID {
		return nil, ErrSecretRevealInvalid
	}
	keys, err := s.channel.ListKeys(row.ChannelID)
	if err != nil {
		return nil, ErrSecretRevealInvalid
	}
	var current *model.ClientPullKey
	for i := range keys {
		if keys[i].ID == row.KeyID {
			current = &keys[i]
			break
		}
	}
	if current == nil || current.Revoked || (current.ExpiresAt != nil && !now.Before(*current.ExpiresAt)) || current.KeyHash != row.KeyHash || !current.Revealable {
		return nil, ErrSecretRevealInvalid
	}
	plaintext, err := s.channel.RevealKey(row.ChannelID, row.KeyID)
	if err != nil {
		return nil, ErrSecretNotRevealable
	}
	result := s.db.Model(&model.AgentSecretRevealGrant{}).
		Where("grant_hash = ? AND token_id = ? AND consumed_at IS NULL AND expires_at > ?", digest, p.TokenID, now).
		Update("consumed_at", now)
	if result.Error != nil || result.RowsAffected != 1 {
		return nil, ErrSecretRevealInvalid
	}
	return &SecretRevealConsumed{SecretRef: row.SecretRef, Value: plaintext, ConsumedAt: now}, nil
}

// ProjectSecretRevealResult 把审批结果中的一次性凭据投影为固定字段，避免透传任意 JSON。
func ProjectSecretRevealResult(raw string) map[string]any {
	var fields map[string]any
	if err := jsonUnmarshalString(raw, &fields); err != nil {
		return nil
	}
	revealID, _ := fields["revealId"].(string)
	ref, _ := fields["secretRef"].(string)
	expiresAt, _ := fields["expiresAt"].(string)
	if strings.TrimSpace(revealID) == "" || strings.TrimSpace(ref) == "" || strings.TrimSpace(expiresAt) == "" {
		return nil
	}
	if _, _, ok := ParseSecretRef(ref); !ok {
		return nil
	}
	if _, err := time.Parse(time.RFC3339Nano, expiresAt); err != nil {
		return nil
	}
	return map[string]any{"status": "reveal_pending", "revealId": revealID, "secretRef": ref, "expiresAt": expiresAt}
}

// 小包装避免在服务层引入额外公开解析入口。
func jsonUnmarshalString(raw string, out any) error {
	return json.Unmarshal([]byte(raw), out)
}
