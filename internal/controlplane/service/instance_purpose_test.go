package service

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/config"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestInstancePurposeFollowsDeploymentAndLabels(t *testing.T) {
	dev := &Deployment{Role: DevelopmentPlane}
	prod := &Deployment{Role: ProductionPlane}
	stage := model.Instance{Name: "prod-shadow", Tags: `["environment:test","namespace:test"]`}
	require.True(t, dev.accepts(&stage))
	require.False(t, dev.protects(&stage))
	require.False(t, prod.accepts(&stage))
	require.Equal(t, "test", deskEnvironment(&stage))
	stage.Name = "new-name"
	require.True(t, dev.accepts(&stage))
	live := model.Instance{Name: "test-shadow", Tags: `["environment:prod","namespace:prod"]`}
	require.True(t, prod.accepts(&live))
	require.True(t, prod.protects(&live))
	require.False(t, dev.accepts(&live))
	require.True(t, prod.protects(&model.Instance{}))
}

func TestLegacyEnvironmentSelectionMatchesSearch(t *testing.T) {
	db := newSearchTestDB(t)
	s := NewInstanceService(db, nil, nil)
	seedInst(t, db, "sample", 1, model.InstanceStatusRunning, model.InstanceRoleBackend, `["environment:test","namespace:test"]`, time.Now())
	options, e := s.FilterOptions(nil, InstanceSearchParams{})
	require.NoError(t, e)
	require.Equal(t, []string{"test"}, options.EnvOptions)
	var q InstanceSearchParams
	q.Env = "test"
	rows, n, e := s.SearchInstances(nil, q)
	require.NoError(t, e)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, n)
	listed, e := s.List(InstanceFilter{Env: "test"})
	require.NoError(t, e)
	require.Len(t, listed, 1)
}

func TestSimulationIsInstallationBound(t *testing.T) {
	s, _, _ := newDesk(t)
	require.NoError(t, s.db.AutoMigrate(&model.DeploymentPin{}))
	file := filepath.Join(t.TempDir(), "identity")
	_, e := PinDeployment(s.db, DevelopmentPlane, file, "", false)
	require.ErrorIs(t, e, ErrPlaneMismatch)
}

func TestSimulationBindingAndRouteGuards(t *testing.T) {
	s, _, _ := newDesk(t)
	require.NoError(t, s.db.AutoMigrate(&model.DeploymentPin{}))
	file := filepath.Join(t.TempDir(), "identity")
	id := uuid.NewString()
	other := uuid.NewString()
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id=?", 1).Update("uuid", id).Error)
	require.NoError(t, s.db.Model(&model.Instance{}).Where("id=?", 2).Update("uuid", other).Error)
	for _, ids := range [][]string{{id, id}, {id, uuid.NewString()}, {id, other}, {"wrong"}, {uuid.Nil.String()}} {
		_, e := PinDeployment(s.db, DevelopmentPlane, file, "", false, ids...)
		require.ErrorIs(t, e, ErrPlaneMismatch)
	}
	_, e := PinDeployment(s.db, ProductionPlane, file, "", true, id)
	require.ErrorIs(t, e, ErrPlaneMismatch)
	require.NoFileExists(t, file)
	d, e := PinDeployment(s.db, DevelopmentPlane, file, "", false, id)
	require.NoError(t, e)
	require.False(t, d.permits("prod"))
	svc := NewInstanceService(s.db, nil, nil)
	svc.SetDeployment(d)
	item, e := svc.GetByID(1)
	require.NoError(t, e)
	require.Equal(t, "simulation", item.Labels.Purpose)
	require.Equal(t, "prod", item.Labels.Namespace)
	require.False(t, d.protects(item))
	require.True(t, d.accepts(item))
	auth := &AuthzService{db: s.db, deployment: d}
	allowed, e := auth.deploymentAccess(1)
	require.NoError(t, e)
	require.True(t, allowed)
	item.UUID = uuid.NewString()
	require.False(t, d.accepts(item))
	require.True(t, d.protects(item))
	for _, tags := range [][]string{{"env:test"}, {"environment:prod", "namespace:prod", "purpose:simulation"}, {"environment:prod", "namespace:prod", "env:dev"}, {"env:prod", "namespace:prod"}} {
		_, e = svc.Update(1, UpdateInstanceFields{Tags: &tags})
		require.Error(t, e)
	}
	tags := []string{"environment:prod", "namespace:prod", "blue"}
	nextName := "alpha"
	changed, e := svc.Update(1, UpdateInstanceFields{Name: &nextName, Tags: &tags})
	require.NoError(t, e)
	require.Equal(t, "simulation", changed.Labels.Purpose)
	_, e = PinDeployment(s.db, DevelopmentPlane, file, "", false)
	require.ErrorIs(t, e, ErrPlaneMismatch)
	require.NoError(t, s.db.Delete(&model.Instance{}, 1).Error)
	_, e = PinDeployment(s.db, DevelopmentPlane, file, "", false, id)
	require.NoError(t, e)
}

