package service

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// OAuth 授权服务器的错误与常量。
//
// 这套服务为「外部客户端接 MCP」提供支持：那类客户端不支持长期
// Token，只认 OAuth 2.1 的 Authorization Code + PKCE。它与既有 jmut_/jmat_
// 体系并存而非取代——人类 JWT 与 Agent Token 的既有链路一行不改。
var (
	ErrOAuthInvalidClient       = errors.New("oauth: 客户端不存在或未注册")
	ErrOAuthInvalidRedirect     = errors.New("oauth: 回调地址不在白名单")
	ErrOAuthInvalidGrant        = errors.New("oauth: 授权码或刷新令牌无效")
	ErrOAuthInvalidCodeVerifier = errors.New("oauth: PKCE 校验失败")
	ErrOAuthCodeExpired         = errors.New("oauth: 授权码已过期")
	ErrOAuthCodeUsed            = errors.New("oauth: 授权码已被使用")
	ErrOAuthUnsupportedGrant    = errors.New("oauth: 不支持的 grant_type")
	ErrOAuthRefreshRevoked      = errors.New("oauth: 刷新令牌已撤销")
	ErrOAuthInvalidResource     = errors.New("oauth: resource 不是受保护 MCP 资源")
)

// OAuth 授权码与令牌的默认有效期。
const (
	OAuthAuthorizationCodeTTL = 60 * time.Second
	OAuthAccessTokenTTL       = time.Hour
	OAuthRefreshTokenTTL      = 30 * 24 * time.Hour
	OAuthReadScope            = "mcp:read"
	OAuthWriteScope           = "mcp:write"
	// OAuthDefaultScope 未显式申请时的默认范围：只读权限。
	OAuthDefaultScope = OAuthReadScope
)

// OAuthService 外部连接器的授权服务器。
//
// 密钥处理沿用项目既有手法：从主 JWT 密钥派生专用子密钥，绝不复用同一份
// 明文密钥做两种签名——这样即使 access token 签名密钥泄露，也无法伪造用户 JWT。
type OAuthService struct {
	db               *gorm.DB
	signKey          []byte
	issuerURL        string
	managementOrigin func() string
	// settings 平台设置读取器（oauth.* TTL 覆盖）；nil 时用代码常量默认。
	settings SettingsReader
}

// NewOAuthService 创建服务。
//
// issuerURL 必须与客户端实际访问的地址一致（客户端会校验 issuer 与发现
// 端点返回的地址相符），因此由调用方按请求 Host 或配置给出。
// SetSettingsReader 注入平台设置读取器（oauth.auth_code_ttl / access_token_ttl / refresh_token_ttl）。
// 读取点在新签发时，落库即时生效、只影响新签发；已签发凭据的 exp 不变。
func (s *OAuthService) SetSettingsReader(r SettingsReader) { s.settings = r }

