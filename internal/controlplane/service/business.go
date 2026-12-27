package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// ErrInvalidBusinessCommand 业务命令缺 domain/action。
var ErrInvalidBusinessCommand = errors.New("业务命令缺少 domain 或 action")

// businessDispatchTimeout 是 CP→Worker 的业务命令 gRPC 调用超时。
// 须大于 Worker 侧等探针回执的 5s（pluginCommandTimeout），留网络与排队余量（与 serverStateQueryTimeout 同量级）。
const businessDispatchTimeout = 8 * time.Second

const businessTimeoutMessage = "INSTANCE_TIMEOUT: 下发后未在预算内收到回执"

// JBIS 元查询保留域/动作（与探针侧 BridgeClient 约定一致）：
// 取业务能力清单而非派发到具体业务 Provider，供前端动态发现各域能力。
const (
	businessMetaDomain = "jbis"
	manifestAction     = "manifest"
)

// BusinessService 是 JM 的**纯透传通道**编排（起）。
//
// 它把前端发起的动作（`domain.action` + 结构化 payload）经既有插件桥下发到
// 目标实例的 ServerProbe 业务对接层（BusinessHost），由探针侧 per-plugin Provider 执行并回执。
// CP 只识别动作策略及通道信封，不解释业务字段、也不以 manifest 授权；业务结果 JSON 原样透传。
//
// 降级即默认：实例无节点/节点未连/探针未连/域不可用/执行失败，一律降级为
// available=false + 友好提示，绝不 5xx、绝不拖垮调用方（实例不存在与参数非法除外，返回 error 供路由分流）。
type BusinessService struct {
	db           *gorm.DB
	pool         *cpgrpc.ClientPool
	actionPolicy *BusinessActionPolicy
	// devMode 开发模式（server.dev_mode）：true 时探针门禁整体让路（与 MCP 侧一致）。
	// 只能经启动配置注入，运行时不可翻转。
	devMode bool
}

// SetDevMode 注入开发模式开关（装配层调用，取启动配置 server.dev_mode）。
// 运行时不可经 API 翻转——开启即整体豁免探针门禁，生产配置不得为 true。
func (s *BusinessService) SetDevMode(devMode bool) { s.devMode = devMode }

// NewBusinessService 创建业务对接编排服务；未配置策略时只允许已登记的内置动作。
func NewBusinessService(db *gorm.DB, pool *cpgrpc.ClientPool, policies ...*BusinessActionPolicy) *BusinessService {
	s := &BusinessService{db: db, pool: pool}
	if len(policies) == 1 {
		s.actionPolicy = policies[0]
	}
	return s
}

// WriteContext 经授权调用侧提供的写操作者上下文与幂等键。
//
// CP 在下发前把这些字段注入 payload JSON，经探针桥透传给探针 Provider
// （对应键名由 JBIS 约定统一，JM 不解释其业务含义）：
//   - TaskID 作通道幂等键，对「同一逻辑操作的重试」必须稳定。
//   - Operator/OperatorID/NodeID/Reason 供下游对账追责，平台侧与插件侧审计可串联。
//
// 同名字段须与受信值一致，否则拒绝派发。
type WriteContext struct {
	// TaskID 业务幂等键。空时由 Dispatch 兜底生成 UUID（保证探针不因缺 taskId 拒绝，但失去重试去重保证）。
	TaskID string
	// Operator 操作者用户名（透传进插件侧流水，供下游追责到真人）。
	Operator string
	// OperatorID 操作者用户 ID（平台侧与插件侧审计对账）。
	OperatorID uint
	// NodeID 实例所属节点 UUID（「哪个节点」维度）。
	NodeID string
	// Reason 操作原因（可选，「为什么」，原样透传给下游）。
	Reason string
}

// 高危写注入进 payload 的约定键名（JBIS 信封约定，；JM 只负责原样注入、不解释语义）。
const (
	payloadKeyTaskID     = "taskId"
	payloadKeyOperator   = "operator"
	payloadKeyOperatorID = "operatorId"
	payloadKeyNodeID     = "nodeId"
	payloadKeyReason     = "reason"
)

// BusinessResult 一次业务动作的结果（透传给前端）。
type BusinessResult struct {
	InstanceID uint   `json:"instanceId"`
	Domain     string `json:"domain"`
	Action     string `json:"action"`
	// Available 本次动作是否成功执行（探针在线 + Provider 执行成功）。失败时 Output 为 null、Error 给原因。
	Available bool `json:"available"`
	// Output 业务结果原始 JSON（探针 Provider 产出，CP 不解析、原样透传）；不可得时为 null。
	Output json.RawMessage `json:"output"`
	// Error 降级/失败时的友好原因（节点未连/探针未连/域不可用/执行失败），成功时为空。
	Error string `json:"error,omitempty"`

	auditStatus string
	operationID string
}

