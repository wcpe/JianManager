package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"
)

// PluginBridgeScope 是插件桥 token 要求的 scope claim 值。
// CP 签发插件桥 token 时写入 scope=plugin-bridge，Worker 握手时据此与终端 token 区分，
// 拒绝拿终端 token（无此 scope）冒连插件桥。
const PluginBridgeScope = "plugin-bridge"

// ProbeReadRequestPrefix 标识仅允许同步返回的探针读取，迟到的回执也不得公开广播。
const ProbeReadRequestPrefix = "probe-read:"

// 插件桥心跳与超时参数。探针周期性发 ping，Worker 回 pong；
// 读超时（pongWait）内未再收到任何帧即判定断线、关闭会话并冒泡 disconnected。
// pongWait 取心跳周期的数倍，容忍单次心跳丢失而不误判断线。
const (
	bridgePongWait  = 90 * time.Second
	bridgeWriteWait = 10 * time.Second
	// 只限制向面板上报的频率，控制帧和旧版文本 ping 仍逐条回应。
	bridgeHeartbeatMinInterval = 5 * time.Second
)

// 校验错误，供握手与单测区分失败原因。
var (
	errBridgeNoToken      = errors.New("缺少 token")
	errBridgeBadToken     = errors.New("token 无效或已过期")
	errBridgeBadScope     = errors.New("token scope 非 plugin-bridge")
	errBridgeNoInstance   = errors.New("token 缺少 instanceId")
	errBridgeInstMismatch = errors.New("token instanceId 与 query instance 不一致")

	// ErrBridgeNotConnected 指定实例当前无活动探针会话（治理同步往返时立即返回，不阻塞）。
	ErrBridgeNotConnected = errors.New("探针未连接")
	// ErrBridgeCommandTimeout 探针未在期限内回 command_result（治理同步往返超时）。
	ErrBridgeCommandTimeout = errors.New("探针指令执行超时")
)

// PluginEventKind 是插件桥冒泡事件的类型，与 proto PluginEvent.type 对应。
// 地基真实产生 connected/disconnected/heartbeat；其余子类型留067。
type PluginEventKind = string

const (
	PluginEventConnected    PluginEventKind = "connected"
	PluginEventDisconnected PluginEventKind = "disconnected"
	PluginEventHeartbeat    PluginEventKind = "heartbeat"
)

// PluginEvent 是插件桥向上（gRPC StreamPluginEvents）冒泡的一条事件。
// 平台无关：Worker 侧负责会话/握手/心跳与连接状态冒泡，并把探针 event 帧里的结构化
// 玩家字段解析出来（：join/quit/chat/cross_server），供 gRPC 侧填充 workerpb.PluginEvent。
// Worker 只解析、不消费语义（治理执行在跨服感知聚合在 CP）。
type PluginEvent struct {
	InstanceUUID string
	Type         PluginEventKind
	// Timestamp 事件发生时刻，**epoch 毫秒**。
	//
	// 单位必须与下游一致：CP 的 business_event_cursor.OccurredAt 注释即写明「epoch 毫秒，
	// 探针侧时钟」，Loom 摄入侧也按毫秒折 UTC 日。曾误用 time.Now().Unix()（秒），
	// 结果 1792957711 被当毫秒解析成 1970-01-21，日聚合整体落到 1970。
	Timestamp int64
	Platform  string // bukkit | bungee（来自探针 hello）
	Version   string // 探针版本（来自探针 hello）
	// 以下为探针业务事件携带的结构化字段；连接/心跳事件为空。
	PlayerName string // 玩家事件：玩家名
	PlayerUUID string // 玩家事件：玩家 UUID
	Message    string // chat 内容 / 事件描述
	Server     string // 子服名（玩家所在/事件发生）
	FromServer string // cross_server：来源子服
	ToServer   string // cross_server：目标子服
	Raw        string // 透传原始消息载荷（下游按需解析）
	// 以下为业务事件信封字段：Worker 只透传不消费，监控/治理事件为空。
	// JM 不做业务，CP 侧不再落库/聚合，这两字段仅为保通道契约而保留。
	Domain   string // 业务域命名空间（取值由下游约定，JM 不定义也不校验；空/core 为非业务帧）
	DedupKey string // 业务事件去重键（原样透传，幂等去重由下游业务台负责）
}

