package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
)

func TestRedactMCPEnvMap_RedactsSensitiveKeysAndEmbeddedSecrets(t *testing.T) {
	input := map[string]string{
		"PUBLIC_NAME":  "survival",
		"DB_PASSWORD":  "db-secret-123",
		"API_ENDPOINT": "https://user:embedded-pass@example.com/api?token=test-secret-inline&zone=cn",
		"TRACE":        "copied key sk-test-abcdefghijklmnopqrstuvwxyz",
		"LONG_VALUE":   strings.Repeat("x", maxMCPRedactionValueBytes+1),
	}

	got := redactMCPEnvMap(input)
	assert.Equal(t, "survival", got["PUBLIC_NAME"])
	assert.Equal(t, mcpRedactedValue, got["DB_PASSWORD"])
	assert.Contains(t, got["API_ENDPOINT"], mcpRedactedValue)
	assert.NotContains(t, got["API_ENDPOINT"], "embedded-pass")
	assert.NotContains(t, got["API_ENDPOINT"], "test-secret-inline")
	assert.NotContains(t, got["TRACE"], "sk-abcdefghijklmnopqrstuvwxyz123456")
	assert.Equal(t, mcpRedactedValue, got["LONG_VALUE"])

	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "db-secret-123")
}

func TestIsMCPSensitiveKey_CoversCredentialFamilies(t *testing.T) {
	for _, key := range []string{
		"PASSWORD", "db_passwd", "passphrase", "APP_SECRET", "ACCESS_TOKEN", "api-key",
		"private_key", "JWT", "SESSION_COOKIE", "DATABASE_DSN", "client_credential", "authorization",
	} {
		assert.True(t, isMCPSensitiveKey(key), "应识别敏感键 %s", key)
	}
	for _, key := range []string{"PUBLIC_NAME", "SERVER_PORT", "JAVA_VERSION"} {
		assert.False(t, isMCPSensitiveKey(key), "不应误判普通键 %s", key)
	}
}

func TestProjectMCPInstance_UsesMinimalOperationalFields(t *testing.T) {
	inst := &model.Instance{
		ID:               7,
		UUID:             "private-instance-uuid",
		NodeID:           3,
		Name:             "survival",
		Type:             model.InstanceTypeMinecraftJava,
		Kind:             model.InstanceKindPlugin,
		Role:             model.InstanceRoleBackend,
		ProcessType:      model.ProcessTypeDirect,
		Status:           model.InstanceStatusRunning,
		StatusReason:     "启动失败: token=private-status",
		StartCommand:     "java -Dtoken=private-start-token -jar server.jar",
		LaunchSpec:       `{"token":"private-launch-token"}`,
		ProvisionSpec:    `{"apiKey":"private-provision-key"}`,
		WorkDir:          "private-workdir",
		EnvVars:          `{"PASSWORD":"private-env-password"}`,
		RCONPassword:     "private-rcon-password",
		ForwardingSecret: "private-forwarding-secret",
		Image:            "private.registry.example/game:latest",
		AutoStart:        true,
		AutoRestart:      true,
		ServerPort:       25565,
		QueryPort:        25566,
		ProbePort:        18080,
		PID:              1234,
		RuntimeDriftPID:  0,
		CrashCount:       2,
		Tags:             `{"region":"cn","token":"private-tag-token"}`,
	}

	got := projectMCPInstance(inst)
	encoded, err := json.Marshal(got)
	require.NoError(t, err)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(encoded, &payload))

	for _, key := range []string{"id", "nodeId", "name", "type", "kind", "role", "processType", "status", "statusReason", "autoStart", "autoRestart", "serverPort", "queryPort", "probePort", "pid", "crashCount", "tags"} {
		assert.Contains(t, payload, key, "应保留运维必要字段 %s", key)
	}
	for _, key := range []string{"uuid", "envVars", "startCommand", "launchSpec", "provisionSpec", "workDir", "rconPassword", "forwardingSecret", "image"} {
		assert.NotContains(t, payload, key, "不应回传敏感或不必要字段 %s", key)
	}
	assert.NotContains(t, string(encoded), "private-")
	assert.Contains(t, string(encoded), mcpRedactedValue)
}

func TestRedactMCPConfigReadResult_RedactsContentAndFields(t *testing.T) {
	embeddedURL := "postgres://user:" + "url-secret" + "@example.com/app?token=" + "test-secret-query"
	input := &service.ConfigReadResult{
		Path:    "server.properties",
		Content: "motd=hello\npassword=file-secret\nurl=" + embeddedURL + "\n",
		Fields: []map[string]any{
			{"key": "motd", "value": "hello"},
			{"key": "password", "value": "field-secret"},
			{"key": "url", "value": "https://example.test/?api_key=test-secret-key"},
		},
		Validation: map[string]any{
			"valid":  false,
			"issues": []any{"password=test-secret-issue"},
		},
	}

	got := redactMCPConfigReadResult(input)
	require.NotNil(t, got)
	assert.Contains(t, got.Content, "motd=hello")
	assert.NotContains(t, got.Content, "file-secret")
	assert.NotContains(t, got.Content, "url-secret")
	assert.NotContains(t, got.Content, "test-secret-query")
	assert.Equal(t, "hello", got.Fields[0]["value"])
	assert.Equal(t, mcpRedactedValue, got.Fields[1]["value"])
	assert.NotContains(t, got.Fields[2]["value"], "field-api-key")
	assert.Equal(t, []any{"password=" + mcpRedactedValue}, got.Validation["issues"])
	assert.Equal(t, []any{"password=test-secret-issue"}, input.Validation["issues"])
}

