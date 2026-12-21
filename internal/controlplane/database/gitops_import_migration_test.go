package database

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestImportMigrationRestart 验证存量配置升级后，预览、映射、裁决及只读快照跨三次启动保持不变。
func TestImportMigrationRestart(t *testing.T) {
	cfg := config.DatabaseConfig{Driver: "sqlite", DSN: filepath.Join(t.TempDir(), "import.db")}
	path := strings.Repeat("长", 300) + ".yml"
	for boot := 1; boot <= 3; boot++ {
		func() {
			db, err := New(cfg)
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			defer func() { require.NoError(t, pool.Close()) }()
			if boot == 1 {
				require.NoError(t, db.AutoMigrate(&model.ConfigFile{}, &model.ConfigLayerVersion{}))
				require.NoError(t, db.Create(&model.ConfigFile{ID: 15, Name: "server.properties", Format: model.ConfigFormatProperties}).Error)
				require.NoError(t, db.Create(&model.ConfigLayerVersion{ID: 42, ConfigFileID: 15, ScopeLevel: model.ConfigScopeInstance, ScopeRefID: 8, VersionNo: 1, Content: "motd=before"}).Error)
				require.False(t, db.Migrator().HasTable(&model.GitOpsImportBatch{}))
			}
			require.NoError(t, AutoMigrate(db))
			for _, table := range []any{&model.GitOpsImportBatch{}, &model.GitOpsImportEntry{}, &model.GitOpsSourceMapping{}, &model.GitOpsCollection{}, &model.GitOpsCollectionTarget{}, &model.GitOpsCollectionSnapshot{}, &model.GitOpsImportConflict{}, &model.GitOpsDrift{}, &model.GitOpsManagedFile{}} {
				require.True(t, db.Migrator().HasTable(table), "%T", table)
				checkImportIndexBudget(t, db, table)
			}
			if boot == 1 {
				for _, row := range []any{
					&model.GitOpsImportBatch{ID: 3, OwnerID: 7, SourceID: 15, SourceType: "legacy", SourceRevision: "42", IdempotencyKey: "identity", Revision: 2, State: "confirmed", WorkspaceID: 9},
					&model.GitOpsImportEntry{ID: 4, BatchID: 3, InstanceID: 8, RepoPath: path, TargetPath: path, Selected: true},
					&model.GitOpsSourceMapping{BatchID: 3, EntryID: 4, WorkspaceID: 9, OwnerID: 7, TargetPath: path, SourceRevision: "42"},
					&model.GitOpsCollection{ID: "history", OwnerID: 7, State: "finished", InstanceIDs: "8", AllowlistRevision: 1},
					&model.GitOpsCollectionTarget{CollectionID: "history", InstanceID: 8},
					&model.GitOpsCollectionSnapshot{CollectionID: "history", InstanceID: 8, Path: path, Status: "checked", SHA256: strings.Repeat("a", 64)},
					&model.GitOpsImportConflict{BatchID: 3, EntryID: 4, OwnerID: 7, Path: path, Decision: "legacy", Revision: 2, State: "resolved", ResolvedBy: 7},
					&model.GitOpsDrift{OwnerID: 7, InstanceID: 8, Path: path, Environment: "prod", State: "unknown", ExpectedHash: strings.Repeat("a", 64)},
				} {
					require.NoError(t, db.Create(row).Error)
				}
			}
			var version model.ConfigLayerVersion
			require.NoError(t, db.First(&version, 42).Error)
			require.Equal(t, "motd=before", version.Content)
			var batch model.GitOpsImportBatch
			require.NoError(t, db.Where("idempotency_key = ?", "identity").First(&batch).Error)
			require.Equal(t, uint(9), batch.WorkspaceID)
			require.EqualValues(t, 2, batch.Revision)
			var mapping model.GitOpsSourceMapping
			require.NoError(t, db.Where("batch_id = ? AND entry_id = ?", batch.ID, 4).First(&mapping).Error)
			require.Equal(t, path, mapping.TargetPath)
			require.Equal(t, batch.SourceRevision, mapping.SourceRevision)
			var conflict model.GitOpsImportConflict
			require.NoError(t, db.First(&conflict).Error)
			require.Equal(t, "legacy", conflict.Decision)
			var snap model.GitOpsCollectionSnapshot
			require.NoError(t, db.Where("collection_id = ? AND path = ?", "history", path).First(&snap).Error)
			var drift model.GitOpsDrift
			require.NoError(t, db.Where("owner_id = ? AND instance_id = ? AND path = ?", 7, 8, path).First(&drift).Error)
			require.Equal(t, snap.SHA256, drift.ExpectedHash)
			require.Equal(t, "unknown", drift.State)
			require.Error(t, db.Create(&model.GitOpsCollectionSnapshot{CollectionID: "history", InstanceID: 8, Path: path}).Error)
			require.Error(t, db.Create(&model.GitOpsDrift{OwnerID: 7, InstanceID: 8, Path: path, Environment: "prod"}).Error)
			t.Logf("第 %d 次启动：导入 %d，修订 %d，工作区 %d，层版本 %d，裁决 %s，漂移 %s", boot, batch.ID, batch.Revision, batch.WorkspaceID, version.ID, conflict.Decision, drift.State)
		}()
	}
}

// 数据库当前只有 SQLite 运行驱动，按模型推导 utf8mb4 下索引的保守字节上界。
func checkImportIndexBudget(t *testing.T, db *gorm.DB, table any) {
	t.Helper()
	stmt := &gorm.Statement{DB: db}
	require.NoError(t, stmt.Parse(table))
	for _, idx := range stmt.Schema.ParseIndexes() {
		size := 0
		for _, field := range idx.Fields {
			switch {
			case field.TagSettings["TYPE"] == "varbinary(1024)":
				size += 1024
			case field.TagSettings["TYPE"] == "char(64)":
				size += 64 * 4
			case field.GORMDataType == "string":
				require.Positive(t, field.Size, "%s.%s", stmt.Table, field.Name)
				size += field.Size * 4
			default:
				size += 8
			}
		}
		require.LessOrEqual(t, size, 3072, "%s.%s", stmt.Table, idx.Name)
	}
}