// PluginEventHandler 接收插件桥冒泡的事件，由 Worker 注入以桥接到 gRPC 事件流。
type PluginEventHandler func(PluginEvent)

// bridgeMessage 是探针 ↔ Worker 之间的 WS 文本帧（JSON）。
// type 区分语义：探针上行 hello/ping/event；Worker 下行 welcome/pong/command。
type bridgeMessage struct {
	Type     string          `json:"type"`
	Instance string          `json:"instance,omitempty"`
	Platform string          `json:"platform,omitempty"`
	Version  string          `json:"version,omitempty"`
	Event    string          `json:"event,omitempty"` // type=event 时的事件子类型
	Data     json.RawMessage `json:"data,omitempty"`  // 透传业务载荷
	// domain 业务域命名空间：空/core=监控/治理既有帧；其余取值由下游约定，
	// Worker 只按前缀分流、不解释语义（JM 不理解任何业务语义）。
	Domain string `json:"domain,omitempty"`
	// dedupKey 业务事件去重键：业务 event 帧携带，Worker 原样透传给 CP 与下游，本层不做去重。
	DedupKey string `json:"dedupKey,omitempty"`
	// managed 托管模式标记（ServerProbe PR#64 hello 帧）：true 表示探针按身份文件运行，
	// 指标走 WS 推送、本地 metrics/web/mcp 三个监听面已关（零监听承诺）。
	// 缺该字段＝独立模式探针（老版本或未下发身份文件），行为与改造前一致。
	Managed bool `json:"managed,omitempty"`
	// capabilities hello 声明的能力位（托管模式含 metric_push/config_push/config_state，
	// MCP 挂桥成功后另有 mcp_bridge）。Worker 只记录与展示，不据此改变转发行为。
	Capabilities []string `json:"capabilities,omitempty"`
}

// bridgeEventData 是探针 event 帧 data 字段里的结构化玩家载荷。
// 字段命名与探针侧（ServerProbe BridgeClient.eventJson）约定一致；缺字段为零值。
type bridgeEventData struct {
	PlayerName string `json:"playerName"`
	PlayerUUID string `json:"playerUuid"`
	Message    string `json:"message"`
	Server     string `json:"server"`
	FromServer string `json:"fromServer"`
	ToServer   string `json:"toServer"`
}

// parseBridgeEventData 解析 event 帧的 data 载荷为结构化玩家字段。
// 空/非法 JSON 容错返回零值（不断连、不 panic）：Worker 是透传层，载荷异常由下游降级。
func parseBridgeEventData(data json.RawMessage) bridgeEventData {
	var d bridgeEventData
	if len(data) == 0 {
		return d
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return bridgeEventData{}
	}
	return d
}

// CommandResult 是探针执行一条治理/查询指令后的回执。
// 由探针经 command_result 事件帧带回，Worker 据 request_id 路由给同步等待的调用方。
type CommandResult struct {
	RequestID string
	Success   bool
	Output    string // 命令输出（list/whitelist 等）
	Error     string
}

// commandResultData 是 command_result 事件帧 data 字段的载荷（与探针侧约定一致）。
type commandResultData struct {
	RequestID string `json:"requestId"`
	Success   bool   `json:"success"`
	Output    string `json:"output"`
	Error     string `json:"error"`
}

