package ws

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/gorilla/websocket"

	"github.com/wcpe/JianManager/internal/platform/onetimetoken"
)

// WS 保活心跳参数（加固）：空闲终端（如 Paper 长时间无输出）经反代/LB 时，
// 会被中间层按空闲超时（常见 60s）断开。定时 ping 让连接保持有流量、pong 到达即续读超时，
// 据此既保活又能检测真正的死连。pingPeriod 须显著小于 pongWait 与常见中间层空闲超时。
const (
	// wsPongWait 读超时：超过此时长未收到对端任何帧（含 pong）判定连接已死。
	wsPongWait = 70 * time.Second
	// wsPingPeriod 主动 ping 间隔。
	wsPingPeriod = 30 * time.Second
	// wsWriteWait 单次控制帧（ping）写超时。
	wsWriteWait = 10 * time.Second
)

// StdinHandler stdin 输入处理函数。
type StdinHandler func(instanceID, data string)

// ResizeHandler 终端大小调整处理函数。
type ResizeHandler func(instanceID string, cols, rows int)

// RedrawChunk 是编码重绘的一段输出，保留 stdout/stderr 身份。
type RedrawChunk struct {
	Stream string `json:"stream"`
	Data   string `json:"data"`
}

type TerminalMessage struct {
	Type       string `json:"type"`
	InstanceID string `json:"instanceId,omitempty"`
	Data       string `json:"data,omitempty"`
	// Charset 仅 redecode 请求使用：utf8 / gbk。
	Charset string        `json:"charset,omitempty"`
	Chunks  []RedrawChunk `json:"chunks,omitempty"`
	Cols    int           `json:"cols,omitempty"`
	Rows    int           `json:"rows,omitempty"`
	State   string        `json:"state,omitempty"`
}

// TerminalSession 终端会话。
type TerminalSession struct {
	InstanceID string
	Permission string
	Conn       *websocket.Conn
	// writeMu 串行化该连接上的全部写。gorilla 连接只允许一个并发写者，
	// 而广播(多路输出泵)与欢迎/回放写可能同时落到同一连接——并发写会
	// 直接 panic 拖垮整个 Worker，绝非单个终端断开那么简单。
	writeMu sync.Mutex
}

// writeJSON 串行化写入一帧；调用方不得绕过它直接写 session.Conn。
func (t *TerminalSession) writeJSON(v any) error {
	t.writeMu.Lock()
	defer t.writeMu.Unlock()
	_ = t.Conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
	return t.Conn.WriteJSON(v)
}

// TerminalServer 终端 WebSocket 服务器。
type TerminalServer struct {
	// jwtSecret 终端一次性 token 校验密钥，secretMu 保护：CP 经注册/心跳下发新值时
	// 由 SetJWTSecret 热更新，与握手校验读并发安全。
	jwtSecret  string
	secretMu   sync.RWMutex
	upgrader   websocket.Upgrader
	tokens     *onetimetoken.Store
	mu         sync.RWMutex
	sessions   map[string][]*TerminalSession
	buffers    map[string]*outputChunkRing // per-instance 分块环形缓冲区
	onStdin    StdinHandler
	onResize   ResizeHandler
	onRedecode func(instanceID, charset string, publish func([]RedrawChunk)) bool

	// pingPeriod / pongWait 控制保活心跳，默认取包级常量；
	// pingPeriod<=0 禁用主动 ping、pongWait<=0 不设读超时（仅测试用于模拟「无心跳」链路）。
	pingPeriod time.Duration
	pongWait   time.Duration
	// outputLocks 按实例串行化普通输出与整屏重绘的发布顺序；引用计数随用随删，
	// 既不用条纹锁牵连无关实例，也不随建删循环积累锁对象。
	outputLocks   map[string]*outputLockEntry
	outputLocksMu sync.Mutex
}

// NewTerminalServer 创建终端服务器。
func NewTerminalServer(jwtSecret string) *TerminalServer {
	return &TerminalServer{
		jwtSecret: jwtSecret,
		tokens:    onetimetoken.NewStore(),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool { return true },
		},
		sessions:    make(map[string][]*TerminalSession),
		buffers:     make(map[string]*outputChunkRing),
		outputLocks: make(map[string]*outputLockEntry),
		pingPeriod:  wsPingPeriod,
		pongWait:    wsPongWait,
	}
}

