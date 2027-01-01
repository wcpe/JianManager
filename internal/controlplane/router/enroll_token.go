package router

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/wcpe/JianManager/internal/controlplane/middleware"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/version"
)

// EnrollInstallConfig 拼装一键安装命令所需的对外地址。
// 全部可选：留空字段在签发时按请求 Host 推断（适配同机/反代部署），显式配置可覆盖。
type EnrollInstallConfig struct {
	WorkerTLS bool
	// AdvertiseGRPC 对外公布的 CP gRPC 地址（host:port）。留空则由请求 Host + GRPCPort 推断。
	AdvertiseGRPC string
	// GRPCPort CP gRPC 端口，用于在 AdvertiseGRPC 留空时与请求 Host 拼装。
	GRPCPort int
	// ScriptBaseURL 安装脚本下载基址（scheme://host）。留空则用请求 scheme://Host。
	ScriptBaseURL string
	// BinaryURL Worker 二进制下载地址（可选）。非空则覆盖CP-local 默认下载 URL。
	BinaryURL string
}

// EnrollTokenHandler 节点 enrollment token 路由。
// 限平台管理员（挂在 admin 组）；签发/吊销写审计，detail 绝不含 token 明文。
type EnrollTokenHandler struct {
	svc     *service.EnrollTokenService
	audit   *service.AuditService
	install EnrollInstallConfig
	update  *service.SelfUpdateService
}

// NewEnrollTokenHandler 创建 enrollment token 路由处理器。
func NewEnrollTokenHandler(svc *service.EnrollTokenService, audit *service.AuditService, install EnrollInstallConfig, update *service.SelfUpdateService) *EnrollTokenHandler {
	return &EnrollTokenHandler{svc: svc, audit: audit, install: install, update: update}
}

// issueEnrollTokenRequest 签发请求体（全部可选）。
type issueEnrollTokenRequest struct {
	// NodeName 预设节点名；留空则注册时以 Worker 上报名生效。
	NodeName string `json:"nodeName"`
	// TTLMinutes token 有效期（分钟），<=0 取默认 30，超上限取上限（service 内收敛）。
	TTLMinutes int `json:"ttlMinutes"`
}

// Issue POST /nodes/enroll-token — 签发一次性、限时的 enrollment token，返回明文 + 一键安装命令。
func (h *EnrollTokenHandler) Issue(c *gin.Context) {
	var req issueEnrollTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "节点名称或有效期格式错误"})
		return
	}
	req.NodeName = strings.TrimSpace(req.NodeName)
	if utf8.RuneCountInString(req.NodeName) > 128 || strings.IndexFunc(req.NodeName, unicode.IsControl) >= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "INVALID_REQUEST", "message": "节点名最多 128 个字符，不能包含控制字符"})
		return
	}

	grpcAddr := h.resolveGRPCAddr(c)
	scriptBase := h.resolveScriptBase(c)
	var linuxDownloadURL, windowsDownloadURL string
	if !h.install.WorkerTLS {
		var downloadErr error
		linuxDownloadURL, windowsDownloadURL, downloadErr = h.installDownloadURLs(scriptBase)
		if downloadErr != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "签发 Worker 下载 token 失败"})
			return
		}

	}
	// 下载地址准备成功后再签发，避免失败时残留用户无法使用的接入凭据。
	uid := h.currentUserID(c)
	tok, plaintext, err := h.svc.Issue(req.NodeName, req.TTLMinutes, uid)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "签发 enrollment token 失败"})
		return
	}
	h.recordAudit(c, "node.enroll_token.create", map[string]any{
		"tokenId":     tok.ID,
		"tokenPrefix": tok.TokenPrefix,
		"nodeName":    tok.NodeName,
		"expiresAt":   tok.ExpiresAt,
	})

	// The legacy installer does not configure a trusted CA. Never issue a
	// plaintext bootstrap command for a TLS-only listener.
	c.Header("Cache-Control", "no-store")
	linux, windows := "", ""
	if !h.install.WorkerTLS {
		linux = buildLinuxInstallCommand(scriptBase, grpcAddr, plaintext, tok.NodeName, linuxDownloadURL)
		windows = buildWindowsInstallCommand(scriptBase, grpcAddr, plaintext, tok.NodeName, windowsDownloadURL)
	}
	c.JSON(http.StatusCreated, gin.H{
		"workerTLS":             h.install.WorkerTLS,
		"token":                 plaintext, // 明文，仅此次返回、不可二次读取
		"tokenId":               tok.ID,
		"tokenPrefix":           tok.TokenPrefix,
		"expiresAt":             tok.ExpiresAt,
		"nodeName":              tok.NodeName,
		"controlPlaneGrpc":      grpcAddr,
		"scriptBaseUrl":         scriptBase, // CP 托管安装脚本的基址，供前端拼「手动安装步骤」兜底命令
		"installCommandLinux":   linux,
		"installCommandWindows": windows,
	})
}