// PluginSession 是一个实例当前活动的探针会话。
type PluginSession struct {
	InstanceID string
	Platform   string
	Version    string
	// Managed 托管模式标记（来自 hello）：true 表示探针按身份文件运行。
	// 供观测与排障区分“独立探针”与“托管探针”，不影响帧转发路径。
	Managed bool
	// 只保留本次连接明确的非 Folia 判定；重连会新建会话，不存诊断回执。
	notFolia atomic.Bool
	Conn     *websocket.Conn
	writeMu  sync.Mutex // 串行化写，避免 ping/pong 与下发指令并发写同一连接

	// 只有本会话的读循环及其同步 ping 回调读写。新连接第一次 ping 立即上报。
	lastHeartbeat time.Time

	// pending 是本会话上「已下发、待 command_result」的同步等待者，键为 request_id。
	// 读循环收到匹配的 command_result 时投递到对应 channel；调用方超时/会话断开则清理。
	pendingMu sync.Mutex
	pending   map[string]chan CommandResult
	retired   chan struct{} // 分片、快照和断开事件全部清理后放行下一会话
	done      chan struct{} // 仅读循环关闭，唤醒当前会话所有仍在等待的命令
}

// writeJSON 串行化地向探针写一帧 JSON，带写超时。
func (s *PluginSession) writeJSON(v interface{}) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.Conn.SetWriteDeadline(time.Now().Add(bridgeWriteWait)); err != nil {
		return err
	}
	return s.Conn.WriteJSON(v)
}

// registerPending 为一个 request_id 注册同步等待 channel（缓冲 1，投递方不阻塞）。
func (s *PluginSession) registerPending(requestID string) chan CommandResult {
	ch := make(chan CommandResult, 1)
	s.pendingMu.Lock()
	s.pending[requestID] = ch
	s.pendingMu.Unlock()
	return ch
}

// unregisterPending 移除一个等待者（调用方超时/拿到结果后清理）。
func (s *PluginSession) unregisterPending(requestID string) {
	s.pendingMu.Lock()
	delete(s.pending, requestID)
	s.pendingMu.Unlock()
}

// deliverResult 把一条 command_result 投递给匹配的等待者；无人等待返回 false（孤儿结果）。
func (s *PluginSession) deliverResult(r CommandResult) bool {
	s.pendingMu.Lock()
	ch, ok := s.pending[r.RequestID]
	s.pendingMu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- r:
	default:
	}
	return true
}

// PluginBridgeServer 是 ServerProbe 探针反向 WS 连入的服务端（端点 /ws/plugin-bridge）。
// 维护「实例 UUID → 探针会话」表：同一实例同时仅一活动会话，新连顶替旧连。
// token 校验复用 JIANMANAGER_JWT_SECRET，要求 scope=plugin-bridge 且 instanceId 与 query 一致。
type PluginBridgeServer struct {
	// jwtSecret 插件桥 token 校验密钥，secretMu 保护：CP 经注册/心跳下发新值时
	// 由 SetJWTSecret 热更新，与握手校验读并发安全。
	jwtSecret string
	secretMu  sync.RWMutex
	upgrader  websocket.Upgrader
	mu        sync.Mutex
	sessions  map[string]*PluginSession // 已可下发命令的会话
	latest    map[string]*PluginSession // 包含正在接替或清理的会话
	onEvent   PluginEventHandler
	// chunks 上行分片帧的重组器（§2.5）。跨实例共享一张表，按
	// (实例, groupId) 隔离；读循环在语义分发之前调用，故下游永远拿到完整原帧。
	chunks *chunkAssembler
	// metricHandler 托管模式指标推送的接收者（nil = 不接收）。
	// 托管模式下探针不再开 /metrics，推送帧是指标的唯一来源。
	metricHandler MetricSnapshotHandler
	// metricDropHandler 会话结束时作废该实例的推送快照（nil = 不清理）。
	// 不清理会让已停实例的旧快照继续被心跳当数据源用，把过期指标报上去。
	metricDropHandler MetricSnapshotDropHandler
}