// SetJWTSecret 热更新 token 校验密钥：CP 经注册/心跳下发新密钥时调用。
// 仅影响后续握手；已建立的会话不受影响（握手只校验一次）。
func (s *TerminalServer) SetJWTSecret(secret string) {
	s.secretMu.Lock()
	s.jwtSecret = secret
	s.secretMu.Unlock()
}

// currentJWTSecret 并发安全读取当前校验密钥。
func (s *TerminalServer) currentJWTSecret() string {
	s.secretMu.RLock()
	defer s.secretMu.RUnlock()
	return s.jwtSecret
}

// SetStdinHandler 设置 stdin 输入处理函数。
func (s *TerminalServer) SetStdinHandler(handler StdinHandler) {
	s.onStdin = handler
}

// SetRedecodeHandler 设置控制台编码重解回调。publish 由服务端提供，
// 回调必须在持有自身输出边界锁时调用它，保证快照到重绘之间无普通输出插队。
func (s *TerminalServer) SetRedecodeHandler(handler func(instanceID, charset string, publish func([]RedrawChunk)) bool) {
	s.onRedecode = handler
}

// SetResizeHandler 设置终端大小调整处理函数。
func (s *TerminalServer) SetResizeHandler(handler ResizeHandler) {
	s.onResize = handler
}

// Handler 返回 HTTP handler。
func (s *TerminalServer) Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tokenStr := r.URL.Query().Get("token")
		if tokenStr == "" {
			http.Error(w, "缺少 token", http.StatusUnauthorized)
			return
		}

		claims := jwt.MapClaims{}
		token, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
			return []byte(s.currentJWTSecret()), nil
		})
		if err != nil || !token.Valid {
			http.Error(w, "token 无效或已过期", http.StatusUnauthorized)
			return
		}

		instanceID, _ := claims["instanceId"].(string)
		permission, _ := claims["permission"].(string)

		if instanceID == "" {
			http.Error(w, "token 缺少 instanceId", http.StatusBadRequest)
			return
		}
		expiresAt, ok := terminalWSExpiresAt(claims)
		if !ok {
			http.Error(w, "token 缺少过期时间", http.StatusUnauthorized)
			return
		}
		if !s.tokens.Consume(tokenStr, expiresAt) {
			http.Error(w, "token 已被使用", http.StatusUnauthorized)
			return
		}

		conn, err := s.upgrader.Upgrade(w, r, nil)
		if err != nil {
			s.tokens.Release(tokenStr)
			slog.Error("WebSocket 升级失败", "error", err)
			return
		}

		session := &TerminalSession{
			InstanceID: instanceID,
			Permission: permission,
			Conn:       conn,
		}

		// 获取或创建该实例的共享环形缓冲区
		buf := s.getOrCreateBuffer(instanceID)

		s.addSession(instanceID, session)
		slog.Info("终端已连接", "instanceId", instanceID, "permission", permission, "remote", r.RemoteAddr)

		// 发送欢迎消息（addSession 之后广播即可达本连接，必须走串行写）
		if err := session.writeJSON(TerminalMessage{
			Type:       "stdout",
			InstanceID: instanceID,
			Data:       "已连接到实例 " + instanceID + "\r\n",
		}); err != nil {
			slog.Warn("发送终端欢迎消息失败", "instanceId", instanceID, "error", err)
			s.removeSession(instanceID, session)
			if closeErr := conn.Close(); closeErr != nil {
				slog.Debug("关闭终端连接失败", "instanceId", instanceID, "error", closeErr)
			}
			return
		}

		// 回放环形缓冲区中的历史输出；相邻同流分块合并减少帧数，流身份不丢。
		for _, chunk := range mergeAdjacentChunks(buf.ReadAll()) {
			if err := session.writeJSON(TerminalMessage{
				Type:       chunk.Stream,
				InstanceID: instanceID,
				Data:       chunk.Data,
			}); err != nil {
				slog.Warn("回放终端历史输出失败", "instanceId", instanceID, "error", err)
				s.removeSession(instanceID, session)
				if closeErr := conn.Close(); closeErr != nil {
					slog.Debug("关闭终端连接失败", "instanceId", instanceID, "error", closeErr)
				}
				return
			}
		}

		// 处理消息循环
		go s.handleSession(session)
	}
}

