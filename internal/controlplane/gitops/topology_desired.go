package gitops

import (
	"context"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

// DesiredTopology 只读已同步的提交。尚未发布的修改也要可见，不能回退成上次发布的副本。
func (s *ManifestService) DesiredTopology(ctx context.Context, ns string) (topology.Manifest, string, error) {
	var empty topology.Manifest
	if s == nil || s.remote == nil || !importSegment(ns) {
		return empty, "", ErrSourceUnavailable
	}
	src, err := s.remote.Source(ctx)
	if err != nil || src == nil || !src.Enabled || src.State != "ready" || !manifestObjectPattern.MatchString(src.Commit) {
		return empty, "", ErrSourceUnavailable
	}
	prefix := "environments/" + ns + "/"
	files, err := s.remote.ReadRemoteFiles(ctx, *src, src.Commit, src.Tree, func(p string) bool {
		return strings.HasPrefix(p, prefix) && (IsTopologyPath(p) || p == prefix+"base/entry.yaml" || strings.HasPrefix(p, prefix+"instances/") && strings.HasSuffix(p, "/instance.yaml"))
	})
	if err != nil {
		return empty, "", err
	}
	m, item, err := topologyFromFiles(files, ns)
	if err != nil || item.Path != prefix+"topology.yaml" || validateTopologyLobby(m, files) != nil {
		return empty, "", ErrTopologyInvalid
	}
	items := make([]model.ReleaseManifestItem, 0, len(m.Spec.Servers))
	for _, srv := range m.Spec.Servers {
		path := prefix + "instances/" + srv.InstanceRef + "/instance.yaml"
		body, ok := files[path]
		if !ok {
			return empty, "", ErrTopologyInvalid
		}
		items = append(items, model.ReleaseManifestItem{Kind: "instance_identity", Source: "git", Path: path, Digest: ManifestDigest([]byte(body))})
	}
	if err = validateTopologyInstances(m, files, items); err != nil {
		return empty, "", err
	}
	head, err := s.remote.Source(ctx)
	if err != nil || head == nil || !head.Enabled || head.Revision != src.Revision || head.Commit != src.Commit || head.Tree != src.Tree {
		return empty, "", ErrInputChanged
	}
	return m, src.Commit, nil
}
