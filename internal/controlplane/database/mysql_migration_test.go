package database

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// 非法配置必须在打开连接前拒绝，错误里不能回显原始连接串。
func TestNewMySQLRejectsMalformedDSN(t *testing.T) {
	for _, dsn := range []string{"", "invalid-secret", "invalid-secret@unix(unused)/"} {
		_, err := New(config.DatabaseConfig{Driver: "mysql", DSN: dsn})
		require.ErrorContains(t, err, "MySQL DSN")
		require.NotContains(t, err.Error(), "invalid-secret")
	}
}

// TestMySQLMigrationRestartCycles 必须显式指定独立实例的 Unix 套接字和一次性空库。
// 不读取应用配置，不接受默认 TCP、已有业务库或上次试验的残留库，也不负责删库。
func TestMySQLMigrationRestartCycles(t *testing.T) {
	if os.Getenv("JIANMANAGER_TEST_MYSQL_MIGRATION") != "1" {
		t.Skip("仅在显式启用隔离 MySQL 迁移测试时执行")
	}
	dsn := os.Getenv("JIANMANAGER_TEST_MYSQL_DSN")
	cfg, err := mysqlDriver.ParseDSN(dsn)
	require.NoError(t, err)
	require.Equal(t, "unix", cfg.Net)
	// 驱动会为未填写路径的 unix() 补默认套接字，必须在原串中确认是显式选择。
	require.True(t, filepath.IsAbs(cfg.Addr) && strings.Contains(dsn, "unix("+cfg.Addr+")/"))
	require.True(t, strings.HasPrefix(cfg.DBName, "jm_migration_test_"), "仅接受专门分配的测试库")
	cfg.ParseTime = false // 入口须主动启用时间解析，不能靠调用者补参数。
	open := func() *gorm.DB {
		t.Helper()
		db, err := New(config.DatabaseConfig{Driver: "mysql", DSN: cfg.FormatDSN()})
		require.NoError(t, err)
		cleanupDB(t, db)
		var name string
		require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&name).Error)
		require.Equal(t, cfg.DBName, name)
		return db.Session(&gorm.Session{Logger: logger.Discard})
	}

	db := open()
	tables, err := db.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables, "拒绝在非空数据库运行迁移试验")
	require.NoError(t, AutoMigrate(db), "全新数据库首次迁移")
	tables, err = db.Migrator().GetTables()
	require.NoError(t, err)
	require.Contains(t, tables, "managed_instance_config_states")
	t.Logf("新库迁移成功，表数 %d", len(tables))
	seedLegacyMySQLRows(t, db)
	closeDB(t, db)

	for cycle := 1; cycle <= 3; cycle++ {
		db = open()
		require.NoError(t, AutoMigrate(db), "存量库第 %d 次启动", cycle)
		current, err := db.Migrator().GetTables()
		require.NoError(t, err)
		require.ElementsMatch(t, tables, current)
		checkLegacyMySQLRows(t, db)
		indexes := []string{nodeNameUniqueIndexName, assistantRunActiveIndexName, assistantRunIdemIndexName,
			assistantConfirmPendingIndexName, approvalPendingIndexName, taskIdemIndexName, taskExclusiveIndexName}
		var present []string
		require.NoError(t, db.Raw(`SELECT DISTINCT index_name FROM information_schema.statistics
			WHERE table_schema = DATABASE() AND non_unique = 0 AND index_name IN ?`, indexes).Scan(&present).Error)
		require.ElementsMatch(t, indexes, present)
		t.Logf("存量库第 %d 次独立启动：表数 %d，条件唯一索引 %d 个，节点、任务、确认和授权族均保留", cycle, len(current), len(present))
		if cycle == 3 {
			checkMySQLConditionalIndexes(t, db)
		}
		closeDB(t, db)
	}
}

