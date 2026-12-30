package topology

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// RuntimeSnapshot 仅接收运行状态与代理连线，不转发运行地址和节点元数据。
type RuntimeSnapshot struct {
	Namespace string        `json:"namespace"`
	Nodes     []RuntimeNode `json:"nodes"`
	Edges     []RuntimeEdge `json:"edges"`
}
type RuntimeNode struct {
	ServerID       string `json:"serverId"`
	Role           string `json:"role"`
	Status         string `json:"status"`
	Group          string `json:"group"`
	Zone           string `json:"zone"`
	IdentityStatus string `json:"identityStatus"`
}
type RuntimeEdge struct {
	Source string `json:"source"`
	Target string `json:"target"`
}

func (c *Client) Runtime(ctx context.Context, namespace string) (RuntimeSnapshot, error) {
	if !validCode(namespace) {
		return RuntimeSnapshot{}, ErrRejected
	}
	data, err := c.request(ctx, http.MethodGet, "/admin/v1/topology?namespace="+url.QueryEscape(namespace), nil)
	if err != nil {
		return RuntimeSnapshot{}, err
	}
	var out RuntimeSnapshot
	if json.Unmarshal(data, &out) != nil || out.Namespace != namespace || out.Nodes == nil || out.Edges == nil {
		return RuntimeSnapshot{}, ErrDrift
	}
	seen := map[string]string{}
	for _, n := range out.Nodes {
		if !validCode(n.ServerID) || seen[n.ServerID] != "" || (n.Role != "bungee" && n.Role != "bukkit") || (n.Status != "online" && n.Status != "degraded") {
			return RuntimeSnapshot{}, ErrDrift
		}
		seen[n.ServerID] = n.Role
	}
	for _, e := range out.Edges {
		if seen[e.Source] != "bungee" || seen[e.Target] != "bukkit" {
			return RuntimeSnapshot{}, ErrDrift
		}
	}
	return out, nil
}