const (
	BusinessOutcomeUnavailable = "unavailable"
	BusinessOutcomeUnknown     = "result_unknown"
	BusinessOutcomeFailed      = "failed"
)

// AuditOutcome 只返回可安全留痕的回执分类，不使用 Worker 或探针返回的原始文案。
func (r *BusinessResult) AuditOutcome() (bool, string) {
	if r == nil {
		return false, BusinessOutcomeUnknown
	}
	if r.auditStatus != "" {
		return false, r.auditStatus
	}
	if r.Available {
		return true, ""
	}
	return false, BusinessOutcomeUnknown
}

// OperationID 返回实际构造进可信写信封的操作号；未构造信封时为空。
func (r *BusinessResult) OperationID() string {
	if r == nil {
		return ""
	}
	return r.operationID
}

// Dispatch 下发且只允许策略登记的 READ 动作。
func (s *BusinessService) Dispatch(instanceID uint, domain, action, payloadJSON string) (*BusinessResult, error) {
	return s.DispatchWithTimeout(instanceID, domain, action, payloadJSON, businessDispatchTimeout)
}

// DispatchWithTimeout 与 Dispatch 权限相同；慢的只读对账可以指定单次往返预算。
func (s *BusinessService) DispatchWithTimeout(
	instanceID uint, domain, action, payloadJSON string, timeout time.Duration,
) (*BusinessResult, error) {
	return s.dispatchRead(instanceID, domain, action, payloadJSON, timeout, nil)
}

// DispatchUserRead 仅供已完成身份、实例范围和读权限检查的单实例用户入口调用。
func (s *BusinessService) DispatchUserRead(instanceID uint, domain, action, payloadJSON, operator string, operatorID uint) (*BusinessResult, error) {
	return s.dispatchRead(instanceID, domain, action, payloadJSON, businessDispatchTimeout, businessUserPrincipal(operator, operatorID))
}

func (s *BusinessService) dispatchRead(instanceID uint, domain, action, payloadJSON string, timeout time.Duration, principal *workerpb.PluginCommandPrincipal) (*BusinessResult, error) {
	resolved, err := s.ResolveAction(instanceID, domain, action)
	if err != nil {
		return nil, err
	}
	if resolved.Risk != BusinessActionRiskRead {
		return nil, ErrBusinessActionForbidden
	}
	return s.dispatchTransport(instanceID, resolved.Domain, resolved.Action, payloadJSON, timeout, nil, principal)
}

// DispatchWrite 只下发普通 WRITE；破坏性动作必须走已确认的专用路径。
func (s *BusinessService) DispatchWrite(instanceID uint, domain, action, payloadJSON string, wc WriteContext) (*BusinessResult, error) {
	return s.dispatchAuthorizedWrite(instanceID, domain, action, payloadJSON, wc, false, nil)
}

// DispatchUserWrite 仅供已完成身份、实例范围和写权限检查的单实例用户入口调用。
func (s *BusinessService) DispatchUserWrite(instanceID uint, domain, action, payloadJSON string, wc WriteContext) (*BusinessResult, error) {
	return s.dispatchAuthorizedWrite(instanceID, domain, action, payloadJSON, wc, false, businessUserPrincipal(wc.Operator, wc.OperatorID))
}

func businessUserPrincipal(operator string, operatorID uint) *workerpb.PluginCommandPrincipal {
	// 身份不完整时不声明来源；此上下文不是授权凭据。
	if strings.TrimSpace(operator) == "" || operatorID == 0 {
		return nil
	}
	return &workerpb.PluginCommandPrincipal{Operator: operator, OperatorId: uint64(operatorID)}
}

// dispatchBatchWrite 仅供完成范围、权限及所需确认的批量服务调用。
func (s *BusinessService) dispatchBatchWrite(instanceID uint, domain, action, payloadJSON string, wc WriteContext) (*BusinessResult, error) {
	return s.dispatchAuthorizedWrite(instanceID, domain, action, payloadJSON, wc, true, nil)
}