// handleSession 处理终端会话消息。
func (s *TerminalServer) handleSession(session *TerminalSession) {
	defer func() {
		s.removeSession(session.InstanceID, session)
		session.Conn.Close()
		slog.Info("终端已断开", "instanceId", session.InstanceID)
	}()

	conn := session.Conn
	// 保活心跳：pong 到达即续读超时，配合定时 ping 让空闲连接不被中间层判超时断开。
	if s.pongWait > 0 {
		if err := conn.SetReadDeadline(time.Now().Add(s.pongWait)); err != nil {
			slog.Debug("设置终端读取截止时间失败", "instanceId", session.InstanceID, "error", err)
			return
		}
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(s.pongWait))
		})
	}
	if s.pingPeriod > 0 {
		stop := make(chan struct{})
		defer close(stop)
		// WriteControl 可与其它写并发（gorilla 保证），无需与 Broadcast 的写互斥。
		go s.pingLoop(conn, stop)
	}

	for {
		_, msgBytes, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				slog.Warn("终端连接异常关闭", "instanceId", session.InstanceID, "error", err)
			}
			return
		}
		// 收到任意数据帧也视为对端存活，续读超时。
		if s.pongWait > 0 {
			if err := conn.SetReadDeadline(time.Now().Add(s.pongWait)); err != nil {
				slog.Debug("刷新终端读取截止时间失败", "instanceId", session.InstanceID, "error", err)
				return
			}
		}

		var msg TerminalMessage
		if err := json.Unmarshal(msgBytes, &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "stdin":
			if session.Permission == "write" && s.onStdin != nil {
				s.onStdin(session.InstanceID, msg.Data)
			}
		case "resize":
			if s.onResize != nil {
				s.onResize(session.InstanceID, msg.Cols, msg.Rows)
			}
		case "redecode":
			// 人工编码裁决：重放留存原始输出重解，整屏重绘所有观察者。
			// 与 stdin 同级要 write 权限——它翻转存活解码器并触达进程输出状态，不是只读动作。
			if session.Permission == "write" && s.onRedecode != nil {
				s.onRedecode(session.InstanceID, msg.Charset, func(chunks []RedrawChunk) {
					release := s.acquireOutputLock(session.InstanceID)
					defer release()
					s.ResetBuffer(session.InstanceID)
					s.BroadcastRedraw(session.InstanceID, chunks)
				})
			}
		}
	}
}

// pingLoop 定时向连接发送 WS ping 帧保活，直到 stop 关闭或写失败。
func (s *TerminalServer) pingLoop(conn *websocket.Conn, stop <-chan struct{}) {
	ticker := time.NewTicker(s.pingPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if err := conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait)); err != nil {
				return
			}
		}
	}
}

type outputLockEntry struct {
	mu   sync.Mutex
	refs int
}

func (s *TerminalServer) acquireOutputLock(instanceID string) func() {
	s.outputLocksMu.Lock()
	entry := s.outputLocks[instanceID]
	if entry == nil {
		entry = &outputLockEntry{}
		s.outputLocks[instanceID] = entry
	}
	entry.refs++
	s.outputLocksMu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		s.outputLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(s.outputLocks, instanceID)
		}
		s.outputLocksMu.Unlock()
	}
}

func mergeAdjacentChunks(chunks []RedrawChunk) []RedrawChunk {
	out := make([]RedrawChunk, 0, len(chunks))
	var data strings.Builder
	stream := ""
	started := false
	flush := func() {
		if started {
			out = append(out, RedrawChunk{Stream: stream, Data: data.String()})
			data.Reset()
		}
	}
	for _, chunk := range chunks {
		if started && chunk.Stream != stream {
			flush()
			started = false
		}
		stream = chunk.Stream
		started = true
		data.WriteString(chunk.Data)
	}
	flush()
	return out
}

// BroadcastRedraw 向所有观察者广播编码重绘分块，并把重绘后的可见文本写回共享环形缓冲区。
//
// 先写缓冲区、再发消息：顺序反过来时，客户端收到 redraw 后立刻读缓冲区会读到旧内容
// （重连回放与崩溃快照都读同一份缓冲）。写入是广播行为的一部分，必须先于对外可见。
func (s *TerminalServer) BroadcastRedraw(instanceID string, chunks []RedrawChunk) {
	// 先写共享环形缓冲区：它是重连回放与崩溃快照的真源，必须早于观察者收到消息。
	buf := s.getOrCreateBuffer(instanceID)
	buf.WriteChunks(chunks)

	s.mu.RLock()
	sessions := s.sessions[instanceID]
	s.mu.RUnlock()

	msg := TerminalMessage{
		Type:       "redraw",
		InstanceID: instanceID,
		Chunks:     chunks,
	}
	for _, session := range sessions {
		if err := session.writeJSON(msg); err != nil {
			slog.Warn("广播重绘消息失败", "instanceId", instanceID, "error", err)
		}
	}
}