// 在一次性库模拟旧版本：缺少条件索引，保留旧端口列及按客户端撤销的旧索引。
func seedLegacyMySQLRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	m := db.Migrator()
	require.NoError(t, m.DropIndex(&model.Node{}, nodeNameUniqueIndexName))
	require.NoError(t, m.DropIndex(&model.AssistantConfirmation{}, assistantConfirmPendingIndexName))
	require.NoError(t, m.DropIndex(&model.Task{}, taskIdemIndexName))
	require.NoError(t, m.DropIndex(&model.Task{}, taskExclusiveIndexName))
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.Create(&model.Node{Name: "节点", GRPCPort: 11001}).Error)
	require.NoError(t, db.Create(&model.Node{Name: "节点", GRPCPort: 11002, LastHeartbeat: &now}).Error)
	// 旧名已用满列宽时，追加序号仍须保留合法的多字节字符和完整后缀。
	longName := strings.Repeat("界", 128)
	require.NoError(t, db.Create(&model.Node{Name: longName}).Error)
	require.NoError(t, db.Create(&model.Node{Name: longName, LastHeartbeat: &now}).Error)
	require.NoError(t, m.RenameColumn("nodes", "grpc_port", "g_r_p_c_port"))
	createLegacyPendingRows(t, db, 5)
	for _, id := range []string{"old", "new"} {
		require.NoError(t, db.Create(&model.Task{TaskID: id, Kind: model.TaskKindJDKInstall, NodeID: 8,
			State: model.TaskStateRunning, IdemKey: id}).Error)
		require.NoError(t, db.Create(&model.Task{TaskID: id + "-idem", Kind: model.TaskKindBackupCreate,
			NodeID: 9, State: model.TaskStatePending, IdemKey: "same"}).Error)
	}
	require.NoError(t, m.DropIndex(&model.OAuthGrantRevocation{}, "idx_oauth_grant_revocation_chain"))
	require.NoError(t, db.Exec("CREATE UNIQUE INDEX idx_oauth_grant_revocation_user_client ON oauth_grant_revocations (user_id, client_id)").Error)
	require.NoError(t, db.Create(&model.OAuthGrantRevocation{UserID: 7, ClientID: "local"}).Error)
	require.NoError(t, db.Create(&model.OAuthAuthorizationCode{UserID: 7, ClientID: "local", Code: "code", ExpiresAt: now}).Error)
	require.NoError(t, db.Create(&model.OAuthRefreshToken{UserID: 7, ClientID: "local", TokenHash: "hash", ExpiresAt: now}).Error)
}

func checkLegacyMySQLRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	var nodes []model.Node
	require.NoError(t, db.Order("id").Find(&nodes).Error)
	require.Len(t, nodes, 4)
	suffix := fmt.Sprintf("-dup-%d", nodes[2].ID)
	require.Equal(t, strings.Repeat("界", 128-len(suffix))+suffix, nodes[2].Name)
	require.Equal(t, strings.Repeat("界", 128), nodes[3].Name)
	require.Contains(t, nodes[0].Name, "节点-dup-")
	require.Equal(t, 11001, nodes[0].GRPCPort)
	require.Equal(t, "节点", nodes[1].Name)
	require.Equal(t, 11002, nodes[1].GRPCPort)
	require.NotNil(t, nodes[1].LastHeartbeat)
	var tasks []model.Task
	require.NoError(t, db.Order("id").Find(&tasks).Error)
	require.Len(t, tasks, 4)
	for _, task := range tasks[:2] {
		require.Equal(t, model.TaskStateFailed, task.State)
		require.NotEmpty(t, task.Error)
	}
	require.Equal(t, "runtime_install", tasks[2].ExclusiveGroup)
	require.Equal(t, model.TaskStateRunning, tasks[2].State)
	require.Equal(t, model.TaskStatePending, tasks[3].State)
	var confirmations []model.AssistantConfirmation
	require.NoError(t, db.Order("id").Find(&confirmations).Error)
	require.Len(t, confirmations, 3)
	require.Equal(t, model.AssistantConfirmStatusInvalidated, confirmations[0].Status)
	require.Equal(t, model.AssistantConfirmStatusInvalidated, confirmations[1].Status)
	require.Equal(t, model.AssistantConfirmStatusPending, confirmations[2].Status)
	var code model.OAuthAuthorizationCode
	var refresh model.OAuthRefreshToken
	require.NoError(t, db.First(&code).Error)
	require.NoError(t, db.First(&refresh).Error)
	require.NotEmpty(t, code.SessionID)
	require.NotEmpty(t, refresh.SessionID)
	var revoked []string
	require.NoError(t, db.Model(&model.OAuthGrantRevocation{}).Where("user_id = ? AND client_id = ?", 7, "local").Pluck("session_id", &revoked).Error)
	require.ElementsMatch(t, []string{code.SessionID, refresh.SessionID}, revoked)
	require.False(t, db.Migrator().HasIndex(&model.OAuthGrantRevocation{}, "idx_oauth_grant_revocation_user_client"))
}

