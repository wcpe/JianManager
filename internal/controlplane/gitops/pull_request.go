package gitops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

type ReviewInput struct {
	ExpectedHead string `json:"expectedHead"`
	ExpectedBase string `json:"expectedBase"`
	Number       int    `json:"number"`
	Title        string `json:"title"`
	Note         string `json:"note"`
}
type ReviewChange struct {
	Path   string `json:"path"`
	Before string `json:"before"`
	After  string `json:"after"`
}
type ReviewStatus struct {
	Number           int            `json:"number"`
	Head             string         `json:"head"`
	Base             string         `json:"base"`
	Branch           string         `json:"branch"`
	Target           string         `json:"target"`
	Changed          []ReviewChange `json:"changed"`
	Checks           int            `json:"checks"`
	Passing          int            `json:"passing"`
	Approved         bool           `json:"approved"`
	ChangesRequested bool           `json:"changesRequested"`
	Ready            bool           `json:"ready"`
	Observed         bool           `json:"observed"`
	Merged           string         `json:"merged,omitempty"`
}
type pullRef struct {
	Ref  string
	SHA  string
	Repo struct {
		FullName string `json:"full_name"`
	}
}
type githubPull struct {
	Number         int
	Head, Base     pullRef
	Draft, Merged  bool
	Mergeable      *bool
	MergeableState string `json:"mergeable_state"`
	State          string
	User           struct{ ID uint64 }
}
type githubReview struct {
	State  string
	Commit string `json:"commit_id"`
	User   struct{ ID uint64 }
}

var reviewEnv = regexp.MustCompile(`^JM_GITOPS_REVIEW_[1-9][0-9]*_[1-9][0-9]*$`)
var privateReviewData = regexp.MustCompile(`(?i)(?:\b[0-9]{1,3}(?:\.[0-9]{1,3}){3}\b|https?://|[\w.-]+@[\w.-]+\.|(?:^|[\s="'\x60])(?:[/\\]|[a-z]:[/\\])|(?:gh[pours]_|github_pat_|jmet_|jmat_)\w+)`)

func reviewText(s string) bool {
	return !privateReviewData.MatchString(s) && ValidateRemoteText(s) == nil
}

// Review operations use per-operator credentials. Do not fall back to the
// shared repository reader or branch writer when a user has not been paired.
func (r *remoteSession) pullCall(actor uint, method, relative string, body, out any) error {
	if r.svc.Mirror() {
		return ErrForbidden
	}
	if actor == 0 || !validRepo(r.src.Owner, r.src.Repo) {
		return ErrForbidden
	}
	token, e := resolve(fmt.Sprintf("JM_GITOPS_REVIEW_%d_%d", r.src.Revision, actor), reviewEnv)
	if e != nil {
		return e
	}
	if e = r.checkSource(); e != nil {
		return e
	}
	endpoint := "https://api.github.com/repos/" + r.src.Owner + "/" + r.src.Repo + relative
	if relative == "@viewer" {
		endpoint = "https://api.github.com/user"
	}
	var b bytes.Buffer
	if body != nil {
		if json.NewEncoder(&b).Encode(body) != nil {
			return ErrInvalidRequest
		}
	}
	ctx, cancel := context.WithTimeout(r.ctx, githubTimeout)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, method, endpoint, &b)
	if e != nil {
		return ErrInvalidRequest
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")
	client := *r.svc.github.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, e := client.Do(req)
	if e != nil {
		return transportError(e)
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 401 {
		return ErrForbidden
	}
	if res.StatusCode == 409 || res.StatusCode == 422 {
		return ErrRevisionConflict
	}
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return errUnavailable
	}
	if strings.Contains(res.Header.Get("Link"), `rel="next"`) {
		return ErrPayloadTooLarge
	}
	raw, e := io.ReadAll(io.LimitReader(res.Body, 2<<20+1))
	if e != nil || len(raw) > 2<<20 || json.Unmarshal(raw, out) != nil {
		return errInvalidResponse
	}
	return nil
}

