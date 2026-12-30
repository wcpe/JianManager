package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
)

// Dial 即使没有系统服务 PID，也要由操作系统核对服务端账号。
func Dial(ctx context.Context, address string) (net.Conn, error) {
	return dialServer(ctx, address, 0)
}

func dialServer(ctx context.Context, address string, pid int) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, DefaultDialTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var started uint64
	if pid > 0 {
		var err error
		if started, err = processStart(pid); err != nil {
			if errors.Is(err, os.ErrPermission) {
				return nil, permissionDenied()
			}
			return nil, targetMismatch()
		}
	}
	conn, serverPID, err := platformDial(ctx, address)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, os.ErrPermission) || IsCode(err, ErrorPermissionDenied) {
			return nil, permissionDenied()
		}
		return nil, &ProtocolError{Code: ErrorUnavailable, Message: "本机管理服务不可用"}
	}
	// 在发送任何请求之前排除错误端点及建连期间的 PID 复用。
	if pid > 0 {
		if current, err := processStart(pid); err != nil || current != started || serverPID != pid {
			_ = conn.Close()
			return nil, targetMismatch()
		}
	}
	return conn, nil
}

// Call 只调用一个目标，不在端点或代次变化后重试写操作。
func Call(ctx context.Context, runDir string, identity Identity, pid int, action string, payload, out any) (uint64, error) {
	permission, err := actionPermission(identity.Role, action)
	if err != nil {
		return 0, err
	}
	if identity.Generation == 0 && !discoversGeneration(action) {
		return 0, &ProtocolError{Code: ErrorGenerationMismatch, Message: "请先查询本机服务运行代次"}
	}
	req, err := NewRequest(identity, permission, action, payload)
	if err != nil {
		return 0, err
	}
	timeout := DefaultRequestTimeout
	if action == "commit_stop" {
		timeout = commitStopTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	address := Endpoint(runDir, identity.DeploymentID, identity.Role, identity.NodeID)
	conn, err := dialServer(ctx, address, pid)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return 0, err
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var resp Response
	if err = EncodeFrame(conn, req); err == nil {
		err = DecodeFrame(conn, &resp)
	}
	if err != nil {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if errors.Is(err, os.ErrDeadlineExceeded) {
			return 0, context.DeadlineExceeded
		}
		return 0, fmt.Errorf("本机管理请求失败: %w", err)
	}
	if err := validateResponse(identity, req, resp); err != nil {
		return 0, err
	}
	if out != nil {
		if err := json.Unmarshal(resp.Payload, out); err != nil {
			return 0, fmt.Errorf("解析本机管理响应: %w", err)
		}
	}
	return resp.Generation, nil
}

func validateResponse(identity Identity, req Request, resp Response) error {
	if resp.RequestID != req.RequestID {
		return &ProtocolError{Code: ErrorTargetMismatch, Message: "本机管理响应的请求标识不一致"}
	}
	if identity.Generation == 0 && discoversGeneration(req.Action) {
		identity.Generation = resp.Generation
	}
	if err := ValidateHandshake(resp.Handshake, Expectation{Identity: identity}); err != nil {
		return err
	}
	if resp.Error != nil {
		return resp.Error
	}
	if resp.Generation == 0 {
		return &ProtocolError{Code: ErrorGenerationMismatch, Message: "本机管理响应缺少运行代次"}
	}
	if !resp.OK || resp.Permission != req.Permission {
		return &ProtocolError{Code: ErrorInvalidRequest, Message: "无效的本机管理响应"}
	}
	return nil
}