// oauthDurationSetting 取某个 TTL 设置的生效值；未注入/值非法时回落常量默认。
func (s *OAuthService) oauthDurationSetting(key string, fallback time.Duration) time.Duration {
	if s.settings == nil {
		return fallback
	}
	d, err := time.ParseDuration(strings.TrimSpace(s.settings.EffectiveValue(key)))
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

// authCodeTTL / accessTokenTTL / refreshTokenTTL 取当前生效的 OAuth 有效期。
func (s *OAuthService) authCodeTTL() time.Duration {
	return s.oauthDurationSetting(SettingKeyOAuthAuthCodeTTL, OAuthAuthorizationCodeTTL)
}
func (s *OAuthService) accessTokenTTL() time.Duration {
	return s.oauthDurationSetting(SettingKeyOAuthAccessTTL, OAuthAccessTokenTTL)
}
func (s *OAuthService) refreshTokenTTL() time.Duration {
	return s.oauthDurationSetting(SettingKeyOAuthRefreshTTL, OAuthRefreshTokenTTL)
}

func NewOAuthService(db *gorm.DB, jwtSecret, issuerURL string) *OAuthService {
	return &OAuthService{
		db:        db,
		signKey:   deriveOAuthSigningKey(jwtSecret),
		issuerURL: strings.TrimSuffix(issuerURL, "/"),
	}
}

// Issuer 返回配置固定的 issuer。
//
// issuer 必须是不可变的部署身份：OAuth 客户端会把它与发现端点、令牌 iss
// 逐项比对；若按请求 Host 动态改写进程级字段，反向代理后的任意 Host 头都能
// 让已签发令牌验发方失败，且并发请求之间存在数据竞争。
func (s *OAuthService) Issuer() string {
	if s.managementOrigin != nil {
		if origin := s.managementOrigin(); origin != "" {
			return origin
		}
	}
	return s.issuerURL
}

// SetManagementOrigin is configured once at startup and reads only a committed
// administrator-confirmed origin. Request headers never influence this value.
func (s *OAuthService) SetManagementOrigin(origin func() string) { s.managementOrigin = origin }

// ResourceURI 返回本授权服务器保护的 MCP 资源标识（RFC 8707/9728）。
func (s *OAuthService) ResourceURI() string {
	return strings.TrimSuffix(s.Issuer(), "/") + "/api/v1/mcp"
}

// ResourceURIs 返回本授权服务器保护的 MCP 资源标识集合。
// Streamable HTTP 根端点与 SSE 建连端点都是客户端会真实访问的资源；
// RFC 8707 的 resource 必须匹配实际目标，不能只认逻辑根路径。
func (s *OAuthService) ResourceURIs() []string {
	base := s.ResourceURI()
	return []string{base, base + "/sse"}
}

func (s *OAuthService) validResource(resource string) bool {
	for _, item := range s.ResourceURIs() {
		if resource == item {
			return true
		}
	}
	return false
}

// ValidateResource 校验客户端声明的 resource 是否确为本服务的 MCP 端点。
func (s *OAuthService) ValidateResource(resource string) error {
	if resource == "" || !s.validResource(resource) {
		return ErrOAuthInvalidResource
	}
	return nil
}

// ValidateScope 校验申请 scope。未知 scope 必须拒绝而不是静默降级。
func (s *OAuthService) ValidateScope(scope string) error {
	if scope == "" {
		return nil
	}
	seen := map[string]struct{}{}
	for _, item := range strings.Fields(scope) {
		if item != OAuthReadScope && item != OAuthWriteScope {
			return fmt.Errorf("oauth: 不支持的 scope %q", item)
		}
		if _, dup := seen[item]; dup {
			return fmt.Errorf("oauth: scope %q 重复", item)
		}
		seen[item] = struct{}{}
	}
	return nil
}

// OAuthScopeAllowsWrite 判断授权范围是否包含写能力。
// 空 scope 在签发时已归一为默认只读；这里仍按只读处理以保持 fail-closed。
func OAuthScopeAllowsWrite(scope string) bool {
	for _, item := range strings.Fields(scope) {
		if item == OAuthWriteScope {
			return true
		}
	}
	return false
}

// OAuthReadCapabilities 过滤 OAuth 只读授权允许保留的 agent 能力。
func OAuthReadCapabilities(capabilities []string) []string {
	out := make([]string, 0, len(capabilities))
	for _, capability := range capabilities {
		switch capability {
		case AgentCapabilityNodeRead, AgentCapabilityInstanceRead, AgentCapabilityFileRead, AgentCapabilityBotRead,
			AgentCapabilityObservabilityRead, AgentCapabilitySystemRead, AgentCapabilityTaskRead, AgentCapabilityAlertRead:
			out = append(out, capability)
		}
	}
	return out
}

// deriveOAuthSigningKey 从主密钥派生 OAuth 专用签名子密钥。
//
// 用 HMAC(master, "jm/oauth/access-token") 而不是直接复用 master：
// 单向派生保证从子密钥反推不出主密钥，不同用途之间也无法互相伪造。
func deriveOAuthSigningKey(jwtSecret string) []byte {
	mac := hmac.New(sha256.New, []byte(jwtSecret))
	mac.Write([]byte("jm/oauth/access-token/v1"))
	return mac.Sum(nil)
}

// randomToken 生成 URL 安全的随机串。
func randomToken(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken 计算令牌哈希（只存哈希，不存明文）。
func hashToken(plaintext string) string {
	sum := sha256.Sum256([]byte(plaintext))
	return hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// 动态客户端注册（RFC 7591）
// ---------------------------------------------------------------------------

// OAuthClientRegistration 注册请求（RFC 7591 字段）。
type OAuthClientRegistration struct {
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// OAuthClientRegistered 注册结果，含仅出现一次的明文 secret。
type OAuthClientRegistered struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientName              string   `json:"client_name"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

// RegisterClient 动态注册客户端。
//
// 只接受 https 回调（localhost 例外）：OAuth 授权码经重定向传递，明文 http
// 回调在公网可被旁路截获。外部客户端一律给 https 回调。
func (s *OAuthService) RegisterClient(req OAuthClientRegistration, ip string) (*OAuthClientRegistered, error) {
	if len(req.RedirectURIs) == 0 {
		return nil, fmt.Errorf("缺少 redirect_uris")
	}
	for _, u := range req.RedirectURIs {
		if err := validateRedirectURI(u); err != nil {
			return nil, err
		}
	}
	grantTypes := req.GrantTypes
	if len(grantTypes) == 0 {
		grantTypes = []string{"authorization_code", "refresh_token"}
	}
	responseTypes := req.ResponseTypes
	if len(responseTypes) == 0 {
		responseTypes = []string{"code"}
	}

	clientID, err := randomToken(24)
	if err != nil {
		return nil, err
	}
	// 默认公开客户端：连接器无法妥善保存 secret，强制 PKCE 更实际。
	public := req.TokenEndpointAuthMethod == "" || req.TokenEndpointAuthMethod == "none"
	var secret, secretHash string
	if !public {
		if secret, err = randomToken(32); err != nil {
			return nil, err
		}
		secretHash = hashToken(secret)
	}

	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "未命名客户端"
	}

	rec := &model.OAuthClient{
		ClientID:         clientID,
		ClientSecretHash: secretHash,
		ClientName:       name,
		RedirectURIs:     strings.Join(req.RedirectURIs, "\n"),
		GrantTypes:       strings.Join(grantTypes, " "),
		ResponseTypes:    strings.Join(responseTypes, " "),
		Public:           public,
		CreatedByIP:      ip,
	}
	if err := s.db.Create(rec).Error; err != nil {
		return nil, fmt.Errorf("保存客户端失败: %w", err)
	}

	out := &OAuthClientRegistered{
		ClientID:      clientID,
		ClientSecret:  secret,
		ClientName:    name,
		RedirectURIs:  req.RedirectURIs,
		GrantTypes:    grantTypes,
		ResponseTypes: responseTypes,
	}
	if public {
		out.TokenEndpointAuthMethod = "none"
	} else {
		out.TokenEndpointAuthMethod = "client_secret_post"
	}
	return out, nil
}

// validateRedirectURI 校验回调地址：必须 https，或指向本机。
func validateRedirectURI(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("redirect_uri 非法: %s", raw)
	}
	if u.Scheme == "https" {
		return nil
	}
	// 本机回环允许 http：桌面客户端的常规做法（RFC 8252 §7.3）。
	if u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1") {
		return nil
	}
	return fmt.Errorf("redirect_uri 必须是 https（本机回环除外）: %s", raw)
}

// GetClient 读取客户端。
func (s *OAuthService) GetClient(clientID string) (*model.OAuthClient, error) {
	var c model.OAuthClient
	if err := s.db.Where("client_id = ?", clientID).First(&c).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrOAuthInvalidClient
		}
		return nil, err
	}
	return &c, nil
}

// ValidateRedirect 校验回调地址是否在客户端白名单内（精确匹配，不做前缀匹配）。
func (s *OAuthService) ValidateRedirect(c *model.OAuthClient, redirectURI string) error {
	for _, allowed := range strings.Split(c.RedirectURIs, "\n") {
		if allowed == "" {
			continue
		}
		if subtle.ConstantTimeCompare([]byte(allowed), []byte(redirectURI)) == 1 {
			return nil
		}
	}
	return ErrOAuthInvalidRedirect
}

// VerifyClientSecret 校验机密客户端的 secret；公开客户端恒通过。
func (s *OAuthService) VerifyClientSecret(c *model.OAuthClient, secret string) error {
	if c.Public {
		return nil
	}
	if c.ClientSecretHash == "" {
		return ErrOAuthInvalidClient
	}
	if subtle.ConstantTimeCompare([]byte(hashToken(secret)), []byte(c.ClientSecretHash)) != 1 {
		return ErrOAuthInvalidClient
	}
	return nil
}

// ---------------------------------------------------------------------------
// 授权码签发与兑换
// ---------------------------------------------------------------------------

// IssueAuthorizationCode 在用户同意后签发一次性授权码。
func (s *OAuthService) IssueAuthorizationCode(clientID string, userID uint, redirectURI, scope, resource, challenge, challengeMethod string) (string, error) {
	// 授权确认与令牌兑换都必须保持同一条 PKCE 边界；只在 GET 展示页校验
	// 会让攻击者绕过页面直接 POST 确认，拿到无 PKCE 绑定的授权码。
	if challenge == "" || challengeMethod != "S256" {
		return "", ErrOAuthInvalidCodeVerifier
	}
	if err := s.ValidateScope(scope); err != nil {
		return "", err
	}
	if err := s.ValidateResource(resource); err != nil {
		return "", err
	}
	code, err := randomToken(32)
	if err != nil {
		return "", err
	}
	if scope == "" {
		scope = OAuthDefaultScope
	}
	sessionID, err := randomToken(16)
	if err != nil {
		return "", err
	}
	rec := &model.OAuthAuthorizationCode{
		Code:                code,
		ClientID:            clientID,
		UserID:              userID,
		RedirectURI:         redirectURI,
		CodeChallenge:       challenge,
		CodeChallengeMethod: challengeMethod,
		Scope:               scope,
		SessionID:           sessionID,
		Resource:            resource,
		ExpiresAt:           time.Now().Add(s.authCodeTTL()),
	}
	if err := s.db.Create(rec).Error; err != nil {
		return "", fmt.Errorf("保存授权码失败: %w", err)
	}
	return code, nil
}

func oauthGrantRevoked(db *gorm.DB, userID uint, clientID, sessionID string) (bool, error) {
	var count int64
	if err := db.Model(&model.OAuthGrantRevocation{}).
		Where("user_id = ? AND client_id = ? AND session_id = ?", userID, clientID, sessionID).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// ConsumeAuthorizationCode 兑换授权码：校验 PKCE、一次性语义与有效期。
//
// 兑换成功即把该码标记 Used；同一码再次兑换会返回 ErrOAuthCodeUsed，
// 调用方应据此判定授权码泄露并撤销已签发令牌。
func (s *OAuthService) ConsumeAuthorizationCode(code, clientID, redirectURI, verifier string) (*model.OAuthAuthorizationCode, error) {
	var rec model.OAuthAuthorizationCode
	if err := s.db.Where("code = ?", code).First(&rec).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrOAuthInvalidGrant
		}
		return nil, err
	}
	revoked, err := oauthGrantRevoked(s.db, rec.UserID, rec.ClientID, rec.SessionID)
	if err != nil {
		return nil, err
	}
	if revoked {
		return nil, ErrOAuthInvalidGrant
	}
	if rec.Used {
		return nil, ErrOAuthCodeUsed
	}
	if !time.Now().Before(rec.ExpiresAt) {
		return nil, ErrOAuthCodeExpired
	}
	// 客户端与回调地址都必须与授权时一致（RFC 6749 §4.1.3）。
	if rec.ClientID != clientID {
		return nil, ErrOAuthInvalidGrant
	}
	if rec.RedirectURI != redirectURI {
		return nil, ErrOAuthInvalidGrant
	}
	if err := verifyPKCE(rec.CodeChallenge, rec.CodeChallengeMethod, verifier); err != nil {
		return nil, err
	}

	// 先抢占为已使用，避免并发兑换同一码（幂等由唯一更新保证）。
	res := s.db.Model(&model.OAuthAuthorizationCode{}).
		Where("id = ? AND used = ?", rec.ID, false).
		Update("used", true)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, ErrOAuthCodeUsed
	}
	return &rec, nil
}

// verifyPKCE 校验 PKCE。
//
// 只支持 S256：MCP 生态一律用 S256，plain 已被 OAuth 2.1 废弃，
// 接受它等于留一条降级路径。
func verifyPKCE(challenge, method, verifier string) error {
	if challenge == "" || method != "S256" {
		return ErrOAuthInvalidCodeVerifier
	}
	if verifier == "" {
		return ErrOAuthInvalidCodeVerifier
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	if subtle.ConstantTimeCompare([]byte(computed), []byte(challenge)) != 1 {
		return ErrOAuthInvalidCodeVerifier
	}
	return nil
}

// ---------------------------------------------------------------------------
// 令牌签发
// ---------------------------------------------------------------------------

// OAuthTokenResponse 令牌端点响应（RFC 6749 §5.1）。
type OAuthTokenResponse struct {
	AccessToken  string `json:"access_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	RefreshToken string `json:"refresh_token,omitempty"`
	Scope        string `json:"scope,omitempty"`
}

// oauthAccessClaims 是 access token 的载荷。
//
// 刻意保持极简：只带定位用户与受众所需的字段。用户当前的权限、scope 收窄
// 一律在每次请求时从数据库重新解析（见 ResolvePrincipal），不写进令牌——
// 否则改权限或吊销账号后，旧令牌仍能在有效期内继续横行。
type oauthAccessClaims struct {
	Iss   string `json:"iss"`
	Sub   string `json:"sub"`
	Aud   string `json:"aud"`
	Exp   int64  `json:"exp"`
	Iat   int64  `json:"iat"`
	Jti   string `json:"jti"`
	Scope string `json:"scope"`
	// ClientID 便于审计区分是哪个连接器在用。
	ClientID string `json:"client_id"`
	// SessionID 是授权族标识，refresh 轮换时保持不变；access token 的 jti
	// 每次都变，不能拿它当 SSE 连接归属，否则正常续期会踢断原有连接。
	SessionID string `json:"sid,omitempty"`
}

// IssueTokens 签发 access token 与（可选）refresh token。
func (s *OAuthService) IssueTokens(userID uint, clientID, scope, resource string) (*OAuthTokenResponse, error) {
	return issueTokensWithDB(s.db, s, userID, clientID, scope, resource, "")
}

// IssueTokensForSession 按授权码携带的授权族标识签发首轮令牌。
func (s *OAuthService) IssueTokensForSession(userID uint, clientID, scope, resource, sessionID string) (*OAuthTokenResponse, error) {
	return issueTokensWithDB(s.db, s, userID, clientID, scope, resource, sessionID)
}

func issueTokensWithDB(db *gorm.DB, s *OAuthService, userID uint, clientID, scope, resource, sessionID string) (*OAuthTokenResponse, error) {
	now := time.Now()
	jti, err := randomToken(16)
	if err != nil {
		return nil, err
	}
	claims := oauthAccessClaims{
		Iss:      s.Issuer(),
		Sub:      fmt.Sprintf("%d", userID),
		Aud:      resource,
		Exp:      now.Add(s.accessTokenTTL()).Unix(),
		Iat:      now.Unix(),
		Jti:      jti,
		Scope:    scope,
		ClientID: clientID,
	}
	if sessionID == "" {
		sessionID = jti
	}
	claims.SessionID = sessionID
	access, err := s.signClaims(claims)
	if err != nil {
		return nil, err
	}

	refresh, err := randomToken(32)
	if err != nil {
		return nil, err
	}
	rec := &model.OAuthRefreshToken{
		TokenHash: hashToken(refresh),
		ClientID:  clientID,
		UserID:    userID,
		Scope:     scope,
		Resource:  resource,
		SessionID: sessionID,
		ExpiresAt: now.Add(s.refreshTokenTTL()),
	}
	if err := db.Create(rec).Error; err != nil {
		return nil, fmt.Errorf("保存刷新令牌失败: %w", err)
	}

	return &OAuthTokenResponse{
		AccessToken:  access,
		TokenType:    "Bearer",
		ExpiresIn:    int(s.accessTokenTTL().Seconds()),
		RefreshToken: refresh,
		Scope:        scope,
	}, nil
}

// RefreshTokens 用刷新令牌换新令牌，并轮换（旧令牌立即失效）。
//
// 撤销、签发、链指针必须在同一事务里提交：否则进程在半途退出会留下
// 「旧令牌已死、新令牌未生」或「新令牌可用但轮换链断裂」的半成品状态。
func (s *OAuthService) RefreshTokens(refreshToken, clientID string) (*OAuthTokenResponse, error) {
	var out *OAuthTokenResponse
	replayDetected := false
	err := s.db.Transaction(func(tx *gorm.DB) error {
		var rec model.OAuthRefreshToken
		if err := tx.Where("token_hash = ?", hashToken(refreshToken)).First(&rec).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrOAuthInvalidGrant
			}
			return err
		}
		if rec.ClientID != clientID {
			return ErrOAuthInvalidGrant
		}
		revoked, err := oauthGrantRevoked(tx, rec.UserID, rec.ClientID, rec.SessionID)
		if err != nil {
			return err
		}
		if revoked {
			return ErrOAuthRefreshRevoked
		}
		if !time.Now().Before(rec.ExpiresAt) {
			// 过期令牌本身已无任何权力，不能再触发授权族撤销；否则公开客户端的
			// 旧令牌持有人会获得「让当前有效 refresh token 全家失效」的破坏能力。
			return ErrOAuthInvalidGrant
		}
		if rec.Revoked {
			// 重用已撤销但仍未过期的令牌是泄露信号：沿轮换链向后撤销全部后代。
			// 注意不能在事务里直接返回业务错误——GORM 会回滚，刚撤销的后继又被恢复。
			if err := revokeRefreshDescendants(tx, rec.ID); err != nil {
				return err
			}
			replayDetected = true
			return nil
		}

		res := tx.Model(&model.OAuthRefreshToken{}).
			Where("id = ? AND revoked = ?", rec.ID, false).
			Update("revoked", true)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			// 并发下另一方已抢先轮换：这同样构成旧令牌重用信号，
			// 必须撤销其后继，否则攻击者换出的新令牌仍可续期。
			if err := revokeRefreshDescendants(tx, rec.ID); err != nil {
				return err
			}
			replayDetected = true
			return nil
		}

		out, err = issueTokensWithDB(tx, s, rec.UserID, rec.ClientID, rec.Scope, rec.Resource, rec.SessionID)
		if err != nil {
			return err
		}
		var newRec model.OAuthRefreshToken
		if err := tx.Where("token_hash = ?", hashToken(out.RefreshToken)).First(&newRec).Error; err != nil {
			return err
		}
		return tx.Model(&model.OAuthRefreshToken{}).Where("id = ?", rec.ID).
			Update("replaced_by", newRec.ID).Error
	})
	if err != nil {
		return nil, err
	}
	if replayDetected {
		return nil, ErrOAuthRefreshRevoked
	}
	return out, nil
}

