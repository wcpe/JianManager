package model

import "time"

// OAuthClient 动态注册的 OAuth 客户端（RFC 7591）。
//
// 为什么需要动态注册：外部客户端不允许用户手填 client_id/secret，
// 它会在用户点击「连接」时按 RFC 7591 自动注册一个客户端。因此服务端必须提供
// 注册端点，并把结果持久化——注册是一次性的，但后续每次授权/换令牌都要用它。
//
// Public 标记区分两类客户端：
//   - public（无 secret，强制 PKCE）：浏览器/桌面/连接器，secret 无法保密；
//   - confidential（有 secret）：服务端到服务端，额外校验 client_secret。
type OAuthClient struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// ClientID 高熵公开标识，可出现在前端 URL 里。
	ClientID string `gorm:"column:client_id;type:varchar(64);uniqueIndex;not null" json:"clientId"`
	// ClientSecretHash 仅机密客户端有值；public 客户端为空。
	// 只存哈希，明文仅在注册响应里出现一次。
	ClientSecretHash string `gorm:"type:varchar(128)" json:"-"`
	// ClientName 注册方自报的展示名，用于同意页告知用户「谁在请求」。
	ClientName string `gorm:"type:varchar(128)" json:"clientName"`

	// RedirectURIs 允许的回调地址白名单（换行分隔）。
	// 授权时必须精确匹配其中之一，否则可被用于令牌窃取。
	RedirectURIs string `gorm:"type:text" json:"redirectUris"`

	// GrantTypes / ResponseTypes 注册时声明的能力（空格分隔）。
	GrantTypes    string `gorm:"type:varchar(128)" json:"grantTypes"`
	ResponseTypes string `gorm:"type:varchar(128)" json:"responseTypes"`

	// Public 为真表示无 secret 的公开客户端，必须使用 PKCE。
	Public bool `gorm:"not null" json:"public"`
	// CreatedAt 注册时间；CreatedByIP 便于排查滥用。
	CreatedAt   time.Time `json:"createdAt"`
	CreatedByIP string    `gorm:"type:varchar(64)" json:"createdByIp"`
}

// TableName 显式指定表名。
func (OAuthClient) TableName() string { return "oauth_clients" }

// OAuthAuthorizationCode 授权码（Authorization Code 流程的一次性凭据）。
//
// 生命周期：授权端点签发 → 令牌端点兑换 → 立即置为已使用。
// 任何情况下都不保存明文 access token，只保存授权码本身（短时、一次性）。
type OAuthAuthorizationCode struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// Code 高熵一次性授权码；兑换后立即标记 Used。
	Code string `gorm:"column:code;type:varchar(128);uniqueIndex;not null" json:"-"`

	ClientID    string `gorm:"type:varchar(64);not null;index" json:"clientId"`
	UserID      uint   `gorm:"not null;index" json:"userId"`
	RedirectURI string `gorm:"type:varchar(512);not null" json:"redirectUri"`

	// CodeChallenge / CodeChallengeMethod PKCE 绑定。
	// 兑换时必须由持有 code_verifier 的一方完成，防止授权码被中间人截获后重放。
	CodeChallenge       string `gorm:"type:varchar(128)" json:"-"`
	CodeChallengeMethod string `gorm:"type:varchar(16)" json:"-"`
	// Scope 本次授权的范围（空格分隔）。
	Scope string `gorm:"type:varchar(255)" json:"scope"`
	// SessionID 是本次授权链的稳定族标识，兑换后原样进入刷新令牌。
	// 撤销必须按授权族生效；否则撤销后再次授权同一客户端会被永久误拒。
	SessionID string `gorm:"type:varchar(64);not null;default:'';index" json:"-"`

	// Resource RFC 8707 目标资源标识；令牌只对该受众有效。
	Resource string `gorm:"type:varchar(255)" json:"resource"`

	// ExpiresAt 授权码短时有效（默认 60s，RFC 6749 §4.1.2）。
	ExpiresAt time.Time `gorm:"not null;index" json:"expiresAt"`
	// Used 已兑换；再次兑换视为攻击，应撤销该码签发的令牌。
	Used      bool      `gorm:"not null;default:false" json:"used"`
	CreatedAt time.Time `json:"createdAt"`
}

// TableName 显式指定表名。
func (OAuthAuthorizationCode) TableName() string { return "oauth_authorization_codes" }

// OAuthRefreshToken 刷新令牌（可轮换）。
//
// 只存哈希不存明文：刷新令牌有效期远长于 access token，一旦落库明文泄露
// 等于长期冒用。轮换时旧记录标记 Revoked，重复使用旧令牌即视为泄露信号。
type OAuthRefreshToken struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// TokenHash SHA-256(明文)，唯一。
	TokenHash string `gorm:"type:varchar(64);uniqueIndex;not null" json:"-"`

	ClientID string `gorm:"type:varchar(64);not null;index" json:"clientId"`
	UserID   uint   `gorm:"not null;index" json:"userId"`
	Scope    string `gorm:"type:varchar(255)" json:"scope"`
	Resource string `gorm:"type:varchar(255)" json:"resource"`
	// SessionID 是同一次授权轮换链共享的稳定族标识；access token 每次轮换，
	// 但 SSE 等长连接归属必须跟随授权族而不是单个 access token。
	SessionID string `gorm:"type:varchar(64);not null;default:'';index" json:"-"`

	// ExpiresAt 刷新令牌有效期（默认 30 天）。
	ExpiresAt time.Time `gorm:"not null;index" json:"expiresAt"`
	// Revoked 已撤销/已轮换；非空即不可再用。
	Revoked   bool      `gorm:"not null;default:false;index" json:"revoked"`
	CreatedAt time.Time `json:"createdAt"`
	// ReplacedBy 轮换后指向新令牌记录 ID，用于泄露追溯链。
	ReplacedBy *uint `json:"replacedBy,omitempty"`
}

// TableName 显式指定表名。
func (OAuthRefreshToken) TableName() string { return "oauth_refresh_tokens" }

// OAuthGrantRevocation 是用户撤销某客户端授权后的独立闸门。
// 不能只靠刷新令牌行：轮换事务可能已读过旧行、撤销扫描后才提交后继令牌。
// 兑换授权码与每次刷新轮换都必须检查这个族级闸门。
type OAuthGrantRevocation struct {
	ID       uint   `gorm:"primaryKey" json:"id"`
	UserID   uint   `gorm:"not null;uniqueIndex:idx_oauth_grant_revocation_chain" json:"userId"`
	ClientID string `gorm:"type:varchar(64);not null;uniqueIndex:idx_oauth_grant_revocation_chain" json:"clientId"`
	// NULL 只表示迁移前的旧 user+client 级撤销行；启动迁移会展开成族级行并删除它。
	// 可空是为了让已有撤销表的 SQLite 升级能先加列，再由数据迁移精确收口。
	SessionID *string   `gorm:"type:varchar(64);uniqueIndex:idx_oauth_grant_revocation_chain" json:"-"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// TableName 显式指定表名。
func (OAuthGrantRevocation) TableName() string { return "oauth_grant_revocations" }
