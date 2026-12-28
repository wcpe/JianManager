package service

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestInstanceUpdatePorts(t *testing.T) {
	s, target := newInstanceRoleDB(t)
	port, zero := 20034, 0
	fields := UpdateInstanceFields{ServerPort: &port, QueryPort: &port}
	got, err := s.Update(target.ID, fields)
	require.NoError(t, err)
	require.Equal(t, port, got.ServerPort)
	require.Equal(t, port, got.QueryPort)
	require.Equal(t, target.UUID, got.UUID)
	got, err = s.Update(target.ID, UpdateInstanceFields{QueryPort: &zero})
	require.NoError(t, err)
	require.Equal(t, port, got.ServerPort)
	require.Zero(t, got.QueryPort)
	for _, v := range []int{-1, 65536, 0} {
		_, err = s.Update(target.ID, UpdateInstanceFields{ServerPort: &v})
		require.ErrorIs(t, err, ErrInvalidInstancePort)
		if v != 0 {
			_, err = s.Update(target.ID, UpdateInstanceFields{QueryPort: &v})
			require.ErrorIs(t, err, ErrInvalidInstancePort)
		}
	}
	newName := "must-not-write"
	for _, state := range []map[string]any{
		{"status": "RUNNING"}, {"status": "STOPPED", "runtime_drift_pid": 33}, {"runtime_drift_pid": 0, "p_id": 42},
	} {
		require.NoError(t, s.db.Model(target).Updates(state).Error)
		_, err = s.Update(target.ID, UpdateInstanceFields{Name: &newName, ServerPort: &port})
		require.ErrorIs(t, err, ErrInstancePortBusy)
	}
	got, err = s.GetByID(target.ID)
	require.NoError(t, err)
	require.NotEqual(t, newName, got.Name)
}

func TestInstanceUpdatePortConflicts(t *testing.T) {
	s, target := newInstanceRoleDB(t)
	other := mkInstance("other", target.NodeID, AllocatedPorts{ServerPort: 20021, QueryPort: 20022, ProbePort: 29941})
	require.NoError(t, s.db.Create(other).Error)
	require.NoError(t, s.db.Model(target).Updates(map[string]any{"probe_port": 29940, "rcon_port": 25575}).Error)
	for _, port := range []int{20021, 20022, 29941, 29940, 25575} {
		_, err := s.Update(target.ID, UpdateInstanceFields{ServerPort: &port})
		require.ErrorIs(t, err, ErrInstancePortConflict)
		_, err = s.Update(target.ID, UpdateInstanceFields{QueryPort: &port})
		require.ErrorIs(t, err, ErrInstancePortConflict)
	}
	require.NoError(t, s.db.Model(other).Update("node_id", target.NodeID+1).Error)
	_, err := s.Update(target.ID, UpdateInstanceFields{ServerPort: &other.ServerPort})
	require.NoError(t, err)
}

func TestInstanceUpdatePortConcurrent(t *testing.T) {
	s, a := newInstanceRoleDB(t)
	b := mkInstance("other", a.NodeID, AllocatedPorts{})
	require.NoError(t, s.db.Create(b).Error)
	db, err := s.db.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []uint{a.ID, b.ID} {
		wg.Add(1)
		go func(id uint) {
			defer wg.Done()
			port := 20021
			_, err := s.Update(id, UpdateInstanceFields{ServerPort: &port})
			results <- err
		}(id)
	}
	wg.Wait()
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrInstancePortConflict)
}