// 既要拒绝重复写入，也要证明拒绝来自预期的唯一索引，而非其他约束或 SQL 错误。
func checkMySQLConditionalIndexes(t *testing.T, db *gorm.DB) {
	t.Helper()
	duplicate := func(name string, value any) {
		t.Helper()
		var conflict *mysqlDriver.MySQLError
		require.ErrorAs(t, db.Create(value).Error, &conflict, name)
		require.Equal(t, uint16(1062), conflict.Number, name)
		require.Contains(t, conflict.Message, name)
	}
	for range 2 {
		duplicate(nodeNameUniqueIndexName, &model.Node{Name: "节点"})
		require.NoError(t, db.Where("name = ?", "节点").Delete(&model.Node{}).Error)
		require.NoError(t, db.Create(&model.Node{Name: "节点"}).Error)
	}

	active := newRun(1, 1, model.AssistantRunStatusRunning, nil)
	require.NoError(t, db.Create(active).Error)
	for _, status := range model.AssistantRunActiveStatuses() {
		duplicate(assistantRunActiveIndexName, newRun(1, 1, status, nil))
	}
	require.NoError(t, db.Model(active).Update("status", model.AssistantRunStatusCompleted).Error)
	require.NoError(t, db.Create(newRun(1, 1, model.AssistantRunStatusQueued, nil)).Error)
	empty, key := "", "request"
	for _, k := range []*string{nil, nil, &empty, &empty, &key} {
		require.NoError(t, db.Create(newRun(1, 1, model.AssistantRunStatusCompleted, k)).Error)
	}
	duplicate(assistantRunIdemIndexName, newRun(1, 1, model.AssistantRunStatusFailed, &key))
	require.NoError(t, db.Create(newRun(1, 2, model.AssistantRunStatusCompleted, &key)).Error)
	require.NoError(t, db.Create(newRun(2, 1, model.AssistantRunStatusCompleted, &key)).Error)

	confirmation := &model.AssistantConfirmation{RunID: 5, Status: model.AssistantConfirmStatusPending, ExpiresAt: time.Now()}
	duplicate(assistantConfirmPendingIndexName, confirmation)
	require.NoError(t, db.Model(&model.AssistantConfirmation{}).Where("run_id = ?", 5).Update("status", model.AssistantConfirmStatusInvalidated).Error)
	require.NoError(t, db.Create(confirmation).Error)
	ticket := pendingTicket("stop")
	require.NoError(t, db.Create(ticket).Error)
	duplicate(approvalPendingIndexName, pendingTicket("stop"))
	require.NoError(t, db.Create(pendingTicket("start")).Error)
	require.NoError(t, db.Model(ticket).Update("status", model.ApprovalStatusRejected).Error)
	require.NoError(t, db.Create(pendingTicket("stop")).Error)

	duplicate(taskExclusiveIndexName, &model.Task{TaskID: "group-collision", NodeID: 8, ExclusiveGroup: "runtime_install"})
	duplicate(taskIdemIndexName, &model.Task{TaskID: "idem-collision", NodeID: 9, State: model.TaskStateRunning, IdemKey: "same"})
	for _, id := range []string{"a", "b"} {
		require.NoError(t, db.Create(&model.Task{TaskID: id, NodeID: 8, Kind: model.TaskKindBackupCreate}).Error)
	}
	for _, node := range []uint{8, 9} {
		require.NoError(t, db.Model(&model.Task{}).Where("node_id = ?", node).Update("state", model.TaskStateSucceeded).Error)
		require.NoError(t, db.Create(&model.Task{TaskID: fmt.Sprintf("new-%d", node), NodeID: node,
			ExclusiveGroup: "runtime_install", IdemKey: "same"}).Error)
	}
}