// revokeRefreshDescendants 沿 ReplacedBy 链撤销后继令牌，用于刷新令牌重放处置。
func revokeRefreshDescendants(tx *gorm.DB, id uint) error {
	current := id
	for depth := 0; depth < 128; depth++ {
		var rec model.OAuthRefreshToken
		if err := tx.Select("id", "replaced_by").First(&rec, current).Error; err != nil {
			return err
		}
		if rec.ReplacedBy == nil || *rec.ReplacedBy == 0 {
			return nil
		}
		next := *rec.ReplacedBy
		if err := tx.Model(&model.OAuthRefreshToken{}).
			Where("id = ? AND revoked = ?", next, false).
			Update("revoked", true).Error; err != nil {
			return err
		}
		current = next
	}
	return errors.New("oauth: 刷新令牌轮换链异常")
}

// signClaims 对载荷签名（HS256 手写，不引入额外依赖）。
func (s *OAuthService) signClaims(c oauthAccessClaims) (string, error) {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payload, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	body := base64.RawURLEncoding.EncodeToString(payload)
	signingInput := header + "." + body

	mac := hmac.New(sha256.New, s.signKey)
	mac.Write([]byte(signingInput))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return signingInput + "." + sig, nil
}

// OAuthTokenClaims 解析后的访问令牌载荷。
type OAuthTokenClaims struct {
	UserID    uint
	ClientID  string
	Scope     string
	Audience  string
	SessionID string
}

