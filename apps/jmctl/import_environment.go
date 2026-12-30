package main

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/wcpe/JianManager/internal/platform/grpctransport"
)

// 只把可核实的旧面板环境覆盖写入新配置。不能用 os.Setenv 模拟旧服务，
// 否则会污染安装进程，也不能把旧环境中的敏感值原样写入服务计划。
func (c *legacyPart) applyPanelEnvironment(doc map[string]any, env map[string]string) error {
	for key, value := range env {
		if value == "" {
			continue
		}
		switch key {
		case "JIANMANAGER_DATA_DIR", "JIANMANAGER_JWT_SECRET":
			// 数据根和签名密钥有单独的定位及权限校验。
		case "JIANMANAGER_DATABASE_DRIVER":
			legacyMap(doc, "database")["driver"] = value
		case "JIANMANAGER_DATABASE_DSN":
			legacyMap(doc, "database")["dsn"] = value
		case "JIANMANAGER_SERVER_HOST":
			legacyMap(doc, "server")["host"] = value
		case "JIANMANAGER_SERVER_PORT", "JIANMANAGER_GRPC_PORT":
			port, err := strconv.Atoi(value)
			if err != nil || port < 1 || port > 65535 {
				return errors.New("旧面板 service.env 监听端口无效")
			}
			section := "server"
			if key == "JIANMANAGER_GRPC_PORT" {
				section = "grpc"
			}
			legacyMap(doc, section)["port"] = port
		case "JIANMANAGER_GRPC_TLS_ENABLED", "JIANMANAGER_SERVER_DEV_MODE":
			enabled, err := strconv.ParseBool(value)
			if err != nil {
				return errors.New("旧面板 service.env 开关格式无效")
			}
			if key == "JIANMANAGER_SERVER_DEV_MODE" {
				legacyMap(doc, "server")["dev_mode"] = enabled
			} else {
				legacyMap(legacyMap(doc, "grpc"), "tls")["enabled"] = enabled
			}
		case "JIANMANAGER_GRPC_TLS_CERT_FILE", "JIANMANAGER_GRPC_TLS_KEY_FILE":
			field := strings.ToLower(strings.TrimPrefix(key, "JIANMANAGER_GRPC_TLS_"))
			legacyMap(legacyMap(doc, "grpc"), "tls")[field] = value
		case "JIANMANAGER_GRPC_TRUSTED_CIDRS":
			ranges := strings.Split(value, ",")
			if _, err := grpctransport.ParseTrustedCIDRs(ranges); err != nil {
				return errors.New("旧面板 service.env 信任网段无效")
			}
			legacyMap(doc, "grpc")["trusted_cidrs"] = ranges
		case "JIANMANAGER_LOG_LEVEL", "JIANMANAGER_LOG_FORMAT":
			field := strings.ToLower(strings.TrimPrefix(key, "JIANMANAGER_LOG_"))
			legacyMap(doc, "log")[field] = value
		case "JIANMANAGER_JWT_ACCESS_TTL", "JIANMANAGER_JWT_REFRESH_TTL":
			if _, err := time.ParseDuration(value); err != nil {
				return errors.New("旧面板 service.env 令牌有效期无效")
			}
			field := strings.ToLower(strings.TrimPrefix(key, "JIANMANAGER_JWT_"))
			legacyMap(doc, "jwt")[field] = value
		case "JIANMANAGER_JWT_WS_SECRET":
			value = strings.TrimSpace(value)
			if value == "" {
				return errors.New("旧面板 WS 密钥为空")
			}
			c.wsSecret = []byte(value)
			delete(legacyMap(doc, "jwt"), "ws_secret")
		case "JIANMANAGER_CLIENT_KEY_ENC_SECRET", "JIANMANAGER_CLIENT_DIST_KEY_ENC_SECRET":
			value = strings.TrimSpace(value)
			raw, err := base64.StdEncoding.DecodeString(value)
			if err != nil || len(raw) != 32 || len(c.clientKey) != 0 && string(c.clientKey) != value {
				return errors.New("旧面板客户端密钥配置无效或冲突")
			}
			c.clientKey = []byte(value)
			delete(legacyMap(doc, "client_dist"), "key_enc_secret")
		default:
			return errors.New("旧面板 service.env 含无法安全迁移的环境覆盖，请先核对配置和密钥")
		}
	}
	// 开发模式在读取持久化密钥前就会选用开发默认值，迁移到文件将改变原身份。
	if len(c.clientKey) != 0 || len(c.wsSecret) != 0 {
		if dev := legacyMap(doc, "server")["dev_mode"]; dev != nil && dev != false {
			return errors.New("旧面板开发模式不能按生产密钥文件方式迁移环境覆盖")
		}
	}
	return nil
}
