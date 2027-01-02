package service

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestTestLeaseRecoveryBoundToOriginalTask(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	in := TestLeaseInput{ID: 1, RecoveryKey: strings.Repeat("af", 32)}
	old, err := s.Manage(ctx, p, "acquire", in)
	require.NoError(t, err)
	in.LeaseID = old.LeaseID
	for _, change := range []func(*TestLeaseInput){
		func(v *TestLeaseInput) { v.ID = 2 },
		func(v *TestLeaseInput) { v.NamespaceWide = true },
		func(v *TestLeaseInput) { v.RecoveryKey = "" },
		func(v *TestLeaseInput) { v.RecoveryKey = strings.Repeat("ca", 32) },
	} {
		other := in
		change(&other)
		_, err = s.Manage(ctx, p, "recover", other)
		require.ErrorIs(t, err, ErrTestLeaseLost)
	}
	other := *p
	other.TokenID++
	_, err = s.Manage(ctx, &other, "recover", in)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	claim, err := s.Begin(ctx, p, AgentActionInstanceStop, []uint{1}, old.Key)
	require.NoError(t, err)
	_, err = s.Manage(ctx, p, "recover", in)
	claim.Done()
	require.ErrorIs(t, err, ErrTestLeaseBusy)
	now = now.Add(10 * time.Second)
	next, err := s.Manage(ctx, p, "recover", in)
	require.NoError(t, err)
	require.Equal(t, int64(1790), next.RemainingSeconds)
	var slot model.TestZoneLease
	require.NoError(t, s.db.Where("lease_id = ?", next.LeaseID).First(&slot).Error)
	require.Empty(t, slot.RecoveryHash)
	for action, id := range map[string]string{"recover_from": old.LeaseID, "recover": next.LeaseID} {
		var event model.TestLeaseEvent
		require.NoError(t, s.db.Where("action = ? AND lease_id = ?", action, id).First(&event).Error)
		require.Equal(t, p.TokenID, event.TokenID)
	}

	_, err = s.claim(ctx, p, AgentActionInstanceStop, []uint{1}, "", old.LeaseID)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	_, err = s.Begin(ctx, p, AgentActionInstanceStop, []uint{1}, old.Key)
	require.ErrorIs(t, err, ErrTestLeaseLost)
	c, err := s.Begin(ctx, p, AgentActionInstanceStop, []uint{1}, next.Key)
	require.NoError(t, err)
	c.Done()
}

func TestTestLeaseRecoveryRejectsStaleAndLegacy(t *testing.T) {
	for _, mode := range []string{"expired", "handoff", "released", "revoked", "legacy", "token_revoked", "scope_reduced"} {
		t.Run(mode, func(t *testing.T) {
			s, p := newTestLeaseDB(t)
			ctx := context.Background()
			now := time.Now().UTC()
			s.now = func() time.Time { return now }
			proof := strings.Repeat("ab", 32)
			in := TestLeaseInput{ID: 1, RecoveryKey: proof, NamespaceWide: true}
			if mode == "legacy" {
				in.RecoveryKey = ""
			}
			old, err := s.Manage(ctx, p, "acquire", in)
			require.NoError(t, err)
			want := ErrTestLeaseLost
			switch mode {
			case "expired":
				now = *old.ExpiresAt
			case "handoff", "released":
				_, err = s.Manage(ctx, p, "release", TestLeaseInput{ID: 1, NamespaceWide: true, Key: old.Key})
				require.NoError(t, err)
				if mode == "handoff" {
					_, err = s.Manage(ctx, p, "acquire", in)
					require.NoError(t, err)
				}
			case "revoked":
				require.NoError(t, s.Revoke(ctx, 9, "dev", old.LeaseID))
			case "token_revoked":
				require.NoError(t, NewAgentTokenService(s.db).Revoke(p.TokenID))
				want = ErrAgentForbidden
			case "scope_reduced":
				require.NoError(t, s.db.Model(&model.AgentToken{}).Where("id = ?", p.TokenID).Updates(map[string]any{"scoped_node_ids": "[]", "scoped_instance_ids": "[1]"}).Error)
				want = ErrAgentForbidden
			}
			in.LeaseID = old.LeaseID
			in.RecoveryKey = proof
			_, err = s.Manage(ctx, p, "recover", in)
			require.ErrorIs(t, err, want)
			var count int64
			require.NoError(t, s.db.Model(&model.TestLeaseEvent{}).Where("action = ? AND lease_id = ?", "recover_denied", old.LeaseID).Count(&count).Error)
			require.Equal(t, int64(1), count)
		})
	}
}

func TestTestLeaseRecoveryWaitIncludesInFlight(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	s.now = func() time.Time { return now }
	old, err := s.Manage(ctx, p, "acquire", TestLeaseInput{ID: 1, TTLSeconds: 60})
	require.NoError(t, err)
	claim, err := s.Begin(ctx, p, AgentActionInstanceStop, []uint{1}, old.Key)
	require.NoError(t, err)
	defer claim.Done()
	now = now.Add(61*time.Second + 500*time.Millisecond)
	status, err := s.Manage(ctx, p, "status", TestLeaseInput{ID: 1})
	require.NoError(t, err)
	require.True(t, status.InFlight)
	require.Equal(t, int64(539), status.RemainingSeconds)
	require.Equal(t, "/api/v1/gitops/test-leases/"+old.LeaseID+"/revoke", status.AdminRevokePath)
}

func TestTestLeaseRecoveryConcurrent(t *testing.T) {
	s, p := newTestLeaseDB(t)
	ctx := context.Background()
	in := TestLeaseInput{ID: 1, RecoveryKey: strings.Repeat("ba", 32)}
	old, err := s.Manage(ctx, p, "acquire", in)
	require.NoError(t, err)
	in.LeaseID = old.LeaseID
	results := make(chan error, 2)
	for range 2 {
		go func() { _, err := NewTestLeaseService(s.db).Manage(ctx, p, "recover", in); results <- err }()
	}
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	require.NoError(t, a)
	require.ErrorIs(t, b, ErrTestLeaseLost)
}

func TestTestLeaseRecoveryMigrationRestarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lease.db")
	for i := range 3 {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		if i == 0 {
			require.NoError(t, db.AutoMigrate(&model.TestZoneLease{}))
			require.NoError(t, db.Migrator().DropColumn(&model.TestZoneLease{}, "RecoveryHash"))
			require.NoError(t, db.Exec("INSERT INTO test_zone_leases (namespace,zone,lease_id,key_hash,token_id,expires_at,released) VALUES (?,?,?,?,?,?,?)", "dev", "one", "old", "digest", 1, time.Now().Add(time.Hour), false).Error)
		}
		require.NoError(t, db.AutoMigrate(&model.TestZoneLease{}))
		var row model.TestZoneLease
		require.NoError(t, db.First(&row).Error)
		require.Equal(t, "digest", row.KeyHash)
		require.Equal(t, "old", row.LeaseID)
		if i == 0 {
			require.Empty(t, row.RecoveryHash)
			require.NoError(t, db.Model(&row).Update("recovery_hash", "bound").Error)
		} else {
			require.Equal(t, "bound", row.RecoveryHash)
		}
		sqlDB, err := db.DB()
		require.NoError(t, err)
		require.NoError(t, sqlDB.Close())
	}
}