func cmpSessionID(sessionID, fallback string) string {
	if sessionID != "" {
		return sessionID
	}
	return fallback
}

// ParseAccessToken 校验签名与有效期，返回载荷。
func (s *OAuthService) ParseAccessToken(token string) (*OAuthTokenClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, ErrOAuthInvalidGrant
	}
	signingInput := parts[0] + "." + parts[1]

	mac := hmac.New(sha256.New, s.signKey)
	mac.Write([]byte(signingInput))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(parts[2])) != 1 {
		return nil, ErrOAuthInvalidGrant
	}

	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrOAuthInvalidGrant
	}
	var c oauthAccessClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, ErrOAuthInvalidGrant
	}
	if time.Now().Unix() >= c.Exp {
		return nil, ErrOAuthInvalidGrant
	}
	if c.Iss != s.Issuer() || !s.validResource(c.Aud) {
		return nil, ErrOAuthInvalidGrant
	}
	var uid uint
	if _, err := fmt.Sscanf(c.Sub, "%d", &uid); err != nil {
		return nil, ErrOAuthInvalidGrant
	}
	return &OAuthTokenClaims{
		UserID:   uid,
		ClientID: c.ClientID,
		Scope:    c.Scope,
		Audience: c.Aud,
		// 旧令牌没有 sid（一小时 TTL 内自然淘汰），回退 jti 保持兼容；
		// 新令牌用授权族 sid，保证 refresh 后 SSE 归属不变。
		SessionID: cmpSessionID(c.SessionID, c.Jti),
	}, nil
}