// NewPluginBridgeServer 创建插件桥服务端。
func NewPluginBridgeServer(jwtSecret string) *PluginBridgeServer {
	return &PluginBridgeServer{
		jwtSecret: jwtSecret,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		sessions: make(map[string]*PluginSession),
		latest:   make(map[string]*PluginSession),
		chunks:   newChunkAssembler(),
	}
}

// SetEventHandler 注入事件回调，把 connected/disconnected/业务事件桥接到 gRPC StreamPluginEvents。
func (s *PluginBridgeServer) SetEventHandler(h PluginEventHandler) { s.onEvent = h }

// SetJWTSecret 热更新 token 校验密钥：CP 经注册/心跳下发新密钥时调用。
// 仅影响后续握手；已建立的探针会话不受影响（握手只校验一次）。
func (s *PluginBridgeServer) SetJWTSecret(secret string) {
	s.secretMu.Lock()
	s.jwtSecret = secret
	s.secretMu.Unlock()
}

// currentJWTSecret 并发安全读取当前校验密钥。
func (s *PluginBridgeServer) currentJWTSecret() string {
	s.secretMu.RLock()
	defer s.secretMu.RUnlock()
	return s.jwtSecret
}

// validateBridgeToken 校验插件桥握手参数：HS256 签名有效 + scope=plugin-bridge +
// token 内 instanceId 与 query instance 一致；通过则返回实例 UUID。
// 抽为纯函数便于单测（不依赖 HTTP/WS）。
func validateBridgeToken(secret, tokenStr, queryInstance string) (string, error) {
	if tokenStr == "" {
		return "", errBridgeNoToken
	}
	claims := jwt.MapClaims{}
	token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
		return []byte(secret), nil
	})
	if err != nil || !token.Valid {
		return "", errBridgeBadToken
	}
	scope, _ := claims["scope"].(string)
	if scope != PluginBridgeScope {
		return "", errBridgeBadScope
	}
	instanceID, _ := claims["instanceId"].(string)
	if instanceID == "" {
		return "", errBridgeNoInstance
	}
	if queryInstance != "" && queryInstance != instanceID {
		return "", errBridgeInstMismatch
	}
	return instanceID, nil
}

// AcceptsIdentity 复用握手校验，在写盘前核对实例绑定和节点当前使用的插件桥密钥。
func (s *PluginBridgeServer) AcceptsIdentity(instanceID, credential string) bool {
	secret := s.currentJWTSecret()
	if secret == "" || instanceID == "" {
		return false
	}
	_, err := validateBridgeToken(secret, credential, instanceID)
	return err == nil
}

// Handler 返回 /ws/plugin-bridge 的 HTTP handler。
func (s *PluginBridgeServer) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		instanceID, err := validateBridgeToken(s.currentJWTSecret(), r.URL.Query().Get("token"), r.URL.Query().Get("instance"))
		if err != nil {
			status := http.StatusUnauthorized
			if errors.Is(err, errBridgeNoInstance) || errors.Is(err, errBridgeInstMismatch) {
				status = http.StatusBadRequest
			}
			http.Error(w, err.Error(), status)
			return
		}

		conn, err := s.upgrader.Upgrade(w, r, nil)
		if err != nil {
			slog.Error("插件桥 WebSocket 升级失败", "instanceId", instanceID, "error", err)
			return
		}

		session := &PluginSession{
			InstanceID: instanceID,
			Conn:       conn,
			pending:    make(map[string]chan CommandResult),
			done:       make(chan struct{}),
			retired:    make(chan struct{}),
		}
		if s.addSession(session) {
			slog.Info("插件桥已连接", "instanceId", instanceID, "remote", r.RemoteAddr)
			go s.handleSession(session)
		}
	}
}