func TestSimulationRequiresExplicitDevelopmentConfig(t *testing.T) {
	for _, role := range []string{"", "production", "development"} {
		id := uuid.NewString()
		cfg, e := config.ParseYAML([]byte("server:\n  deployment: " + role + "\n  dev_mode: true\n  simulated_prod_instances: [" + id + "]\n"))
		if role != "development" {
			require.Error(t, e)
			continue
		}
		require.NoError(t, e)
		require.Equal(t, []string{id}, cfg.Server.SimulatedProdInstances)
	}
}

func TestProtectedLabelsFailClosed(t *testing.T) {
	for _, raw := range []string{`["env:test","namespace:prod"]`, `["ENV:PROD"]`, `["env:dev","environment:prod"]`, `["namespace:prod","namespace:prod"]`, `["deployment:development"]`, `["env:prod"`} {
		i := &model.Instance{Tags: raw}
		for _, r := range []string{ProductionPlane, DevelopmentPlane} {
			d := &Deployment{Role: r}
			require.False(t, d.accepts(i))
			require.True(t, d.protects(i))
		}
		require.Empty(t, deskEnvironment(i))
	}
}

func TestStaleTagEditorCannotUndoBinding(t *testing.T) {
	desk, _, _ := newDesk(t)
	svc := NewInstanceService(desk.db, nil, nil)
	stale, e := svc.GetByID(2)
	require.NoError(t, e)
	require.NoError(t, desk.db.Model(&model.Instance{}).Where("id=?", 2).Update("tags", `["environment:test","namespace:test","blue"]`).Error)
	edit := []string{"other"}
	before := model.ParseTags(stale.Tags)
	_, e = svc.Update(stale.ID, UpdateInstanceFields{Tags: &edit, ExpectedTags: &before})
	require.ErrorIs(t, e, ErrInstanceTagsChanged)
	plan := &beaconPlan{assignments: []beaconPlanAssignment{{instanceID: stale.ID, tags: []string{"zone:blue"}}}}
	require.ErrorIs(t, applyTags(desk.db, plan, map[uint]*model.Instance{stale.ID: stale}, nil), ErrInstanceTagsChanged)
	res := svc.instanceUpdateQuery(stale, UpdateInstanceFields{Tags: &edit}).Updates(map[string]any{"tags": `["other"]`})
	require.NoError(t, res.Error)
	require.Zero(t, res.RowsAffected)
}

func TestSameRouteLegacyOnboarding(t *testing.T) {
	for _, env := range []string{"test", "prod"} {
		desk, _, _ := newDesk(t)
		id, role := uint(2), DevelopmentPlane
		if env == "prod" {
			id, role = 1, ProductionPlane
		}
		pinDesk(t, desk, role, "")
		require.NoError(t, desk.db.Model(&model.Instance{}).Where("id=?", id).Updates(map[string]any{"tags": `["env:` + env + `","platform:velocity"]`, "status": model.InstanceStatusStopped, "work_dir": "sample"}).Error)
		b := GuideBinding{NodeID: 1, Name: env + "-velocity", Environment: "dev", Platform: "velocity"}
		_, e := desk.BindGuide(t.Context(), 7, id, b)
		require.ErrorIs(t, e, ErrDeskBlocked)
		b.Environment = env
		progress, e := desk.BindGuide(t.Context(), 7, id, b)
		require.NoError(t, e)
		require.True(t, progress.Configured)
		_, e = desk.BindGuide(t.Context(), 7, id, b)
		require.ErrorIs(t, e, ErrDeskBlocked)
	}
}