func (s *BusinessService) dispatchAuthorizedWrite(instanceID uint, domain, action, payloadJSON string, wc WriteContext, batch bool, principal *workerpb.PluginCommandPrincipal) (*BusinessResult, error) {
	resolved, err := s.ResolveAction(instanceID, domain, action)
	if err != nil {
		return nil, err
	}
	if resolved.Risk != BusinessActionRiskWrite && !(batch && resolved.Risk == BusinessActionRiskDestructive) {
		return nil, ErrBusinessActionForbidden
	}
	return s.dispatchTransport(instanceID, resolved.Domain, resolved.Action, payloadJSON, businessDispatchTimeout, &wc, principal)
}

// dispatchTransport 只接收已经过本服务校验的动作或本服务写死的专用调用。
func (s *BusinessService) dispatchTransport(instanceID uint, domain, action, payloadJSON string, timeout time.Duration, wc *WriteContext, principal *workerpb.PluginCommandPrincipal) (*BusinessResult, error) {
	ctx := context.Background()
	inst, node, result, err := s.resolveTarget(ctx, instanceID, domain, action)
	if err != nil {
		return nil, err
	}
	if result.Error != "" {
		return result, nil
	}
	if wc != nil {
		if wc.NodeID != "" && wc.NodeID != node.UUID {
			return nil, ErrInvalidBusinessCommand
		}
		wc.NodeID = node.UUID
		if wc.TaskID == "" {
			wc.TaskID = uuid.NewString()
		}
		payloadJSON, err = injectWriteContext(payloadJSON, *wc)
		if err != nil {
			return nil, ErrInvalidBusinessCommand
		}
		result.operationID = wc.TaskID
	}
	if principal != nil {
		// 节点以 CP 解析的目标为准；原因只取校验通过的写上下文。
		principal.NodeId = node.UUID
		if wc != nil {
			principal.Reason = wc.Reason
		}
	}
	return s.sendToProbe(ctx, inst, node, result, payloadJSON, timeout, principal), nil
}

// resolveTarget 解析实例与节点，构造初始结果。
//
// 四种返回：
//   - 硬错误（实例不存在 / 查询失败）→ (_, _, nil, err)，调用方以 error 返回供路由分流；
//   - 软降级（实例未运行 / 节点记录不存在）→ (_, _, result(Error 已填), nil)，
//     调用方直接回传 200+available=false；
//   - 正常 → (inst, node, result(Error 空), nil)，调用方继续下发。
//
// # 为什么先查实例状态
//
// 探针（ServerProbe）跑在游戏服进程内：实例一停，进程没了，探针也随之中断。
// 所以即使不做这道检查，业务数据也写不进去——“写不进去”是安全的。
//
// 但**错误文案会骗人**：不下发就直接看节点，探针不在时得到的是
// “节点未连接”——运维会去查网络/Worker，实际原因是这台服根本没开。
// 两者处置完全不同，巡检脚本也无法据此区分，会把已停服的预期状态报成故障。
//
// 对账路径（business_reconcile.go）一直有这道检查，写穿与只读路径漏了，
// 导致同一个离线实例在两条路上得到不同结论。此处在源头统一。
func (s *BusinessService) resolveTarget(ctx context.Context, instanceID uint, domain, action string, strictNodeLookup ...bool) (model.Instance, model.Node, *BusinessResult, error) {
	db := s.db.WithContext(ctx)
	var inst model.Instance
	if err := db.First(&inst, instanceID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return inst, model.Node{}, nil, ErrInstanceNotFound
		}
		return inst, model.Node{}, nil, fmt.Errorf("查询实例失败: %w", err)
	}
	result := &BusinessResult{InstanceID: instanceID, Domain: domain, Action: action}

	// 实例未运行 → 直接给出可机器识别的错误码，不假装是链路故障。
	// 用与对账路径一致的 INSTANCE_OFFLINE 前缀（同一错误语义，两条路不应各叫一个名）。
	if inst.Status != model.InstanceStatusRunning {
		result.auditStatus = BusinessOutcomeUnavailable
		result.Error = fmt.Sprintf("INSTANCE_OFFLINE: 实例未运行（当前状态 %s）", inst.Status)
		return inst, model.Node{}, result, nil
	}

	var node model.Node
	if err := db.First(&node, inst.NodeID).Error; err != nil {
		if len(strictNodeLookup) > 0 && strictNodeLookup[0] && !errors.Is(err, gorm.ErrRecordNotFound) {
			return inst, node, nil, fmt.Errorf("查询节点失败: %w", err)
		}
		result.auditStatus = BusinessOutcomeUnavailable
		result.Error = "节点不存在"
		return inst, node, result, nil
	}
	return inst, node, result, nil
}

