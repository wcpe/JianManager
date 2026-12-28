package memdb

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestIndependentPoolsAndCleanup(t *testing.T) {
	var first *sql.DB
	t.Run("两个库可使用相同的表名和主键", func(t *testing.T) {
		for i := 1; i <= 2; i++ {
			db := Open(t)
			pool, err := db.DB()
			require.NoError(t, err)
			if i == 1 {
				first = pool
			}
			require.NoError(t, db.Exec("CREATE TABLE records (id INTEGER PRIMARY KEY, value INTEGER)").Error)
			require.NoError(t, db.Exec("INSERT INTO records VALUES (1, ?)", i).Error)
			// 占住首连接，强制查询通过同库的另一条连接读取。
			conn, err := pool.Conn(t.Context())
			require.NoError(t, err)
			var value int
			err = pool.QueryRowContext(t.Context(), "SELECT value FROM records WHERE id=1").Scan(&value)
			require.NoError(t, conn.Close())
			require.NoError(t, err)
			require.Equal(t, i, value)
		}
		var original int
		require.NoError(t, first.QueryRow("SELECT value FROM records WHERE id=1").Scan(&original))
		require.Equal(t, 1, original)
	})
	require.NotNil(t, first)
	require.Error(t, first.Ping())
}
