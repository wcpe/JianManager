package gitops

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/internal/controlplane/model"
)

func TestReviewRequiresCleanBranchAndIndependentCheck(t *testing.T) {
	ctx := t.Context()
	svc, g := workspaceProvider(t)
	require.NoError(t, svc.db.Model(&model.GitOpsSource{}).Where("id = ?", 1).Update("branch", "main").Error)
	head := g.advance("dev", map[string]string{"server.properties": "motd=update"})
	w, e := svc.CreateWorkspace(ctx, 23, 1, "dev")
	require.NoError(t, e)
	in := ReviewInput{ExpectedHead: head, ExpectedBase: remoteBase, Number: 9}
	t.Setenv("JM_GITOPS_REVIEW_7_23", "")
	_, e = svc.Review(ctx, 23, w.ID, "read", in)
	require.ErrorIs(t, e, ErrReferenceUnavailable)
	t.Setenv("JM_GITOPS_REVIEW_7_23", "review-fixture")
	upstream := svc.remote.github.client()
	reviewer := 1
	check := "pending"
	mutations := 0
	client := &http.Client{Transport: mockTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer review-fixture" {
			return upstream.Transport.RoundTrip(r)
		}
		require.Equal(t, "api.github.com", r.URL.Host)
		pr := fmt.Sprintf(`{"number":9,"state":"open","mergeable":true,"mergeable_state":"clean","user":{"id":1},"head":{"ref":"dev","sha":%q,"repo":{"full_name":"team/config"}},"base":{"ref":"main","sha":%q,"repo":{"full_name":"team/config"}}}`, head, remoteBase)
		if r.Method != "GET" {
			mutations++
		}
		switch strings.TrimPrefix(r.URL.Path, "/repos/team/config") {
		case "/compare/" + remoteBase + "..." + head:
			return response(200, fmt.Sprintf(`{"status":"ahead","merge_base_commit":{"sha":%q}}`, remoteBase)), nil
		case "/pulls":
			return response(200, "["+pr+"]"), nil
		case "/pulls/9":
			return response(200, pr), nil
		case "/pulls/9/reviews":
			return response(200, fmt.Sprintf(`[{"state":"APPROVED","user":{"id":%d},"commit_id":%q}]`, reviewer, head)), nil
		case "/commits/" + head + "/check-runs":
			return response(200, fmt.Sprintf(`{"total_count":1,"check_runs":[{"head_sha":%q,"status":"completed","conclusion":"success"}]}`, head)), nil
		case "/commits/" + head + "/status":
			return response(200, fmt.Sprintf(`{"sha":%q,"total_count":1,"statuses":[{"state":%q}]}`, head, check)), nil
		case "/user":
			return response(200, `{"id":1}`), nil
		case "/pulls/9/merge":
			var body map[string]string
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, map[string]string{"merge_method": "squash", "sha": head}, body)
			require.Equal(t, "PUT", r.Method)
			g.heads["main"] = head
			return response(200, fmt.Sprintf(`{"merged":true,"sha":%q}`, head)), nil
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}
	svc.remote.github.client = func() *http.Client { return client }
	out, e := svc.Review(ctx, 23, w.ID, "read", in)
	require.NoError(t, e)
	require.Len(t, out.Changed, 1)
	require.False(t, out.Approved)
	require.False(t, out.Ready)
	in.Note = "reviewed changes"
	_, e = svc.Review(ctx, 23, w.ID, "approve", in)
	require.ErrorIs(t, e, ErrForbidden)
	reviewer = 2
	_, e = svc.Review(ctx, 23, w.ID, "merge", in)
	require.ErrorIs(t, e, ErrForbidden)
	check = "success"
	in.ExpectedHead = remoteRoot
	_, e = svc.Review(ctx, 23, w.ID, "merge", in)
	require.ErrorIs(t, e, ErrRevisionConflict)
	require.Zero(t, mutations)
	in.ExpectedHead = head
	out, e = svc.Review(ctx, 23, w.ID, "merge", in)
	require.NoError(t, e)
	require.Equal(t, head, out.Merged)
	require.True(t, out.Observed)
	require.Equal(t, 1, mutations)
	require.Eventually(t, func() bool { v, err := svc.remote.Source(ctx); return err == nil && v.Commit == head }, time.Second, 5*time.Millisecond)
}

func TestReviewRejectsIdentifyingText(t *testing.T) {
	for _, s := range []string{"local " + string('/') + "example", strings.Join([]string{"user", "example.test"}, "@"), "https:" + "//example.test", "node 192.0.2.1"} {
		require.False(t, reviewText(s))
	}
}