// sendToProbe 执行 gRPC 下发并映射响应（payload 已是最终形态）。节点未连入降级为 available=false。
//
// timeout 是本次往返的 gRPC 超时：单条命令用 businessDispatchTimeout（8s），
// 慢的只读通道（对账）由调用方传入更大的值。<=0 时回落到默认值。
func (s *BusinessService) sendToProbe(
	parent context.Context, inst model.Instance, node model.Node, result *BusinessResult, payloadJSON string, timeout time.Duration,
	principal *workerpb.PluginCommandPrincipal,
) *BusinessResult {
	client, ok := s.pool.Get(node.UUID)
	if !ok {
		result.auditStatus = BusinessOutcomeUnavailable
		result.Error = "节点未连接"
		return result
	}
	if timeout <= 0 {
		timeout = businessDispatchTimeout
	}

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	resp, err := client.Worker.SendPluginCommand(ctx, &workerpb.SendPluginCommandRequest{
		InstanceUuid: inst.UUID,
		Command: &workerpb.PluginCommand{
			Domain:      result.Domain,
			Action:      result.Action,
			PayloadJson: payloadJSON,
			RequestId:   uuid.NewString(),
			Principal:   principal,
		},
		Wait: true,
	})
	if err != nil {
		// 把 ctx 到期与真正的调用失败分开：对账路径会按 timeout 传入较大的值，
		// 单台慢实例到点时这里先返回。若一律报「业务命令调用失败」，运营看到的是
		// 「调用链路坏了」的假象，而实际只是这一台没在预算内回执。
		// 保留原始 error 语义以便上层（business_reconcile.runOne）归为超时。
		result.auditStatus = BusinessOutcomeUnknown
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || status.Code(err) == codes.DeadlineExceeded {
			result.Error = businessTimeoutMessage
			return result
		}
		result.Error = "业务命令调用失败"
		return result
	}
	mapBusinessResponse(result, resp)
	return result
}

// injectWriteContext 使用授权侧认定的值构造写信封；不解析其他业务字段。
func injectWriteContext(payloadJSON string, wc WriteContext) (string, error) {
	if wc.TaskID == "" {
		wc.TaskID = uuid.NewString()
	}
	trusted := map[string]string{
		payloadKeyTaskID: wc.TaskID, payloadKeyOperator: wc.Operator,
		payloadKeyNodeID: wc.NodeID, payloadKeyReason: wc.Reason,
	}
	obj := map[string]json.RawMessage{}
	if payloadJSON = strings.TrimSpace(payloadJSON); payloadJSON != "" {
		if !json.Valid([]byte(payloadJSON)) || payloadJSON[0] != '{' {
			return "", ErrInvalidBusinessCommand
		}
		decoder := json.NewDecoder(strings.NewReader(payloadJSON))
		// 已验证是完整对象；逐键处理，防止重复的上下文字段被折叠后遗漏冲突。
		_, _ = decoder.Token()
		for decoder.More() {
			token, err := decoder.Token()
			if err != nil {
				return "", ErrInvalidBusinessCommand
			}
			key, ok := token.(string)
			if !ok {
				return "", ErrInvalidBusinessCommand
			}
			var raw json.RawMessage
			if err := decoder.Decode(&raw); err != nil {
				return "", ErrInvalidBusinessCommand
			}
			if val, ok := trusted[key]; ok {
				var supplied *string
				if err := json.Unmarshal(raw, &supplied); err != nil || supplied == nil || *supplied != val {
					return "", ErrInvalidBusinessCommand
				}
				continue
			}
			if key == payloadKeyOperatorID {
				if string(raw) != strconv.FormatUint(uint64(wc.OperatorID), 10) {
					return "", ErrInvalidBusinessCommand
				}
				continue
			}
			obj[key] = raw
		}
	}
	for key, val := range trusted {
		if val != "" {
			obj[key], _ = json.Marshal(val)
		}
	}
	if wc.OperatorID != 0 {
		obj[payloadKeyOperatorID] = json.RawMessage(strconv.FormatUint(uint64(wc.OperatorID), 10))
	}
	out, err := json.Marshal(obj)
	return string(out), err
}

// Manifest 只下发固定的能力发现元查询；清单不参与授权。
func (s *BusinessService) Manifest(instanceID uint) (*BusinessResult, error) {
	return s.manifestWithTimeout(instanceID, businessDispatchTimeout)
}