// 快照和分片按实例索引。先撤下旧连接，等其读循环清完再放行新连接。
// 等待时不持有会话表锁，不同实例独立。连续重连时只有最后一个连接能上线。
func (s *PluginBridgeServer) addSession(session *PluginSession) bool {
	id := session.InstanceID
	s.mu.Lock()
	old := s.latest[id]
	s.latest[id] = session
	delete(s.sessions, id)
	s.mu.Unlock()
	if old != nil {
		if err := old.Conn.Close(); err != nil {
			slog.Debug("关闭被顶替的插件桥旧会话失败", "instanceId", id, "error", err)
		}
		<-old.retired
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest[id] != session {
		// 后继负责关闭连接。当前连接未上线，无命令或缓存需要清理。
		close(session.retired)
		return false
	}
	s.sessions[id] = session
	return true
}

// 清理回调可以再次查询会话表，全程不在锁内调用外部代码。
func (s *PluginBridgeServer) retireSession(session *PluginSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.latest[session.InstanceID] == session {
		delete(s.latest, session.InstanceID)
	}
	close(session.retired)
}

// removeSession 仅当表中当前会话正是 session 时移除（避免误删已被顶替的旧会话指针）。
// 返回是否真正移除（true 表示本会话是当时的活动会话，需冒泡 disconnected）。
func (s *PluginBridgeServer) removeSession(session *PluginSession) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sessions[session.InstanceID] == session {
		delete(s.sessions, session.InstanceID)
		return true
	}
	return false
}

// handleSession 处理一个探针会话的生命周期：连接冒泡 connected、心跳超时管理、
// 读循环（ping→pong、hello 记录平台/版本、event 冒泡），退出时冒泡 disconnected。
func (s *PluginBridgeServer) handleSession(session *PluginSession) {
	defer s.retireSession(session)
	defer func() {
		active := s.removeSession(session)
		close(session.done)
		if err := session.Conn.Close(); err != nil {
			slog.Debug("关闭插件桥会话失败", "instanceId", session.InstanceID, "error", err)
		}
		// 会话结束即清掉本实例全部在途重组组：半组已无从拼完，留着只占内存。
		s.dropInstanceChunks(session.InstanceID)
		// 推送快照同理：探针已断开，旧快照不再代表任何真实状态。
		// 不清理会让心跳继续把该实例当作有推送源去采集，上报过期指标。
		s.emitMetricDrop(session.InstanceID)
		if active {
			s.emit(PluginEvent{
				InstanceUUID: session.InstanceID,
				Type:         PluginEventDisconnected,
				Timestamp:    time.Now().UnixMilli(),
				Platform:     session.Platform,
				Version:      session.Version,
			})
			slog.Info("插件桥已断开", "instanceId", session.InstanceID)
		}
	}()

	// 连接建立即冒泡 connected（platform/version 此时可能未知，hello 到达后业务事件会带上）。
	s.emit(PluginEvent{
		InstanceUUID: session.InstanceID,
		Type:         PluginEventConnected,
		Timestamp:    time.Now().UnixMilli(),
	})
	// 回执 welcome，确认会话建立。
	if err := session.writeJSON(bridgeMessage{Type: "welcome", Instance: session.InstanceID}); err != nil {
		slog.Debug("发送插件桥欢迎消息失败", "instanceId", session.InstanceID, "error", err)
		return
	}

	// 心跳超时：任意帧到达刷新读 deadline；超时未收到帧即读出错、退出循环。
	if err := session.Conn.SetReadDeadline(time.Now().Add(bridgePongWait)); err != nil {
		slog.Debug("设置插件桥读取截止时间失败", "instanceId", session.InstanceID, "error", err)
		return
	}
	// 探针按心跳节奏发 WS ping 控制帧（OPCODE_PING）。gorilla 默认 ping handler 仅回 pong、
	// 【不刷新读 deadline】，且控制帧不会让 ReadMessage 返回——故无玩家活动的空闲长连会在
	// bridgePongWait 到点被误判断线（实测每 ~90s 断一次重连，扰动实时事件流）。
	// 接管 ping handler：收到探针 ping 即刷新读 deadline 并回 pong，使空闲桥连接长期稳定。
	session.Conn.SetPingHandler(func(appData string) error {
		if err := session.Conn.SetReadDeadline(time.Now().Add(bridgePongWait)); err != nil {
			return err
		}
		err := session.Conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(bridgeWriteWait))
		if err == nil {
			s.emitHeartbeat(session, time.Now())
			return nil
		}
		if errors.Is(err, websocket.ErrCloseSent) {
			return nil
		}
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return nil
		}
		return err
	})

	for {
		_, msgBytes, err := session.Conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				slog.Warn("插件桥连接异常关闭", "instanceId", session.InstanceID, "error", err)
			}
			return
		}
		if err := session.Conn.SetReadDeadline(time.Now().Add(bridgePongWait)); err != nil {
			slog.Debug("刷新插件桥读取截止时间失败", "instanceId", session.InstanceID, "error", err)
			return
		}

		var msg bridgeMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			continue // 容忍非法帧，不断连
		}

		s.dispatchFrame(session, msg, msgBytes, true)
	}
}

