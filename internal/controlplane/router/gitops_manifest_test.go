package router

import (
	"net/http"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/gitops"
	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestGitOpsManifestRoutesPermissionsAndSensitiveFields(t *testing.T) {
	db := setupTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.ReleaseManifest{}, &model.ReleaseManifestItem{}, &model.ReleaseManifestTargetSnapshot{}, &model.ReleaseManifestVerification{}, &model.ReleaseManifestSupersession{}, &model.ReleaseArtifactLock{}))
	require.NoError(t, db.Create(&model.ReleaseManifest{Revision: 2, SourceCommit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SourceTree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", Environment: "prod", ArtifactLockID: "lock-1", ConfigDigest: "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc", ArtifactLockDigest: "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", TargetSnapshotDigest: "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee", Digest: "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff", State: gitops.ManifestStateCandidate, CreatedBy: 7}).Error)
	require.NoError(t, db.Create(&model.ReleaseManifestTargetSnapshot{ManifestID: 1, TargetID: 42, InstanceRevision: 1, Status: "RUNNING", Online: true, Authorized: true, CapabilitiesDigest: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", SnapshotDigest: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", DriftState: "unknown"}).Error)
	r := gin.New()
	access := &service.UserAccess{UserID: 7, Nodes: map[string]struct{}{}}
	group := r.Group("/api/v1", func(c *gin.Context) {
		c.Set(middleware.CtxUserID, access.UserID)
		c.Set(middleware.CtxAccess, access)
		c.Next()
	})
	registerGitOpsManifest(group, gitops.NewManifestService(db, nil, nil), service.NewAuthzService(db), nil)
	path := "/api/v1/gitops/manifests/1"
	require.Equal(t, http.StatusForbidden, makeRequest(r, http.MethodGet, path, nil, "").Code)
	access.Nodes["workspace.read"] = struct{}{}
	require.Equal(t, http.StatusForbidden, makeRequest(r, http.MethodGet, path, nil, "").Code)
	access.Nodes["release.read"] = struct{}{}
	access.IsPlatformAdmin = true
	resp := makeRequest(r, http.MethodGet, path, nil, "")
	require.Equal(t, http.StatusOK, resp.Code, resp.Body.String())
	require.NotContains(t, resp.Body.String(), "fixture-secret")
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	require.Contains(t, resp.Body.String(), `"total":1`)
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests/1/items", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	access.UserID = 8
	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests", nil, "")
	require.Equal(t, http.StatusOK, resp.Code)
	require.Contains(t, resp.Body.String(), `"total":0`)
	require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, path, nil, "").Code)
	require.Equal(t, http.StatusNotFound, makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests/1/items", nil, "").Code)

	resp = makeRequest(r, http.MethodGet, "/api/v1/gitops/manifests?unknown=x", nil, "")
	require.Equal(t, http.StatusBadRequest, resp.Code)

}
