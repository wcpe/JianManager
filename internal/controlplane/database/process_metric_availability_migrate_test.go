package database

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestAutoMigrate_ProcessMetricAvailabilityColumns_SurviveRestartCycles 验证存量库升级路径：
// 旧表没有 cpu_available/rss_available 时，AutoMigrate 必须加列且把旧行保守置为 false；
// 随后反复启动（脏环境）必须幂等，不丢行、不把旧零值升级成可信测量值。
func TestAutoMigrate_ProcessMetricAvailabilityColumns_SurviveRestartCycles(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "process-metric-availability.db")

	db := openCycle(t, dbPath)
	require.NoError(t, db.Exec(`CREATE TABLE process_metric_snapshots (
		id integer primary key,
		node_uuid varchar(64) not null,
		instance_uuid varchar(64) not null,
		pid integer not null,
		name varchar(128),
		cpu_percent real,
		rss_bytes integer,
		read_bytes_per_sec integer,
		write_bytes_per_sec integer,
		user varchar(128),
		command_summary varchar(160),
		sampled_at datetime not null,
		created_at datetime
	)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO process_metric_snapshots
		(id, node_uuid, instance_uuid, pid, name, cpu_percent, rss_bytes, sampled_at, created_at)
		VALUES (1, 'node-1', 'inst-1', 33112, 'java', 0, 0, '2026-08-23 16:00:00', '2026-08-23 16:00:00')`).Error)
	require.False(t, db.Migrator().HasColumn("process_metric_snapshots", "cpu_available"))
	require.False(t, db.Migrator().HasColumn("process_metric_snapshots", "rss_available"))
	closeCycle(t, db)

	for cycle := 1; cycle <= 3; cycle++ {
		db := openCycle(t, dbPath)
		require.NoError(t, AutoMigrate(db), "第 %d 次启动的迁移必须成功", cycle)

		require.True(t, db.Migrator().HasColumn("process_metric_snapshots", "cpu_available"),
			"第 %d 次启动后 cpu_available 必须存在", cycle)
		require.True(t, db.Migrator().HasColumn("process_metric_snapshots", "rss_available"),
			"第 %d 次启动后 rss_available 必须存在", cycle)

		var pid int32
		var cpuAvailable, rssAvailable int
		require.NoError(t, db.Raw(`SELECT pid, cpu_available, rss_available
			FROM process_metric_snapshots WHERE id = 1`).Row().Scan(&pid, &cpuAvailable, &rssAvailable))
		require.Equal(t, int32(33112), pid, "第 %d 次启动后旧行必须保留", cycle)
		require.Zero(t, cpuAvailable, "第 %d 次启动后旧行 CPU 必须保守按缺测", cycle)
		require.Zero(t, rssAvailable, "第 %d 次启动后旧行 RSS 必须保守按缺测", cycle)
		closeCycle(t, db)
	}
}
