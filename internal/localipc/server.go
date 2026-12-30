package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

type Handler func(context.Context, Request) (any, error)

type Server struct {
	Listener       net.Listener
	Identity       Identity
	Handler        Handler
	RequestTimeout time.Duration
	ctx            context.Context
	cancel         context.CancelFunc
	started        atomic.Bool
	done           chan struct{}
	closeOnce      sync.Once
	closeErr       error
}

func NewServer(listener net.Listener, identity Identity, handler Handler) (*Server, error) {
	if listener == nil {
		return nil, fmt.Errorf("本机管理服务缺少 listener")
	}
	if handler == nil {
		return nil, fmt.Errorf("本机管理服务缺少 handler")
	}
	if identity.Generation == 0 {
		return nil, fmt.Errorf("本机管理服务缺少运行代次")
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{Listener: listener, Identity: identity, Handler: handler,
		RequestTimeout: DefaultRequestTimeout, ctx: ctx, cancel: cancel, done: make(chan struct{})}, nil
}

func (s *Server) Serve(ctx context.Context) error {
	if !s.started.CompareAndSwap(false, true) {
		return net.ErrClosed
	}
	defer close(s.done)
	if ctx == nil {
		ctx = context.Background()
	}
	stop := context.AfterFunc(ctx, s.shutdown)
	defer stop()
	// 由接受循环独占 Add 与 Wait，避免关停时新连接在 Wait 之后才加入。
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, 32)
	for {
		conn, err := s.Listener.Accept()
		if err != nil {
			if s.ctx.Err() != nil || ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return nil
			}
			s.shutdown()
			return fmt.Errorf("接受本机管理连接: %w", err)
		}
		select {
		case slots <- struct{}{}:
			wg.Go(func() {
				defer func() { <-slots }()
				s.serveConn(conn)
			})
		default:
			_ = conn.Close()
		}
	}
}

func (s *Server) shutdown() {
	s.closeOnce.Do(func() {
		s.cancel()
		s.closeErr = s.Listener.Close()
	})
}

func (s *Server) Close() error {
	s.shutdown()
	// Close 可能早于 Start 启动的协程，甚至没有调用过 Serve。
	if s.started.CompareAndSwap(false, true) {
		close(s.done)
	}
	<-s.done
	return s.closeErr
}

func (s *Server) serveConn(conn net.Conn) {
	defer conn.Close()
	timeout := s.RequestTimeout
	if timeout <= 0 {
		timeout = DefaultRequestTimeout
	}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return
	}
	// 中止正在读帧的连接。仅操作截止时间，避免与系统身份核对并发关闭原生句柄。
	stop := context.AfterFunc(s.ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	var req Request
	if err := DecodeFrame(conn, &req); err != nil || s.ctx.Err() != nil {
		return
	}
	granted, err := clientPermission(conn)
	if err == nil {
		err = authorize(&req, s.Identity, granted)
	}
	if err != nil {
		_ = EncodeFrame(conn, Response{Handshake: s.Identity.Handshake(req.RequestID, PermissionRead), Error: protocolError(err)})
		return
	}
	if req.Action == "commit_stop" {
		timeout = commitStopTimeout
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil || ctx.Err() != nil {
		return
	}
	var callbacks []func(bool)
	ctx = context.WithValue(ctx, afterResponseKey{}, &callbacks)
	sent := false
	defer func() {
		for _, callback := range callbacks {
			callback(sent)
		}
	}()
	payload, err := s.Handler(ctx, req)
	if ctx.Err() != nil {
		return
	}
	resp := Response{Handshake: s.Identity.Handshake(req.RequestID, req.Permission), OK: err == nil}
	if err != nil {
		resp.Error = protocolError(err)
	} else if payload != nil {
		if resp.Payload, err = json.Marshal(payload); err != nil {
			resp.OK = false
			resp.Error = &ProtocolError{Code: ErrorInternal, Message: "编码本机管理响应失败"}
		}
	}
	sent = EncodeFrame(conn, resp) == nil && resp.OK
}

func authorize(req *Request, server Identity, granted Permission) error {
	if req.Generation == 0 && discoversGeneration(req.Action) {
		req.Generation = server.Generation
	}
	if err := ValidateHandshake(req.Handshake, Expectation{Identity: server}); err != nil {
		return err
	}
	required, err := actionPermission(server.Role, req.Action)
	if err != nil {
		return err
	}
	// 请求只能缩小系统授予的权限。即使管理员在查状态，处理器也只能看到 read。
	if !PermissionAllows(granted, req.Permission) || !PermissionAllows(req.Permission, required) {
		return permissionDenied()
	}
	req.Permission = required
	return nil
}

func protocolError(err error) *ProtocolError {
	var pe *ProtocolError
	if errors.As(err, &pe) {
		return pe
	}
	return &ProtocolError{Code: ErrorInternal, Message: "本机管理操作失败"}
}

type afterResponseKey struct{}

// AfterResponse 由处理器在返回前同步登记，用于在成功回执写出后关停服务或回收未送达的准备凭据。
// 直接调用处理器时没有传输层，视为已交付。
func AfterResponse(ctx context.Context, fn func(sent bool)) {
	if callbacks, ok := ctx.Value(afterResponseKey{}).(*[]func(bool)); ok {
		*callbacks = append(*callbacks, fn)
		return
	}
	fn(true)
}