func TestRedactMCPConfigVersions_RedactsUserMessages(t *testing.T) {
	got := redactMCPConfigVersions([]service.ConfigVersion{{Message: "password=test-secret-message"}, {Message: "正常说明"}})
	require.Len(t, got, 2)
	assert.Equal(t, "password="+mcpRedactedValue, got[0].Message)
	assert.Equal(t, "正常说明", got[1].Message)
}

func TestRedactMCPDiffs_RedactsAllTextProjections(t *testing.T) {
	config := &service.ConfigDiff{
		UnifiedDiff: "-password=old-secret\n+password=new-secret\n",
		FromContent: "password=old-secret\n",
		ToContent:   "password=new-secret\n",
	}
	gotConfig := redactMCPConfigDiff(config)
	assert.NotContains(t, gotConfig.UnifiedDiff, "old-secret")
	assert.NotContains(t, gotConfig.UnifiedDiff, "new-secret")
	assert.NotContains(t, gotConfig.FromContent, "old-secret")
	assert.NotContains(t, gotConfig.ToContent, "new-secret")

	file := &service.FileVersionDiff{UnifiedDiff: "-token=test-secret-old\n+token=test-secret-new\n"}
	gotFile := redactMCPFileVersionDiff(file)
	assert.NotContains(t, gotFile.UnifiedDiff, "old-file-token")
	assert.NotContains(t, gotFile.UnifiedDiff, "new-file-token")
}

func TestBuildReadTextResult_RedactsEmbeddedSecrets(t *testing.T) {
	res := buildReadTextResult("config.env", []byte("PUBLIC=ok\nPRIVATE_TOKEN=test-secret-file\n"))
	require.False(t, res.IsError)
	assert.Contains(t, res.Content[0].Text, "PUBLIC=ok")
	assert.NotContains(t, res.Content[0].Text, "file-token-secret")
	assert.Contains(t, res.Content[0].Text, mcpRedactedValue)
}

func TestInstanceGetEnv_RedactsConfiguredSecrets(t *testing.T) {
	db := capabilityTestDB(t)
	agent, principal, node, inst := capabilitySeed(t, db)
	configuredURL := "postgres://u:" + "url-secret" + "@example.org/app?token=" + "url-token"
	envVars := `{"PUBLIC":"ok","PASSWORD":"configured-secret","URL":"` + configuredURL + `"}`
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).Update("env_vars", envVars).Error)
	require.NoError(t, db.Model(&model.Node{}).Where("id = ?", node.ID).Update("status", model.NodeStatusOffline).Error)

	deps := capabilityToolDeps(db, func(d *ToolDeps) {
		d.Agent = agent
		d.Instance = service.NewInstanceService(db, nil, nil)
	})
	res := CallTool(context.Background(), deps, principal, "instance_get_env", map[string]any{"id": float64(inst.ID)})
	require.False(t, res.IsError, firstText(res))
	var payload service.InstanceEnvData
	require.NoError(t, json.Unmarshal([]byte(firstText(res)), &payload))
	assert.Equal(t, "ok", payload.Configured["PUBLIC"])
	assert.Equal(t, mcpRedactedValue, payload.Configured["PASSWORD"])
	assert.NotContains(t, payload.Configured["URL"], "url-secret")
	assert.NotContains(t, payload.Configured["URL"], "url-token")
}

func TestAgentInstanceProjections_DropSensitiveFields(t *testing.T) {
	db := capabilityTestDB(t)
	agent, principal, _, inst := capabilitySeed(t, db)
	require.NoError(t, db.Model(&model.Instance{}).Where("id = ?", inst.ID).Updates(map[string]any{
		"start_command":  "java -Dtoken=private-start-token -jar server.jar",
		"launch_spec":    `{"secret":"private-launch-secret"}`,
		"provision_spec": `{"apiKey":"private-provision-key"}`,
		"env_vars":       `{"PASSWORD":"private-env-password"}`,
		"work_dir":       "/srv/private-workdir",
	}).Error)
	deps := capabilityToolDeps(db, func(d *ToolDeps) {
		d.Agent = agent
		d.Instance = service.NewInstanceService(db, nil, nil)
	})

	for _, name := range []string{"agent_get_instance", "agent_list_instances", "instance_search"} {
		t.Run(name, func(t *testing.T) {
			args := map[string]any{}
			if name == "agent_get_instance" {
				args["id"] = float64(inst.ID)
			}
			res := CallTool(context.Background(), deps, principal, name, args)
			require.False(t, res.IsError, firstText(res))
			assert.NotContains(t, firstText(res), "private-")
			assert.NotContains(t, firstText(res), `"startCommand"`)
			assert.NotContains(t, firstText(res), `"envVars"`)
			assert.NotContains(t, firstText(res), `"launchSpec"`)
			assert.NotContains(t, firstText(res), `"provisionSpec"`)
		})
	}
}