func (s *BusinessService) manifestWithTimeout(instanceID uint, timeout time.Duration) (*BusinessResult, error) {
	return s.dispatchTransport(instanceID, businessMetaDomain, manifestAction, "", timeout, nil, nil)
}

// ProbeTools 仅用于经专用诊断入口授权后列出探针工具。
func (s *BusinessService) ProbeTools(instanceID uint) (*BusinessResult, error) {
	return s.probeRPC(instanceID, "tools/list", nil)
}

// ProbeDiagnose 仅用于经专用诊断入口授权后调用探针工具。
//
// 这里与 MCP 执行器同用 ProbeInvocationDenial 而不是只判工具名：这是 Service 层，
// 除 probe_diagnose 外还有别的调用方（HTTP 业务代理），只判名字会让它们绕过参数级限制。
//
// 开发模式（server.dev_mode）下这道只读门禁整体让路：与 MCP 侧 probe_diagnose 的
// 放行口径一致——否则 MCP 层刚放行的 arthas 全族 / server_command 会在这里再被拒，
// 页眉提示的「探针诊断工具全部放开」与实际可调性不符。
func (s *BusinessService) ProbeDiagnose(instanceID uint, name string, arguments map[string]any) (*BusinessResult, error) {
	// 开发模式下门禁整体让路：与 MCP 侧 probe_diagnose 的放行口径一致。
	if !s.devMode && !IsReadOnlyProbeInvocation(name, arguments) {
		return nil, ErrBusinessActionForbidden
	}
	return s.probeRPC(instanceID, "tools/call", map[string]any{"name": name, "arguments": arguments})
}

const (
	probeRPCDomain = "core"
	probeRPCAction = "mcp"
)

func (s *BusinessService) probeRPC(instanceID uint, method string, params map[string]any) (*BusinessResult, error) {
	payload, err := marshalProbeRPC(method, params)
	if err != nil {
		return nil, ErrInvalidBusinessCommand
	}
	return s.dispatchTransport(instanceID, probeRPCDomain, probeRPCAction, payload, businessDispatchTimeout, nil, nil)
}

func marshalProbeRPC(method string, params map[string]any) (string, error) {
	req := struct {
		JSONRPC string         `json:"jsonrpc"`
		ID      int            `json:"id"`
		Method  string         `json:"method"`
		Params  map[string]any `json:"params,omitempty"`
	}{JSONRPC: "2.0", ID: 1, Method: method, Params: params}
	payload, err := json.Marshal(req)
	return string(payload), err
}

// mapBusinessResponse 把 Worker 的 SendPluginCommandResponse 映射为透传结果（抽出便于单测）。
//
// 降级矩阵：
//   - nil 响应 → available=false + error。
//   - success=false（探针未连/域不可用/Provider 执行失败，由探针/Worker 透传具体原因）→ available=false + error。
//   - success=true 且 output 为空（即发即忘类动作）→ available=true、Output 为 null。
//   - success=true 且 output 合法 JSON → available=true，Output 透传。
//   - success=true 但 output 非合法 JSON（理论不该发生）→ available=false + error，避免给前端坏 JSON。
func mapBusinessResponse(result *BusinessResult, resp *workerpb.SendPluginCommandResponse) {
	if resp == nil {
		result.auditStatus = BusinessOutcomeUnknown
		result.Error = "无业务响应"
		return
	}
	if !resp.Success {
		// Worker 将传输错误和业务否定回执编码成同一种结果。除固定不可用提示外，
		// 不能凭原始错误文本确认业务执行失败；例如宿主取消等待时，实际动作可能仍在执行。
		switch resp.Error {
		case "本节点未启用插件桥", "探针未连接":
			result.auditStatus = BusinessOutcomeUnavailable
		default:
			if resp.Outcome == "receipt" {
				result.auditStatus = BusinessOutcomeFailed
			} else {
				result.auditStatus = BusinessOutcomeUnknown
			}
		}
		result.Error = fallbackBusinessMsg(resp.Error, "业务动作执行失败")
		return
	}
	if resp.Output == "" {
		result.Available = true
		return
	}
	if !json.Valid([]byte(resp.Output)) {
		result.Error = "业务返回数据无法解析"
		return
	}
	result.Available = true
	result.Output = json.RawMessage(resp.Output)
}

// fallbackBusinessMsg 优先用 Worker/探针透传的具体 error，否则用兜底文案。
func fallbackBusinessMsg(detail, fallback string) string {
	if detail == "" {
		return fallback
	}
	return detail
}
