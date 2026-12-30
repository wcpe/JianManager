package gitops

import (
	"path"
	"strings"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/topology"
)

// BeaconTopologyKind 标识清单中唯一的环境级拓扑声明。
const BeaconTopologyKind = "beacon_topology"

// IsTopologyPath returns whether a GitOps file is a Beacon topology document.
// The check is intentionally filename based so ordinary server configuration
// files are not parsed as topology. GitOps still decides which environment
// directory the file came from.
func IsTopologyPath(name string) bool {
	base := strings.ToLower(path.Base(strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")))
	switch base {
	case "topology.yaml", "topology.yml", "beacon-topology.yaml", "beacon-topology.yml":
		return true
	default:
		return false
	}
}

// ValidateTopologyDocument validates one declarative topology file and binds
// its namespace/environment to the GitOps environment. Runtime endpoints,
// credentials and health fields remain outside this document.
func ValidateTopologyDocument(name, text, environment string) error {
	if !IsTopologyPath(name) {
		return nil
	}
	_, err := parseTopology(text, environment)
	return err
}

func parseTopology(text, environment string) (topology.Manifest, error) {
	declaration, err := topology.ParseYAML([]byte(text))
	if err != nil || (environment != "" && (declaration.Metadata.Environment != environment || declaration.Metadata.Namespace != environment)) {
		return topology.Manifest{}, ErrTopologyInvalid
	}
	return declaration, nil
}

// ValidateTopologyDocuments accepts zero or one declaration per environment.
func ValidateTopologyDocuments(files map[string]string, environment string) error {
	_, _, err := topologyFromFiles(files, environment)
	return err
}

func topologyFromFiles(files map[string]string, environment string) (topology.Manifest, model.ReleaseManifestItem, error) {
	var manifest topology.Manifest
	var item model.ReleaseManifestItem
	for name, text := range files {
		if !IsTopologyPath(name) {
			continue
		}
		if item.Kind != "" {
			return topology.Manifest{}, model.ReleaseManifestItem{}, ErrTopologyInvalid
		}
		parsed, err := parseTopology(text, environment)
		if err != nil {
			return topology.Manifest{}, model.ReleaseManifestItem{}, err
		}
		if parsed.Spec.Source.Path != "" && parsed.Spec.Source.Path != name {
			return topology.Manifest{}, model.ReleaseManifestItem{}, ErrTopologyInvalid
		}
		digest, err := parsed.CanonicalDigest()
		if err != nil {
			return topology.Manifest{}, model.ReleaseManifestItem{}, ErrTopologyInvalid
		}
		manifest = parsed
		item = model.ReleaseManifestItem{Kind: BeaconTopologyKind, Path: name, Digest: digest, Source: "git"}
	}
	return manifest, item, nil
}