func (r *remoteSession) reviewChanges(head, base RemoteRevision) ([]ReviewChange, error) {
	a, e := r.tree(base.Tree)
	if e != nil {
		return nil, e
	}
	b, e := r.tree(head.Tree)
	if e != nil {
		return nil, e
	}
	changed := map[string]bool{}
	for _, pair := range [][2]gitTreeIndex{{a, b}, {b, a}} {
		for name, item := range pair[0] {
			if item.Type == "tree" {
				continue
			}
			other := pair[1][name]
			if item.SHA == other.SHA && item.Mode == other.Mode {
				continue
			}
			if !ValidRemotePath(name) || !reviewText(name) || item.Type != "blob" || item.Mode != "100644" || !pair[0].regularPath(name) {
				return nil, ErrInvalidPath
			}
			changed[name] = true
		}
	}
	if len(changed) == 0 || len(changed) > 128 {
		return nil, ErrInvalidRequest
	}
	total := 0
	out := make([]ReviewChange, 0, len(changed))
	for name := range changed {
		var c ReviewChange
		c.Path = name
		for idx, tree := range []gitTreeIndex{a, b} {
			item, ok := tree[name]
			if !ok {
				continue
			}
			if item.Size == nil || *item.Size > maxRemoteFileSize {
				return nil, ErrPayloadTooLarge
			}
			total += int(*item.Size)
			if total > maxRemoteBytes {
				return nil, ErrPayloadTooLarge
			}
			v, e := r.blob(item)
			if e != nil || !reviewText(v) {
				return nil, ErrInvalidReference
			}
			if idx == 0 {
				c.Before = v
			} else {
				c.After = v
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}
func (r *remoteSession) reviewChecks(actor uint, pr githubPull, d *ReviewStatus) error {
	var reviews []githubReview
	if e := r.pullCall(actor, "GET", fmt.Sprintf("/pulls/%d/reviews?per_page=100", pr.Number), nil, &reviews); e != nil {
		return e
	}
	last := map[uint64]githubReview{}
	for _, item := range reviews {
		if item.User.ID == 0 || item.User.ID == pr.User.ID || item.State == "COMMENTED" || item.State == "PENDING" {
			continue
		}
		last[item.User.ID] = item
	}
	for _, v := range last {
		if v.State == "APPROVED" && v.Commit == d.Head {
			d.Approved = true
		}
		if v.State == "CHANGES_REQUESTED" {
			d.ChangesRequested = true
		}
	}
	var runs struct {
		Total  int `json:"total_count"`
		Checks []struct {
			Head               string `json:"head_sha"`
			Status, Conclusion string
		} `json:"check_runs"`
	}
	if e := r.pullCall(actor, "GET", "/commits/"+d.Head+"/check-runs?per_page=100", nil, &runs); e != nil {
		return e
	}
	if runs.Total != len(runs.Checks) {
		return errInvalidResponse
	}
	var passed bool
	for _, check := range runs.Checks {
		if check.Head != d.Head {
			return ErrSourceChanged
		}
		d.Checks++
		if check.Status == "completed" && (check.Conclusion == "success" || check.Conclusion == "skipped") {
			d.Passing++
			if check.Conclusion == "success" {
				passed = true
			}
		}
	}
	// Commit statuses and check runs are independent GitHub APIs.
	var statuses struct {
		SHA      string
		Total    int `json:"total_count"`
		Statuses []struct{ State string }
	}
	if e := r.pullCall(actor, "GET", "/commits/"+d.Head+"/status?per_page=100", nil, &statuses); e != nil {
		return e
	}
	if statuses.SHA != d.Head || statuses.Total != len(statuses.Statuses) {
		return errInvalidResponse
	}
	for _, c := range statuses.Statuses {
		d.Checks++
		if c.State == "success" {
			d.Passing++
			passed = true
		}
	}
	d.Ready = passed && pr.State == "open" && !pr.Draft && pr.User.ID != 0 && pr.Mergeable != nil && *pr.Mergeable && pr.MergeableState == "clean" && d.Checks == d.Passing && d.Approved && !d.ChangesRequested
	return nil
}
func (s *WorkspaceService) Review(ctx context.Context, actor, id uint, action string, in ReviewInput) (ReviewStatus, error) {
	var out ReviewStatus
	w, src, e := s.boundWorkspace(ctx, id, actor)
	if e != nil {
		return out, e
	}
	if w.BranchPending || w.State != "ready" || !validBranch(w.Branch) || strings.EqualFold(w.Branch, src.Branch) || w.HeadCommit != w.BaseCommit || w.HeadCommit != in.ExpectedHead || src.State != "ready" {
		return out, ErrRevisionConflict
	}
	if action != "read" && (in.ExpectedBase != src.Commit || len(in.Note) > 2000 || len(in.Title) > 160 || !reviewText(in.Title) || !reviewText(in.Note)) {
		return out, ErrInvalidRequest
	}
	return withRemote(ctx, s.remote, *src, func(r *remoteSession) (ReviewStatus, error) {
		r.trackObservation = true
		base, _, e := r.branch(src.Branch)
		if e != nil || base.Commit != src.Commit || base.Tree != src.Tree {
			return out, ErrSourceChanged
		}
		head, _, e := r.branch(w.Branch)
		if e != nil || head.Commit != w.HeadCommit || head.Tree != w.HeadTree {
			return out, ErrRevisionConflict
		}
		// Only compare descendants. Two unrelated tips could display changes
		// that would not be part of the actual pull request.
		var comparison struct {
			Status    string
			MergeBase struct{ SHA string } `json:"merge_base_commit"`
		}
		if e = r.pullCall(actor, "GET", "/compare/"+base.Commit+"..."+head.Commit+"?per_page=1", nil, &comparison); e != nil {
			return out, e
		}
		if comparison.Status != "ahead" || comparison.MergeBase.SHA != base.Commit {
			return out, ErrRevisionConflict
		}
		d := ReviewStatus{Head: head.Commit, Base: base.Commit, Branch: w.Branch, Target: src.Branch}
		if d.Changed, e = r.reviewChanges(head, base); e != nil {
			return out, e
		}
		var prs []githubPull
		q := url.Values{"state": {"open"}, "base": {src.Branch}, "head": {src.Owner + ":" + w.Branch}, "per_page": {"100"}}
		if e = r.pullCall(actor, "GET", "/pulls?"+q.Encode(), nil, &prs); e != nil {
			return out, e
		}
		if action == "create" && len(prs) > 0 {
			return out, ErrRevisionConflict
		}
		if len(prs) == 0 {
			if action == "read" {
				return d, nil
			}
			if action != "create" || in.Number != 0 || strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Note) == "" {
				return out, ErrInvalidRequest
			}
			var created githubPull
			if e = r.pullCall(actor, "POST", "/pulls", map[string]any{"base": src.Branch, "head": w.Branch, "title": in.Title, "body": in.Note}, &created); e != nil {
				return out, e
			}
			prs = append(prs, created)
		}
		if len(prs) != 1 {
			return out, ErrRevisionConflict
		}
		pr := prs[0]
		if pr.Number < 1 {
			return out, errInvalidResponse
		}
		if action != "create" {
			var detail githubPull
			if e = r.pullCall(actor, "GET", fmt.Sprintf("/pulls/%d", pr.Number), nil, &detail); e != nil {
				return out, e
			}
			if detail.Number != pr.Number {
				return out, ErrSourceChanged
			}
			pr = detail
		}
		repo := src.Owner + "/" + src.Repo
		if pr.Number < 1 || !strings.EqualFold(pr.Base.Repo.FullName, repo) || !strings.EqualFold(pr.Head.Repo.FullName, repo) || pr.Head.Ref != w.Branch || pr.Head.SHA != d.Head || pr.Base.Ref != src.Branch || pr.Base.SHA != d.Base || pr.State != "open" {
			return out, ErrSourceChanged
		}
		d.Number = pr.Number
		if action == "create" {
			return d, nil
		}
		if e = r.reviewChecks(actor, pr, &d); e != nil {
			return out, e
		}
		if action == "read" {
			return d, nil
		}
		if in.Number != pr.Number {
			return out, ErrRevisionConflict
		}
		prefix := fmt.Sprintf("/pulls/%d", pr.Number)
		switch action {
		case "approve", "request-changes":
			var viewer struct{ ID uint64 }
			if e = r.pullCall(actor, "GET", "@viewer", nil, &viewer); e != nil {
				return out, e
			}
			if viewer.ID == 0 || pr.User.ID == 0 || viewer.ID == pr.User.ID || pr.Draft || strings.TrimSpace(in.Note) == "" {
				return out, ErrForbidden
			}
			event := "APPROVE"
			if action == "request-changes" {
				event = "REQUEST_CHANGES"
			}
			var reply githubReview
			if e = r.pullCall(actor, "POST", prefix+"/reviews", map[string]string{"commit_id": d.Head, "event": event, "body": in.Note}, &reply); e != nil {
				return out, e
			}
			if reply.Commit != d.Head || reply.User.ID != viewer.ID || reply.State != map[string]string{"approve": "APPROVED", "request-changes": "CHANGES_REQUESTED"}[action] {
				return out, errInvalidResponse
			}
			d.Ready = false
		case "merge":
			if !d.Ready {
				return out, ErrForbidden
			}
			b, _, err := r.branch(src.Branch)
			if err != nil || b != base {
				return out, ErrSourceChanged
			}
			var reply struct {
				Merged bool
				SHA    string
			}
			if e = r.pullCall(actor, "PUT", prefix+"/merge", map[string]string{"sha": d.Head, "merge_method": "squash"}, &reply); e != nil {
				return out, e
			}
			if !reply.Merged || !objectID.MatchString(reply.SHA) {
				return out, ErrRevisionConflict
			}
			d.Merged = reply.SHA
			d.Ready = false
			r.trackObservation = false
			seen, _, readErr := r.branch(src.Branch)
			d.Observed = readErr == nil && seen.Commit == reply.SHA
			// A merge may have succeeded even if the next read fails. Return
			// the provider receipt and queue independent source synchronization.
			_ = r.svc.Sync(r.ctx)
		default:
			return out, ErrInvalidRequest
		}
		return d, nil
	})
}