// 心跳让重订阅的面板恢复既有会话的在线状态，不重复触发 connected 的配置补推。
// 接替中的旧连接不再上报。会话表只在 CommandSession 查找时加锁，回调在锁外执行。
func (s *PluginBridgeServer) emitHeartbeat(session *PluginSession, now time.Time) {
	if now.Sub(session.lastHeartbeat) < bridgeHeartbeatMinInterval {
		return
	}
	current, ok := s.CommandSession(session.InstanceID)
	if !ok || current.session != session {
		return
	}
	session.lastHeartbeat = now
	s.emit(PluginEvent{
		InstanceUUID: session.InstanceID,
		Type:         PluginEventHeartbeat,
		Timestamp:    now.UnixMilli(),
	})
}

// dispatchFrame 分发一帧已解析的上行帧（原始帧，或分片重组出的原帧）。
//
// allowChunk=false 表示"这已经是重组结果"，不再尝试分片：重组出的帧若又声明
// event=chunk 属于对端实现错误，按普通事件冒泡即可，绝不因递归把读循环打穿。
func (s *PluginBridgeServer) dispatchFrame(session *PluginSession, msg bridgeMessage, msgBytes []byte, allowChunk bool) {
	switch msg.Type {
	case "ping":
		if err := session.writeJSON(bridgeMessage{Type: "pong"}); err != nil {
			slog.Debug("发送插件桥心跳响应失败", "instanceId", session.InstanceID, "error", err)
			return
		}
		s.emitHeartbeat(session, time.Now())
	case "hello":
		// 记录探针自报的平台/版本，供后续事件与连接状态展示携带。
		session.Platform = msg.Platform
		session.Version = msg.Version
		// 托管模式标记（ServerProbe PR#64）：true 表示探针按身份文件运行，
		// 指标走推送、本地面板/MCP/metrics 三个监听面已关。
		session.Managed = msg.Managed
		slog.Info("插件桥握手 hello", "instanceId", session.InstanceID, "platform", msg.Platform,
			"version", msg.Version, "managed", msg.Managed, "capabilities", msg.Capabilities)
	case "event":
		// 分片帧（§2.5）：先重组再交给下面既有的语义分发，下游完全无感。
		// 必须排在 command_result 判定之前——被分片的多半正是超大的命令回执。
		if allowChunk && msg.Event == chunkEventName {
			s.handleChunkFrame(session, msgBytes)
			return
		}
		// 托管模式的指标推送：载荷在 `payload` 下（与 command_result 的 `data` 不同）。
		// 必须就地截获并 return——让它继续当普通 event 冒泡的话，下游会按玩家事件解析，
		// 得到一堆零值字段，既无用又污染事件流。
		if msg.Event == metricSnapshotEventName {
			if frame, ok := parseMetricSnapshot(session, msg, msgBytes); ok {
				s.emitMetricSnapshot(frame)
			}
			return
		}
		// command_result：路由给同步等待的治理调用方（按 request_id）；
		// 无人等待（超时后到达/重发）则不阻塞，继续作为事件冒泡供观测。
		if msg.Event == "command_result" {
			var cr commandResultData
			if err := json.Unmarshal(msg.Data, &cr); err != nil {
				slog.Debug("解析插件桥指令回执失败", "instanceId", session.InstanceID)
				return
			}
			session.deliverResult(CommandResult(cr))
			if strings.HasPrefix(cr.RequestID, ProbeReadRequestPrefix) {
				return
			}
		}
		// 业务事件冒泡：解析 data 里的结构化玩家字段填充事件，原始载荷一并透传（raw）。
		// Worker 只解析、不消费语义（跨服感知聚合在 CP，治理执行在）。
		d := parseBridgeEventData(msg.Data)
		s.emit(PluginEvent{
			InstanceUUID: session.InstanceID,
			Type:         msg.Event,
			Timestamp:    time.Now().UnixMilli(),
			Platform:     session.Platform,
			Version:      session.Version,
			PlayerName:   d.PlayerName,
			PlayerUUID:   d.PlayerUUID,
			Message:      d.Message,
			Server:       d.Server,
			FromServer:   d.FromServer,
			ToServer:     d.ToServer,
			Raw:          string(msgBytes),
			Domain:       msg.Domain,   // JBIS 业务域透传
			DedupKey:     msg.DedupKey, // JBIS 去重键透传
		})
	}
}

