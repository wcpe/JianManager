package service

import (
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TerminalService 终端连接服务。
func (s *TerminalService) SetDeployment(d *Deployment) { s.deployment = d }

type TerminalService struct {
	deployment *Deployment
	db         *gorm.DB
	jwtSecret  string
	baseURL    string // CP 自身地址（用于代理 WS URL）
}

// NewTerminalService 创建终端服务。
// baseURL 为 CP 的外部可访问地址（如 http://localhost:8080），用于构造代理 WS URL。
func NewTerminalService(db *gorm.DB, jwtSecret, baseURL string) *TerminalService {
	return &TerminalService{db: db, jwtSecret: jwtSecret, baseURL: baseURL}
}

// TerminalToken 终端连接 token 响应。
type TerminalToken struct {
	Permission string `json:"permission"`
	Token      string `json:"token"`
	WSURL      string `json:"wsUrl"`
	ExpiresIn  int    `json:"expiresIn"`
}

// IssueToken 签发一次性终端连接 token（30s 有效期）。
// requestHost 为浏览器请求的 Host 头，secure 表示访问是否经 TLS（HTTPS 直连或反代标注），
// 二者共同决定 WS URL 的 host 与 ws/wss scheme；requestHost 空值回退到 baseURL。
func (s *TerminalService) IssueToken(instanceID uint, permission, requestHost string, secure bool) (*TerminalToken, error) {
	// 验证实例存在
	var instance model.Instance
	if err := s.db.First(&instance, instanceID).Error; err != nil {
		return nil, ErrInstanceNotFound
	}

	// 终端原始输入可以分帧，无法按命令原子复核重启意图。正式服只签只读会话。
	if s.deployment.protects(&instance) || opHold(s.db, instance.ID) {
		permission = "read"
	}

	// 获取节点信息
	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return nil, ErrNodeNotFound
	}

	// 签发 30s 有效期的一次性 token，仅用于完成一次 WS 握手。
	// 连接建立后不再重复校验，长时间终端会话由已建立的 WebSocket 自身承载。
	// jti 保证每次签发结果唯一：claims 若无随机成分，同一秒内两次签发会得到
	// 字节相同的 JWT，配合一次性 used-set 会误伤断线后同秒重取 token 的重连。
	now := time.Now()
	const terminalTokenTTL = 30 * time.Second
	claims := jwt.MapClaims{
		"jti":        uuid.NewString(),
		"instanceId": instance.UUID,
		"permission": permission, // read 或 write
		"exp":        now.Add(terminalTokenTTL).Unix(),
		"iat":        now.Unix(),
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	tokenStr, err := token.SignedString([]byte(s.jwtSecret))
	if err != nil {
		return nil, fmt.Errorf("签发终端 token 失败: %w", err)
	}

	// WS URL 指向 CP 代理端点（浏览器 → CP → Worker），按浏览器访问的 Host 与协议构造，
	// 支持生产环境非 localhost 访问；scheme 跟随访问协议，避免 HTTPS 页面连 ws 被浏览器按混合内容拦截。
	wsURL := buildTerminalWSURL(s.baseURL, requestHost, secure)

	return &TerminalToken{
		Token:      tokenStr,
		Permission: permission,
		WSURL:      wsURL,
		ExpiresIn:  int(terminalTokenTTL.Seconds()),
	}, nil
}

// buildTerminalWSURL 构造终端代理 WS URL。
// requestHost 非空时按其访问协议选择 scheme（secure → wss，否则 ws），避免 HTTPS 页面连 ws 被混合内容策略拦截；
// requestHost 为空时回退到配置的 baseURL（已含 scheme，不再追加）。
func buildTerminalWSURL(baseURL, requestHost string, secure bool) string {
	if requestHost == "" {
		return fmt.Sprintf("%s/ws/terminal", baseURL)
	}
	scheme := "ws"
	if secure {
		scheme = "wss"
	}
	return fmt.Sprintf("%s://%s/ws/terminal", scheme, requestHost)
}

// GetWorkerSession 返回实例所在节点 UUID，供 gRPC TerminalSession 隧道桥按节点取客户端。
func (s *TerminalService) GetWorkerSession(instanceUUID string) (nodeUUID string, err error) {
	var instance model.Instance
	if err := s.db.Where("uuid = ?", instanceUUID).First(&instance).Error; err != nil {
		return "", ErrInstanceNotFound
	}

	var node model.Node
	if err := s.db.First(&node, instance.NodeID).Error; err != nil {
		return "", ErrNodeNotFound
	}

	return node.UUID, nil
}

func (s *TerminalService) terminalInputAllowed(id string) bool {
	var inst model.Instance
	return s != nil && s.db != nil && id != "" && s.db.Select("id", "uuid", "tags").Where("uuid=?", id).First(&inst).Error == nil && !s.deployment.protects(&inst) && !opHold(s.db, inst.ID)
}