// List GET /nodes/enroll-tokens — 列出 token 元数据（无明文）。
func (h *EnrollTokenHandler) List(c *gin.Context) {
	tokens, err := h.svc.List()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "查询 enrollment token 失败"})
		return
	}
	c.JSON(http.StatusOK, tokens)
}

// Revoke DELETE /nodes/enroll-tokens/:id — 吊销未消费的 token。
func (h *EnrollTokenHandler) Revoke(c *gin.Context) {
	id, err := parseID(c)
	if err != nil {
		return
	}
	if err := h.svc.Revoke(id); err != nil {
		if errors.Is(err, service.ErrEnrollTokenNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "ENROLL_TOKEN_NOT_FOUND", "message": "enrollment token 不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "INTERNAL_ERROR", "message": "吊销 enrollment token 失败"})
		return
	}
	h.recordAudit(c, "node.enroll_token.revoke", map[string]any{"tokenId": id})
	c.JSON(http.StatusOK, gin.H{"message": "已吊销"})
}

// resolveGRPCAddr 解析对外公布的 CP gRPC 地址：优先显式配置，否则按请求 Host 主机名 + GRPCPort 推断。
func (h *EnrollTokenHandler) resolveGRPCAddr(c *gin.Context) string {
	if h.install.AdvertiseGRPC != "" {
		return h.install.AdvertiseGRPC
	}
	host := requestHostname(c)
	port := h.install.GRPCPort
	if port <= 0 {
		port = 9100
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// resolveScriptBase 解析安装脚本下载基址：优先显式配置，否则用请求的 scheme://Host。
func (h *EnrollTokenHandler) resolveScriptBase(c *gin.Context) string {
	if h.install.ScriptBaseURL != "" {
		return strings.TrimRight(h.install.ScriptBaseURL, "/")
	}
	scheme := "http"
	if c.Request.TLS != nil || strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return fmt.Sprintf("%s://%s", scheme, c.Request.Host)
}

func (h *EnrollTokenHandler) installDownloadURLs(scriptBase string) (string, string, error) {
	if h.install.BinaryURL != "" || h.update == nil {
		return h.install.BinaryURL, h.install.BinaryURL, nil
	}
	downloadURL, err := h.buildInstallWorkerAssetURLTemplate(scriptBase)
	if err != nil {
		return "", "", err
	}
	return downloadURL, downloadURL, nil
}

func (h *EnrollTokenHandler) buildInstallWorkerAssetURLTemplate(scriptBase string) (string, error) {
	token, err := h.update.IssueWorkerAssetToken(service.WorkerAssetTokenScope{
		Version: version.Version,
		OS:      "*",
		Arch:    "*",
		Purpose: service.WorkerAssetPurposeInstall,
	})
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(strings.TrimSpace(scriptBase), "/")
	if base == "" {
		return "", errors.New("CP Worker 资产下载基址为空")
	}
	return fmt.Sprintf("%s/worker-assets/%s/{os}/{arch}/worker?token=%s",
		base,
		url.PathEscape(version.Version),
		url.QueryEscape(token),
	), nil
}

// currentUserID 取当前登录用户 ID（审计用）；缺失返回 0。
func (h *EnrollTokenHandler) currentUserID(c *gin.Context) uint {
	v, _ := c.Get(middleware.CtxUserID)
	id, _ := v.(uint)
	return id
}

// recordAudit 记录 enrollment token 破坏性操作审计（detail 仅含可公开元数据，绝不含明文）。
func (h *EnrollTokenHandler) recordAudit(c *gin.Context, action string, detail map[string]any) {
	if h.audit == nil {
		return
	}
	h.audit.RecordSafe(h.currentUserID(c), action, "node_enroll_token", "", marshalAuditDetail(detail), c.ClientIP())
}

// RegisterRoutes 注册 enrollment token 路由（由路由层校验 node.manage）。
func (h *EnrollTokenHandler) RegisterRoutes(rg *gin.RouterGroup) {
	nodes := rg.Group("/nodes")
	{
		nodes.POST("/enroll-token", h.Issue)
		nodes.GET("/enroll-tokens", h.List)
		nodes.DELETE("/enroll-tokens/:id", h.Revoke)
	}
}

// requestHostname 取请求 Host 的主机名（剥离端口）。
func requestHostname(c *gin.Context) string {
	host := c.Request.Host
	if i := strings.LastIndex(host, ":"); i > 0 {
		// 仅在确为 host:port（非 IPv6 字面量裸写）时剥离端口。
		if !strings.Contains(host[:i], "]") && !strings.Contains(host[:i], ":") {
			host = host[:i]
		}
	}
	if host == "" {
		host = "localhost"
	}
	return host
}

// buildLinuxInstallCommand 拼 Linux/macOS 一键安装命令（curl 拉脚本 | sh）。
func buildLinuxInstallCommand(scriptBase, grpcAddr, token, nodeName, binaryURL string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "curl -fsSL %s | sh -s -- --control-plane %s --token %s", shellSingleQuote(scriptBase+"/install-worker.sh"), shellSingleQuote(grpcAddr), token)
	if nodeName != "" {
		fmt.Fprintf(&b, " --name %s", shellSingleQuote(nodeName))
	}
	if binaryURL != "" {
		fmt.Fprintf(&b, " --download-url %s", shellSingleQuote(binaryURL))
	}
	return b.String()
}

// buildWindowsInstallCommand 拼 Windows 一键安装命令（iex 求值脚本「内容字符串」后调函数）。
//
// 关键：必须 `iex (iwr ...).Content`（喂内容字符串），不得 `iwr ... | iex`（把响应对象管道给 iex）。
// 后者经 BasicHtmlWebResponseObject 串化会损坏 UTF-8（CJK）正文，PowerShell 7.x 解析在含中文的
// 字符串插值行报「Variable reference is not valid ':'」、函数从未定义（FIX-1，真机 PS 7.6 复现）。
func buildWindowsInstallCommand(scriptBase, grpcAddr, token, nodeName, binaryURL string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "iex (iwr %s -UseBasicParsing).Content; Install-JianManagerWorker -ControlPlane %s -Token %s", powershellSingleQuote(scriptBase+"/install-worker.ps1"), powershellSingleQuote(grpcAddr), token)
	if nodeName != "" {
		fmt.Fprintf(&b, " -Name %s", powershellSingleQuote(nodeName))
	}
	if binaryURL != "" {
		fmt.Fprintf(&b, " -DownloadUrl %s", powershellSingleQuote(binaryURL))
	}
	return b.String()
}

func shellSingleQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "'\"'\"'") + "'"
}

func powershellSingleQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", "''") + "'"
}
