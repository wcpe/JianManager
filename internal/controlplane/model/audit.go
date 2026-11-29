package model

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// AuditLog 审计日志。
type AuditLog struct {
	ID         uint   `gorm:"primaryKey" json:"id"`
	UUID       string `gorm:"type:char(36);uniqueIndex;not null" json:"uuid"`
	UserID     uint   `gorm:"not null;index" json:"userId"`
	Action     string `gorm:"type:varchar(64);not null" json:"action"` // instance.start, user.create, etc.
	TargetType string `gorm:"type:varchar(32)" json:"targetType"`      // instance, user, group
	TargetID   string `gorm:"type:varchar(64)" json:"targetId"`
	Detail     string `gorm:"type:text" json:"detail"` // JSON
	IP         string `gorm:"type:varchar(64)" json:"ip"`
	// Failed 操作是否失败（：失败操作也留痕并带错误内容）。语义取「失败」而非「成功」：
	// 失败是非零值 true，规避 GORM 零值列不进 INSERT 的坑（存 success 时 false 会被 default 吃掉），
	// 且历史行零值天然=未失败，无需迁移回填。
	Failed bool `json:"failed"`
	// Error 失败时的错误内容（响应 error body 截断）。
	Error     string    `gorm:"type:varchar(512)" json:"error"`
	CreatedAt time.Time `json:"createdAt"`
	User      User      `gorm:"foreignKey:UserID" json:"user,omitempty"`

	// 助手调用的串联维度（§9）。
	//
	// 为什么是独立列而不是塞进 Detail JSON：验收要求「按 conversationId/runId/callId
	// 串起一次完整调用」。放进 JSON 就只能 `LIKE '%"runId":123%'` 全表扫描，
	// 而审计表正是最容易变大的那张表——一条「能查到」的验收标准不该建立在全表扫描上。
	//
	// 三者都可空：绝大多数审计行不是助手产生的（HTTP 端点写的那些）。
	// 不设外键约束：审计行必须在被引用的会话/run 被清理后依然留存。
	ConversationID *uint  `gorm:"index" json:"conversationId,omitempty"`
	RunID          *uint  `gorm:"index" json:"runId,omitempty"`
	CallID         string `gorm:"type:varchar(64);index" json:"callId,omitempty"`

	// 业务通道维度（domain / verb / channel）。
	//
	// 与上面三项同一个理由：业务下发审计原本把 domain/action 塞在 Detail JSON 里，
	// 想按业务域筛选就只剩 `LIKE '%"domain":"economy"%'` 全表扫描。审计表恰恰是最容易
	// 变大的那张表，所以这三个「要被筛」的维度必须是独立可索引列。
	//
	// **只记通道事实，不记业务内容**（ADR-106 铁律）：这里存的是「往哪个域发了什么动作、
	// 从哪条入口进来」，不是 payload/output。payload 列一旦出现，紧接着的需求必然是
	// 按 payload 查询与聚合，那正是花力气退役掉的能力。
	//
	// 三个列都可空：绝大多数审计行与业务通道无关（登录、改配置、启停实例），
	// 它们保持 NULL 即可，不参与业务筛选也不影响既有查询。
	Domain *string `gorm:"type:varchar(64);index:idx_audit_channel_domain" json:"domain,omitempty"`
	Verb   *string `gorm:"type:varchar(64);index:idx_audit_channel_verb" json:"verb,omitempty"`
	// Channel 下发入口：human（浏览器 JWT）/ agent（Agent Token）。
	//
	// 为什么不靠 UserID 推断：Agent Token 调用时 UserID 是签发者的，
	// 与人手动操作的历史记录混在一起就再也分不开「这条是谁下的」。
	Channel *string `gorm:"type:varchar(16);index:idx_audit_channel_channel" json:"channel,omitempty"`
}

// BeforeCreate 创建前自动生成 UUID。
func (a *AuditLog) BeforeCreate(tx *gorm.DB) error {
	if a.UUID == "" {
		a.UUID = uuid.New().String()
	}
	return nil
}
