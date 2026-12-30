package topology

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
)

// ServingSnapshot 只在管理端点读取。业务数据未知一律不可作为安全停服证明。
type ServingSnapshot struct {
	Namespace        string `json:"namespace"`
	NamespaceID      uint   `json:"namespaceId"`
	ServerID         string `json:"serverId"`
	RunID            string `json:"runId"`
	OperationID      string `json:"operationId"`
	Sequence         uint64 `json:"sequence"`
	State            string `json:"state"`
	Draining         bool   `json:"draining"`
	Fresh            bool   `json:"fresh"`
	Ready            bool   `json:"ready"`
	AdmissionsClosed bool   `json:"admissionsClosed"`
	Players          int    `json:"players"`
	ActiveRooms      int    `json:"activeRooms"`
	Reservations     int    `json:"reservations"`
	PendingWrites    int    `json:"pendingWrites"`
	SafeToStop       bool   `json:"safeToStop"`
	ObservedAtMs     int64  `json:"observedAtMs"`
}

type ServingIntent struct {
	Namespace     string `json:"namespace"`
	ServerID      string `json:"serverId"`
	OperationID   string `json:"operationId"`
	ExpectedRunID string `json:"expectedRunId"`
	Reason        string `json:"reason"`
}

const ServingLifetime = 10 * time.Second

func servingUUID(s string) bool {
	return len(s) == 36 && s != uuid.Nil.String() && uuid.Validate(s) == nil
}

// ValidAt 不允许旧缓存、未来样本或默认零值放行。
func (v ServingSnapshot) ValidAt(now time.Time) bool {
	return v.Fresh && v.Sequence > 0 && servingUUID(v.RunID) && v.ObservedAtMs <= now.UnixMilli() &&
		v.ObservedAtMs > now.Add(-ServingLifetime).UnixMilli()
}

func (v ServingSnapshot) Serving(now time.Time) bool {
	return v.ValidAt(now) && v.State == "SERVING" && v.OperationID == "" && !v.Draining &&
		v.Ready && !v.AdmissionsClosed && !v.SafeToStop && v.Players >= 0 &&
		v.ActiveRooms >= 0 && v.Reservations >= 0 && v.PendingWrites >= 0
}

func (v ServingSnapshot) Drained(now time.Time, run, op string) bool {
	return v.ValidAt(now) && v.RunID == run && servingUUID(op) && v.OperationID == op &&
		v.State == "DRAINED" && v.Ready && v.Draining && v.AdmissionsClosed && v.SafeToStop &&
		v.Players == 0 && v.ActiveRooms == 0 && v.Reservations == 0 && v.PendingWrites == 0
}

func (c *Client) ServingStatus(ctx context.Context, ns, server string) (ServingSnapshot, error) {
	q := url.Values{"namespace": {ns}, "serverId": {server}}
	raw, err := c.request(ctx, http.MethodGet, "/admin/v2/serving/status?"+q.Encode(), nil)
	return decodeServing(raw, err, ns, server)
}

// SetServingDrain 每次只操作一个已冻结的运行代次。超时由发布流程重新读取，不在传输层自动重发。
func (c *Client) SetServingDrain(ctx context.Context, in ServingIntent, drain bool) (ServingSnapshot, error) {
	if !servingUUID(in.ExpectedRunID) || !servingUUID(in.OperationID) || in.ServerID == "" || in.Reason == "" || in.Namespace == "" {
		return ServingSnapshot{}, ErrRejected
	}
	path := "/admin/v2/serving/resume"
	if drain {
		path = "/admin/v2/serving/drain"
	}
	body, err := json.Marshal(in)
	if err != nil {
		return ServingSnapshot{}, ErrRejected
	}
	raw, err := c.request(ctx, http.MethodPost, path, body)
	return decodeServing(raw, err, in.Namespace, in.ServerID)
}

func decodeServing(raw []byte, err error, ns, server string) (ServingSnapshot, error) {
	if err != nil {
		return ServingSnapshot{}, err
	}
	// 避免缺字段或 null 被反序列化为“零玩家”。所有协议字段均为必填。
	var keys map[string]json.RawMessage
	var out ServingSnapshot
	if json.Unmarshal(raw, &keys) != nil || json.Unmarshal(raw, &out) != nil || out.NamespaceID == 0 ||
		out.Namespace != ns || out.ServerID != server || ns == "" || server == "" {
		return ServingSnapshot{}, ErrDrift
	}
	for _, k := range []string{"namespace", "namespaceId", "serverId", "runId", "operationId", "sequence", "state",
		"draining", "fresh", "ready", "admissionsClosed", "players", "activeRooms", "reservations", "pendingWrites", "safeToStop", "observedAtMs"} {
		if keys[k] == nil || string(keys[k]) == "null" {
			return ServingSnapshot{}, ErrDrift
		}
	}
	return out, nil
}