// OAuthGrantView 已授权连接器的展示视图（后台用）。
type OAuthGrantView struct {
	ClientID   string `json:"clientId"`
	ClientName string `json:"clientName"`
	Scope      string `json:"scope"`
	// CreatedAt 本次授权建立时间；ExpiresAt 当前刷新令牌到期时间。
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// ListUserGrants 列出某用户当前有效的连接器授权。
//
// 只返回「未撤销且未过期」的刷新令牌记录：access token 是无状态的短时 JWT，
// 撤销它需要黑名单，成本远高于收益；撤销刷新令牌后 access token 最长一小时
// 自然失效且无法续期——这正是「取消授权」的语义。
func (s *OAuthService) ListUserGrants(userID uint) ([]OAuthGrantView, error) {
	var rows []model.OAuthRefreshToken
	now := time.Now()
	if err := s.db.Where("user_id = ? AND revoked = ? AND expires_at > ?", userID, false, now).
		Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	// 同一客户端可能有多条刷新令牌（多次授权/轮换），按 client 聚合展示最新一条。
	seen := map[string]bool{}
	out := make([]OAuthGrantView, 0, len(rows))
	for _, r := range rows {
		revoked, err := oauthGrantRevoked(s.db, r.UserID, r.ClientID, r.SessionID)
		if err != nil {
			return nil, err
		}
		if revoked {
			continue
		}
		if seen[r.ClientID] {
			continue
		}
		seen[r.ClientID] = true
		name := r.ClientID
		if c, err := s.GetClient(r.ClientID); err == nil && c.ClientName != "" {
			name = c.ClientName
		}
		out = append(out, OAuthGrantView{
			ClientID:   r.ClientID,
			ClientName: name,
			Scope:      r.Scope,
			CreatedAt:  r.CreatedAt,
			ExpiresAt:  r.ExpiresAt,
		})
	}
	return out, nil
}

// RevokeGrant 撤销某用户对某客户端的全部授权。
//
// 按 userID + clientID 而不是按记录 ID：同一次授权可能已轮换过多次刷新令牌，
// 只撤销最新一条会留下旧链仍可用的漏洞。
func (s *OAuthService) RevokeGrant(userID uint, clientID string) error {
	return s.db.Transaction(func(tx *gorm.DB) error {
		// 撤销边界是授权族而不是客户端永久黑名单：同一客户端以后可以重新授权，
		// 但撤销时已经存在的授权码/刷新链（包括正在轮换、尚未落库的后继）必须全部失效。
		sessionIDs := make([]string, 0)
		seen := map[string]struct{}{}
		var refreshSessions []string
		if err := tx.Model(&model.OAuthRefreshToken{}).
			Where("user_id = ? AND client_id = ? AND session_id <> ''", userID, clientID).
			Distinct().Pluck("session_id", &refreshSessions).Error; err != nil {
			return err
		}
		var codeSessions []string
		if err := tx.Model(&model.OAuthAuthorizationCode{}).
			Where("user_id = ? AND client_id = ? AND session_id <> ''", userID, clientID).
			Distinct().Pluck("session_id", &codeSessions).Error; err != nil {
			return err
		}
		for _, sessionID := range append(refreshSessions, codeSessions...) {
			if _, ok := seen[sessionID]; ok {
				continue
			}
			seen[sessionID] = struct{}{}
			sessionIDs = append(sessionIDs, sessionID)
		}
		for _, sessionID := range sessionIDs {
			revocation := model.OAuthGrantRevocation{UserID: userID, ClientID: clientID, SessionID: &sessionID}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&revocation).Error; err != nil {
				return err
			}
		}
		// 未兑换授权码也是授权链入口，必须随授权一并失效。
		if err := tx.Model(&model.OAuthAuthorizationCode{}).
			Where("user_id = ? AND client_id = ? AND used = ?", userID, clientID, false).
			Update("used", true).Error; err != nil {
			return err
		}
		return tx.Model(&model.OAuthRefreshToken{}).
			Where("user_id = ? AND client_id = ? AND revoked = ?", userID, clientID, false).
			Update("revoked", true).Error
	})
}

// RevokeByRefreshToken 按刷新令牌明文撤销（RFC 7009 token 撤销端点用）。
// clientID 作为所有权边界：知道令牌明文并不代表可把别的客户端的授权撤掉。
func (s *OAuthService) RevokeByRefreshToken(plaintext, clientID string) error {
	return s.db.Model(&model.OAuthRefreshToken{}).
		Where("token_hash = ? AND client_id = ? AND revoked = ?", hashToken(plaintext), clientID, false).
		Update("revoked", true).Error
}

// RevokeRefreshTokensForUser 撤销某用户的全部刷新令牌（令牌回收、账号处置）。
func (s *OAuthService) RevokeRefreshTokensForUser(userID uint) error {
	return s.db.Model(&model.OAuthRefreshToken{}).
		Where("user_id = ? AND revoked = ?", userID, false).
		Update("revoked", true).Error
}