// handleChunkFrame 解析一帧上行分片、交给重组器；到齐则把原帧重新分发（§2.5）。
//
// 任何拒收/丢弃都只记日志与计数，**绝不断连**：一帧坏片不该拖垮整条桥，
// 与其他帧（非法 JSON 直接 continue）的容错策略一致。
func (s *PluginBridgeServer) handleChunkFrame(session *PluginSession, msgBytes []byte) {
	var req chunkRequest
	if err := json.Unmarshal(msgBytes, &req); err != nil {
		slog.Debug("解析插件桥分片帧失败", "instanceId", session.InstanceID, "error", err)
		return
	}
	if req.GroupID == "" {
		slog.Debug("插件桥分片帧缺少 groupId，已丢弃", "instanceId", session.InstanceID)
		return
	}

	raw, err := s.chunks.accept(session.InstanceID, req)
	// 收片后统一触发一次超时清扫（节流 1s，全表 ≤ 8×实例数）。
	for _, d := range s.chunks.sweep() {
		logChunkDrop(d)
	}
	if err != nil {
		slog.Warn("插件桥分片被拒收",
			"instanceId", session.InstanceID,
			"groupId", req.GroupID,
			"seq", req.Seq,
			"total", req.Total,
			"error", err)
		return
	}
	if raw == nil {
		return // 组未到齐，等后续片
	}

	// 重组完成：原帧文本逐字节等于探针切分前的 payload，重新走一遍同一分发路径。
	var msg bridgeMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		slog.Warn("插件桥重组后的原帧不是合法 JSON，已丢弃",
			"instanceId", session.InstanceID, "groupId", req.GroupID, "error", err)
		return
	}
	s.dispatchFrame(session, msg, raw, false)
}

// dropInstanceChunks 会话结束时清掉该实例的全部在途重组组（半组没人能拼完，留着只占内存）。
func (s *PluginBridgeServer) dropInstanceChunks(instanceID string) {
	for _, d := range s.chunks.dropInstance(instanceID) {
		logChunkDrop(d)
	}
}

// emit 把事件交给注入的回调（若有），桥接到 gRPC 事件流。
func (s *PluginBridgeServer) emit(evt PluginEvent) {
	if s.onEvent != nil {
		s.onEvent(evt)
	}
}