// Broadcast 向指定实例的所有观察者广播消息，同时写入共享环形缓冲区。
//
// 先写缓冲区、再发消息（与 BroadcastRedraw 同序）：缓冲区是重连回放与崩溃快照的真源，
// 客户端收到消息后立即读缓冲时必须已经能看到这段输出。
func (s *TerminalServer) Broadcast(instanceID string, msgType, data string) {
	release := s.acquireOutputLock(instanceID)
	defer release()

	// 写入共享环形缓冲区（无论是否有连接）
	buf := s.getOrCreateBuffer(instanceID)
	buf.Write(msgType, data)

	s.mu.RLock()
	sessions := s.sessions[instanceID]
	s.mu.RUnlock()

	msg := TerminalMessage{
		Type:       msgType,
		InstanceID: instanceID,
		Data:       data,
	}

	for _, session := range sessions {
		if err := session.writeJSON(msg); err != nil {
			slog.Warn("广播消息失败", "instanceId", instanceID, "error", err)
		}
	}
}

func (s *TerminalServer) addSession(instanceID string, session *TerminalSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[instanceID] = append(s.sessions[instanceID], session)
}

func (s *TerminalServer) removeSession(instanceID string, session *TerminalSession) {
	s.mu.Lock()
	defer s.mu.Unlock()

	sessions := s.sessions[instanceID]
	for i, sess := range sessions {
		if sess == session {
			s.sessions[instanceID] = append(sessions[:i], sessions[i+1:]...)
			break
		}
	}
	if len(s.sessions[instanceID]) == 0 {
		delete(s.sessions, instanceID)
	}
}

// getOrCreateBuffer 获取或创建实例的共享环形缓冲区。
func (s *TerminalServer) getOrCreateBuffer(instanceID string) *outputChunkRing {
	s.mu.Lock()
	defer s.mu.Unlock()

	buf, ok := s.buffers[instanceID]
	if !ok {
		buf = newOutputChunkRing(64 * 1024)
		s.buffers[instanceID] = buf
	}
	return buf
}

// BufferedOutput 返回实例终端环形缓冲区当前内容的副本；实例尚无缓冲时返回 nil。
// 供崩溃快照截取尾部输出——只读旁路，不创建缓冲、不影响终端回放。
func (s *TerminalServer) BufferedOutput(instanceID string) []byte {
	s.mu.RLock()
	buf, ok := s.buffers[instanceID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	return []byte(buf.Text())
}

// ResetBuffer 清空实例的终端环形缓冲区（实例每次启动时调用缺陷修复）。
//
// 为什么必须在启动时清空：缓冲区对整个实例生命周期共享、不随重启轮转，于是上一轮运行的输出会
// 残留到下一轮。崩溃快照截取的是「缓冲区尾部」，若不清空就会把**上一轮**的崩溃文本
// 一并带上——分类器按优先级取词，会把本次崩溃误判成上一轮的原因（真机实测：注入端口占用，
// 因残留的 OutOfMemoryError 行仍在外加优先级更高，被误判为 oom）。
//
// 语义与「跳到本次启动」的终端回放一致：新一次运行即新纪元。只清已有缓冲、不创建
// （无缓冲时无需清，首次输出会自然建新的空缓冲）。
func (s *TerminalServer) ResetBuffer(instanceID string) {
	s.mu.RLock()
	buf, ok := s.buffers[instanceID]
	s.mu.RUnlock()
	if !ok {
		return
	}
	buf.Reset()
}

// GetSessionCount 获取指定实例的终端会话数。
func (s *TerminalServer) GetSessionCount(instanceID string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.sessions[instanceID])
}

func terminalWSExpiresAt(claims jwt.MapClaims) (time.Time, bool) {
	expiresAt, err := claims.GetExpirationTime()
	if err != nil || expiresAt == nil {
		return time.Time{}, false
	}
	return expiresAt.Time, true
}
