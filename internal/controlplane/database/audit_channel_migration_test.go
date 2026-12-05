package database

import (
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"gorm.io/gorm"
)

// newAuditChannelDB 建一个仅含 audit_logs 的临时库。
//
// 避开全量 AutoMigrate 的开销：这三列的行为与其它表无关。
func newAuditChannelDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "audit-channel.db")
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	return db
}

// TestAuditLog_DomainVerbChannelColumns 结构化通道列能正确落库与读回。
func TestAuditLog_DomainVerbChannelColumns(t *testing.T) {
	db := newAuditChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.User{}))

	domain, verb, channel := "serverops", "player.kick", "human"
	row := &model.AuditLog{
		UserID: 1, Action: "business.write", TargetType: "instance", TargetID: "7",
		Detail: "{}", IP: "192.0.2.1",
		Domain: &domain, Verb: &verb, Channel: &channel,
	}
	require.NoError(t, db.Create(row).Error)

	var got model.AuditLog
	require.NoError(t, db.First(&got, row.ID).Error)
	require.NotNil(t, got.Domain)
	require.Equal(t, "serverops", *got.Domain)
	require.NotNil(t, got.Verb)
	require.Equal(t, "player.kick", *got.Verb)
	require.NotNil(t, got.Channel)
	require.Equal(t, "human", *got.Channel)
}

// TestAuditLog_NullChannelForNonBusinessRows 非业务审计行的三列保持 NULL。
//
// 这是「历史行兼容」的核心断言：绝大多数审计与业务通道无关，
// 它们不填这三列，读回时必须是 nil 而不是空字符串——否则
// 「按 domain 筛」会把所有非业务行误当成 domain="" 的行。
func TestAuditLog_NullChannelForNonBusinessRows(t *testing.T) {
	db := newAuditChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.User{}))

	row := &model.AuditLog{
		UserID: 1, Action: "instance.start", TargetType: "instance", TargetID: "7",
		Detail: "{}", IP: "192.0.2.1",
	}
	require.NoError(t, db.Create(row).Error)

	var got model.AuditLog
	require.NoError(t, db.First(&got, row.ID).Error)
	require.Nil(t, got.Domain, "非业务行的 domain 必须是 NULL")
	require.Nil(t, got.Verb, "非业务行的 verb 必须是 NULL")
	require.Nil(t, got.Channel, "非业务行的 channel 必须是 NULL")
}

// TestAuditLog_ChannelColumnsIndexed 三列都必须有索引。
//
// 这三列存在的唯一理由就是「能被筛」，没有索引就等于回到全表扫描，
// 那还不如继续用 Detail JSON。所以索引是需求的一部分，不是优化。
func TestAuditLog_ChannelColumnsIndexed(t *testing.T) {
	db := newAuditChannelDB(t)
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.User{}))

	for _, idx := range []string{
		"idx_audit_channel_domain",
		"idx_audit_channel_verb",
		"idx_audit_channel_channel",
	} {
		require.True(t, db.Migrator().HasIndex(&model.AuditLog{}, idx),
			"索引 %s 必须存在，否则按对应列筛选是全表扫描", idx)
	}
}

// TestAuditLog_MigrationOnExistingTable 在已有历史行的表上补列不破坏存量数据。
//
// 模拟升级路径：先用旧结构建表并写入历史行，再用新结构 AutoMigrate。
// 历史行的 Domain/Verb/Channel 应为 NULL，且原有的 action/detail 原样保留。
func TestAuditLog_MigrationOnExistingTable(t *testing.T) {
	db := newAuditChannelDB(t)

	// 旧结构：只有基础列（模拟升级前的表）。
	type legacyAuditLog struct {
		ID         uint   `gorm:"primaryKey"`
		UUID       string `gorm:"type:char(36);uniqueIndex;not null"`
		UserID     uint   `gorm:"not null;index"`
		Action     string `gorm:"type:varchar(64);not null"`
		TargetType string `gorm:"type:varchar(32)"`
		TargetID   string `gorm:"type:varchar(64)"`
		Detail     string `gorm:"type:text"`
		IP         string `gorm:"type:varchar(64)"`
		Failed     bool
		Error      string `gorm:"type:varchar(512)"`
	}
	require.NoError(t, db.Table("audit_logs").AutoMigrate(&legacyAuditLog{}))
	require.NoError(t, db.Exec(
		`INSERT INTO audit_logs (uuid, user_id, action, target_type, target_id, detail, ip, failed, error)
		 VALUES ('legacy-1', 1, 'instance.start', 'instance', '7', '{"old":true}', '192.0.2.1', 0, '')`,
	).Error)

	// 新结构迁移。
	require.NoError(t, db.AutoMigrate(&model.AuditLog{}, &model.User{}))

	var got model.AuditLog
	require.NoError(t, db.Where("uuid = ?", "legacy-1").First(&got).Error)
	require.Equal(t, "instance.start", got.Action, "历史行内容不得被迁移改写")
	require.Equal(t, `{"old":true}`, got.Detail)
	require.Nil(t, got.Domain, "补列后历史行的新列应为 NULL")
	require.Nil(t, got.Verb)
	require.Nil(t, got.Channel)
}