// SendCommand 向指定实例的活动探针会话下发一帧指令（command），不等待执行结果。
// 实例当前无活动会话时返回 false。
func (s *PluginBridgeServer) SendCommand(instanceID string, payload interface{}) (bool, error) {
	s.mu.Lock()
	session := s.sessions[instanceID]
	s.mu.Unlock()
	if session == nil {
		return false, nil
	}
	if err := session.writeJSON(payload); err != nil {
		return false, err
	}
	return true, nil
}

// ProbeCommandSession 将同步请求绑定到具体连接，可作并发合并键，不暴露底层连接。
type ProbeCommandSession struct {
	session *PluginSession
}

// CommandSession 取得当前会话的命令句柄；重连后同一实例的句柄不再相等。
func (s *PluginBridgeServer) CommandSession(instanceID string) (ProbeCommandSession, bool) {
	// 只持有会话表锁，临界区为一次查表，不跨越写出或等待回执。
	s.mu.Lock()
	session := s.sessions[instanceID]
	s.mu.Unlock()
	return ProbeCommandSession{session}, session != nil
}

// NotFolia 仅表示本次连接已确认不支持区域指标，未知时仍允许探测。
func (c ProbeCommandSession) NotFolia() bool {
	return c.session != nil && c.session.notFolia.Load()
}

// MarkNotFolia 只更新请求发出的连接，迟到的回执不会改变新连接的判定。
func (c ProbeCommandSession) MarkNotFolia() {
	if c.session != nil {
		c.session.notFolia.Store(true)
	}
}

// SendCommandAndWait 向实例的活动探针会话下发指令并同步等待 command_result（治理）。
//
// 以 request_id 关联回执：注册等待 channel → 写出 command 帧 → 等 command_result 或超时。
// 替代 RCON 的同步请求/响应语义（踢/封/解封/白名单/在线列表）。实例无活动会话立即返回
// ErrBridgeNotConnected；探针未在 timeout 内回执返回 ErrBridgeCommandTimeout（均不永久阻塞）。
func (s *PluginBridgeServer) SendCommandAndWait(instanceID, requestID string, payload interface{}, timeout time.Duration) (CommandResult, error) {
	current, _ := s.CommandSession(instanceID)
	return current.SendCommandAndWait(requestID, payload, timeout)
}

// SendCommandAndWait 只向取得句柄时的连接写出，不能在重连时把旧请求转给新连接。
func (c ProbeCommandSession) SendCommandAndWait(requestID string, payload interface{}, timeout time.Duration) (CommandResult, error) {
	return c.SendCommandAndWaitContext(context.Background(), requestID, payload, timeout)
}

// SendCommandAndWaitContext 在调用方取消时释放本次回执等待，不中断同连接的其他指令。
func (c ProbeCommandSession) SendCommandAndWaitContext(ctx context.Context, requestID string, payload interface{}, timeout time.Duration) (CommandResult, error) {
	if err := ctx.Err(); err != nil {
		return CommandResult{}, err
	}
	session := c.session
	if session == nil {
		return CommandResult{}, ErrBridgeNotConnected
	}

	ch := session.registerPending(requestID)
	defer session.unregisterPending(requestID)

	if err := session.writeJSON(payload); err != nil {
		return CommandResult{}, err
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case res := <-ch:
		return res, nil
	case <-session.done:
		// 最后一帧可能是回执，读循环退出前已投递的结果优先于断连。
		select {
		case res := <-ch:
			return res, nil
		default:
			return CommandResult{}, ErrBridgeNotConnected
		}
	case <-timer.C:
		return CommandResult{}, ErrBridgeCommandTimeout
	case <-ctx.Done():
		return CommandResult{}, ctx.Err()
	}
}

// IsConnected 返回指定实例当前是否有活动探针会话。
func (s *PluginBridgeServer) IsConnected(instanceID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessions[instanceID] != nil
}

// SessionCount 返回当前活动探针会话总数（用于观测/测试）。
func (s *PluginBridgeServer) SessionCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sessions)
}
