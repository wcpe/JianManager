package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	cpgrpc "github.com/wcpe/JianManager/internal/controlplane/grpc"
	"github.com/wcpe/JianManager/internal/controlplane/model"
	"github.com/wcpe/JianManager/internal/controlplane/service"
	"github.com/wcpe/JianManager/internal/platform/dataroot"
	workergrpc "github.com/wcpe/JianManager/internal/worker/grpc"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

var frdRigSeq atomic.Uint64

type frdSecurityRig struct {
	t          *testing.T
	db         *gorm.DB
	deps       ToolDeps
	p          *service.AgentPrincipal
	other      *service.AgentPrincipal
	exec       *service.ApprovalExecutor
	workDir    string
	instanceID uint
	assetID    uint
	channelID  string
	secretRef  string
	plaintext  string
}

func newFRDSecurityRig(t *testing.T, devMode bool) *frdSecurityRig {
	t.Helper()
	dsn := fmt.Sprintf("file:frdsec_%d?mode=memory&cache=shared", frdRigSeq.Add(1))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.Node{}, &model.Instance{}, &model.GroupInstance{}, &model.ServerRegistration{}, &model.NetworkMember{},
		&model.AgentToken{}, &model.AgentCallLog{}, &model.FileVersion{}, &model.InstanceConfigVersion{},
		&model.ApprovalTicket{}, &model.ApprovalReceipt{}, &model.Asset{},
		&model.ClientChannel{}, &model.ClientPullKey{}, &model.AgentSecretRevealGrant{}, &model.AgentTransferTicket{},
		&model.PlatformSetting{},
	))
	t.Cleanup(func() {
		if sqlDB, e := db.DB(); e == nil && sqlDB != nil {
			_ = sqlDB.Close()
		}
	})

	workDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(workDir, "plugins"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "server.properties"), []byte("motd=v1\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "notes.txt"), []byte("hello\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "rollback.txt"), []byte("v2\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "plugins", "Existing.jar"), []byte("existing-jar"), 0644))

	nodeUUID := "frd-node-" + t.Name()
	instUUID := "frd-inst-" + t.Name()
	pm := process.NewManager(t.TempDir())
	require.NoError(t, pm.Create(instUUID, "frd", "java -jar server.jar", "", workDir, nil, false, process.ProcessTypeDirect, "", "", 0, 0))
	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer()
	workerpb.RegisterWorkerServiceServer(server, workergrpc.NewServer(pm, nodeUUID, nil, nil, nil))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///frd-worker",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	pool := cpgrpc.NewClientPool()
	pool.SetWorkerClientForTest(nodeUUID, workerpb.NewWorkerServiceClient(conn))

	node := &model.Node{UUID: nodeUUID, Name: "frd-node", Host: "127.0.0.1", GRPCPort: 1, WSPort: 2, Secret: "s", Status: model.NodeStatusOnline}
	require.NoError(t, db.Create(node).Error)
	inst := &model.Instance{UUID: instUUID, NodeID: node.ID, Name: "frd-instance", Type: model.InstanceTypeMinecraftJava, ProcessType: model.ProcessTypeDirect, StartCommand: "java -jar server.jar", WorkDir: workDir, Status: model.InstanceStatusStopped}
	require.NoError(t, db.Create(inst).Error)

	instances := service.NewInstanceService(db, service.NewGroupService(db), pool)
	t.Cleanup(instances.Shutdown)
	fileSvc := service.NewFileService(db, pool)
	fileVerSvc := service.NewFileVersionService(db, pool, service.DefaultFileVersionConfig())
	configSvc := service.NewConfigService(db, pool)
	assetRoot, err := dataroot.Init(filepath.Join(t.TempDir(), "data"))
	require.NoError(t, err)
	assetSvc := service.NewAssetService(db, assetRoot)
	asset, err := assetSvc.Ingest(strings.NewReader("plugin-jar-bytes"), service.IngestParams{Type: model.AssetTypePlugin, Name: "NewPlugin", Filename: "NewPlugin.jar"})
	require.NoError(t, err)
	pluginSvc := service.NewPluginService(db, pool, assetSvc)
	agentSvc := service.NewAgentTokenService(db)
	approvalSvc := service.NewApprovalService(db)

	keyBytes := make([]byte, 32)
	_, err = rand.Read(keyBytes)
	require.NoError(t, err)
	enc, _, err := service.ResolveKeyEncryptor(base64.StdEncoding.EncodeToString(keyBytes), false, "")
	require.NoError(t, err)
	channelSvc := service.NewClientChannelService(db)
	channelSvc.SetKeyEncryptor(enc)
	_, err = channelSvc.CreateChannel("skyblock-s1", "空岛一服", "", inst.ID)
	require.NoError(t, err)
	_, plaintext, err := channelSvc.CreateKey("skyblock-s1", "正式包", "", nil)
	require.NoError(t, err)
	secretSvc := service.NewSecretRevealService(db, channelSvc)
	transferSvc, err := service.NewAgentTransferTicketService(service.DeriveAgentTransferTicketSecret([]byte("frd-test-master-secret")), agentSvc, nil)
	require.NoError(t, err)

	// 回滚基线：先保存 v1 版本，再把当前文件置为 v2。
	require.NoError(t, fileVerSvc.SnapshotBeforeWrite(inst.ID, "notes.txt", 1))

	caps := []string{
		service.AgentCapabilityInstanceRead,
		service.AgentCapabilityFileRead, service.AgentCapabilityFileWrite, service.AgentCapabilityFileDestructive,
		service.AgentCapabilityInstanceContent,
		service.AgentCapabilityConfigRead, service.AgentCapabilityConfigWrite, service.AgentCapabilityConfigRollback,
		service.AgentCapabilityPluginRead, service.AgentCapabilityPluginWrite, service.AgentCapabilityPluginDestructive,
		service.AgentCapabilitySecretMetadata, service.AgentCapabilitySecretReveal,
	}
	token, _, err := agentSvc.Issue(service.IssueAgentTokenRequest{
		Name: "frd-owner", ScopedInstanceIDs: []uint{inst.ID}, CreatedBy: 1,
		PolicyVersion: service.AgentPolicyVersionV2, CapabilitiesProvided: true, Capabilities: caps,
	})
	require.NoError(t, err)
	p, err := agentSvc.PrincipalByID(token.ID)
	require.NoError(t, err)
	otherToken, _, err := agentSvc.Issue(service.IssueAgentTokenRequest{
		Name: "frd-other", ScopedInstanceIDs: []uint{inst.ID}, CreatedBy: 1,
		PolicyVersion: service.AgentPolicyVersionV2, CapabilitiesProvided: true, Capabilities: caps,
	})
	require.NoError(t, err)
	otherP, err := agentSvc.PrincipalByID(otherToken.ID)
	require.NoError(t, err)

	deps := ToolDeps{
		Instance: instances, Node: service.NewNodeService(db), Agent: agentSvc, Approval: approvalSvc,
		File: fileSvc, FileVersion: fileVerSvc, Config: configSvc, Plugin: pluginSvc,
		Transfer: transferSvc, Secret: secretSvc, DevMode: devMode,
	}
	ex := service.NewApprovalExecutor(db, approvalSvc, nil)
	ex.SetTargetVerifier(service.VerifyTargetDrift(instances, deps.Node))
	service.RegisterApprovalAdapters(ex, service.ApprovalAdapterDeps{
		Instance: instances, Node: deps.Node, File: fileSvc, FileVersion: fileVerSvc,
		Config: configSvc, Plugin: pluginSvc, Secret: secretSvc, Transfer: transferSvc, Agent: agentSvc,
	})
	// 让 rollback.txt 在首次快照前有 v1 内容；此处直接补一条版本记录，避免额外读写文件。
	require.NoError(t, db.Create(&model.FileVersion{
		InstanceID: inst.ID, FilePath: "rollback.txt", ContentHash: hashText("v1\n"),
		Content: base64.StdEncoding.EncodeToString([]byte("v1\n")), Size: 3, AuthorID: 1,
	}).Error)

	return &frdSecurityRig{
		t: t, db: db, deps: deps, p: p, other: otherP, exec: ex, workDir: workDir,
		instanceID: inst.ID, assetID: asset.ID, channelID: "skyblock-s1",
		secretRef: "pull-key/skyblock-s1/1", plaintext: plaintext,
	}
}

func hashText(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func firstJSON(t *testing.T, res ToolResult) map[string]any {
	t.Helper()
	require.False(t, res.IsError, firstText(res))
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(firstText(res)), &out))
	return out
}

func (r *frdSecurityRig) call(name string, args map[string]any) ToolResult {
	r.t.Helper()
	return CallTool(context.Background(), r.deps, r.p, name, args)
}

func (r *frdSecurityRig) callOK(name string, args map[string]any) map[string]any {
	r.t.Helper()
	return firstJSON(r.t, r.call(name, args))
}

func (r *frdSecurityRig) callErr(name string, args map[string]any, contains string) {
	r.t.Helper()
	res := r.call(name, args)
	require.True(r.t, res.IsError, "期望失败: %s %v -> %s", name, args, firstText(res))
	if contains != "" {
		require.Contains(r.t, firstText(res), contains)
	}
}

func (r *frdSecurityRig) state() string {
	r.t.Helper()
	var entries []string
	require.NoError(r.t, filepath.Walk(r.workDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(r.workDir, path)
		if info.IsDir() {
			entries = append(entries, "D:"+rel)
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		entries = append(entries, "F:"+rel+":"+hashText(string(data))+":"+info.Mode().Perm().String())
		return nil
	}))
	sort.Strings(entries)
	var configs, files, tickets, grants int64
	require.NoError(r.t, r.db.Model(&model.InstanceConfigVersion{}).Count(&configs).Error)
	require.NoError(r.t, r.db.Model(&model.FileVersion{}).Count(&files).Error)
	require.NoError(r.t, r.db.Model(&model.AgentTransferTicket{}).Count(&tickets).Error)
	require.NoError(r.t, r.db.Model(&model.AgentSecretRevealGrant{}).Count(&grants).Error)
	return strings.Join(entries, "|") + "|cfg=" + itoa(configs) + "|fv=" + itoa(files) + "|tt=" + itoa(tickets) + "|sg=" + itoa(grants)
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func (r *frdSecurityRig) submit(name string, args map[string]any) (uint, string) {
	r.t.Helper()
	before := r.state()
	out := r.callOK(name, args)
	require.Equal(r.t, "awaiting_approval", out["status"], "action=%s", name)
	ticketID := uint(out["ticketId"].(float64))
	require.NotZero(r.t, ticketID)
	require.Equal(r.t, before, r.state(), "出票阶段必须零副作用: %s", name)
	return ticketID, before
}

func (r *frdSecurityRig) approveAndExecute(ticketID uint) {
	r.t.Helper()
	_, err := r.deps.Approval.Decide(context.Background(), service.DecideApprovalParams{TicketID: ticketID, ActorUserID: 2, Approve: true})
	require.NoError(r.t, err)
	require.NoError(r.t, r.exec.Execute(context.Background(), ticketID))
}

func (r *frdSecurityRig) reject(ticketID uint) {
	r.t.Helper()
	_, err := r.deps.Approval.Decide(context.Background(), service.DecideApprovalParams{TicketID: ticketID, ActorUserID: 2, Approve: false})
	require.NoError(r.t, err)
	require.Error(r.t, r.exec.Execute(context.Background(), ticketID))
}

func (r *frdSecurityRig) approved(name string, args map[string]any) {
	r.t.Helper()
	id, _ := r.submit(name, args)
	r.approveAndExecute(id)
}

func TestFRDSecurity_IsolatedDevModeAcceptance(t *testing.T) {
	r := newFRDSecurityRig(t, true)

	// 配置写入、字段补丁与回滚：提交版本/摘要 CAS，冲突零副作用。
	before := r.state()
	r.callErr("config_write_text", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "content": "motd=bad\n", "expectedRevision": 0, "expectedSha256": "deadbeef"}, "CAS_CONFLICT")
	require.Equal(t, before, r.state(), "配置 CAS 冲突必须零副作用")
	wrote := r.callOK("config_write_text", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "content": "motd=v2\n", "expectedRevision": 0, "expectedSha256": hashText("motd=v1\n")})
	require.NotNil(t, wrote["versionId"])
	fields := r.callOK("config_write_fields", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "updates": map[string]any{"motd": "v3"}, "expectedSha256": hashText("motd=v2\n")})
	require.NotNil(t, fields["versionId"])
	data, err := os.ReadFile(filepath.Join(r.workDir, "server.properties"))
	require.NoError(t, err)
	require.Contains(t, string(data), "v3")
	versionID := uint(wrote["versionId"].(float64))
	rolled := r.callOK("config_rollback", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "versionId": float64(versionID), "confirmPath": "server.properties", "expectedSha256": hashText(string(data))})
	require.NotNil(t, rolled["versionId"])
	data, err = os.ReadFile(filepath.Join(r.workDir, "server.properties"))
	require.NoError(t, err)
	require.Contains(t, string(data), "v2")

	// 文件写入、重命名、改权限、删除与回滚。
	r.callErr("file_write_text", map[string]any{"id": float64(r.instanceID), "path": "notes.txt", "content": "bad", "expectedSha256": "deadbeef"}, "CAS_CONFLICT")
	r.callOK("file_write_text", map[string]any{"id": float64(r.instanceID), "path": "notes.txt", "content": "hello2\n", "expectedSha256": hashText("hello\n")})
	r.callOK("file_rename", map[string]any{"id": float64(r.instanceID), "oldPath": "notes.txt", "newPath": "renamed.txt", "expectedSha256": hashText("hello2\n")})
	r.callOK("file_chmod", map[string]any{"id": float64(r.instanceID), "path": "renamed.txt", "mode": "600", "expectedSha256": hashText("hello2\n")})
	r.callOK("file_delete", map[string]any{"id": float64(r.instanceID), "path": "renamed.txt", "confirmPath": "renamed.txt", "expectedSha256": hashText("hello2\n")})
	require.NoFileExists(t, filepath.Join(r.workDir, "renamed.txt"))
	// rollback.txt 当前为 v2，回滚到版本 1。
	var rollVer model.FileVersion
	require.NoError(t, r.db.Where("instance_id = ? AND file_path = ?", r.instanceID, "rollback.txt").Order("id ASC").First(&rollVer).Error)
	r.callOK("file_rollback", map[string]any{"id": float64(r.instanceID), "path": "rollback.txt", "versionId": float64(rollVer.ID), "confirmPath": "rollback.txt", "expectedSha256": hashText("v2\n")})
	data, err = os.ReadFile(filepath.Join(r.workDir, "rollback.txt"))
	require.NoError(t, err)
	require.Equal(t, "v1\n", string(data))

	// 文件传输票据：合法签发，非法方向/路径/越权目标拒绝。
	r.callErr("file_issue_transfer_ticket", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "direction": "sideways"}, "direction")
	r.callErr("file_issue_transfer_ticket", map[string]any{"id": float64(r.instanceID), "path": "../escape", "direction": "download"}, "")
	r.callErr("file_issue_transfer_ticket", map[string]any{"id": float64(r.instanceID + 999), "path": "server.properties", "direction": "download"}, "")
	ticketOut := r.callOK("file_issue_transfer_ticket", map[string]any{"id": float64(r.instanceID), "path": "server.properties", "direction": "download"})
	require.NotEmpty(t, ticketOut["ticket"])
	require.NotEmpty(t, ticketOut["expiresAt"])

	// 插件部署、启停、删除：受控目录与运行态边界；覆盖冲突与确认不符时零副作用。
	r.callErr("plugin_deploy_from_asset", map[string]any{"id": float64(r.instanceID), "assetId": float64(r.assetID), "dir": "../escape"}, "非法插件目录")
	r.callOK("plugin_deploy_from_asset", map[string]any{"id": float64(r.instanceID), "assetId": float64(r.assetID), "dir": "plugins", "overwrite": false})
	pluginPath := filepath.Join(r.workDir, "plugins", "NewPlugin.jar")
	require.FileExists(t, pluginPath)
	originalPlugin, err := os.ReadFile(pluginPath)
	require.NoError(t, err)
	r.callErr("plugin_deploy_from_asset", map[string]any{"id": float64(r.instanceID), "assetId": float64(r.assetID), "dir": "plugins", "overwrite": false}, "文件已存在")
	afterConflict, err := os.ReadFile(pluginPath)
	require.NoError(t, err)
	require.Equal(t, originalPlugin, afterConflict, "覆盖冲突不得修改既有文件")
	r.callErr("plugin_toggle", map[string]any{"id": float64(r.instanceID), "name": "NewPlugin.jar", "dir": "../escape"}, "非法插件目录")
	require.NoError(t, r.db.Model(&model.Instance{}).Where("id = ?", r.instanceID).Update("status", model.InstanceStatusRunning).Error)
	r.callErr("plugin_deploy_from_asset", map[string]any{"id": float64(r.instanceID), "assetId": float64(r.assetID), "dir": "plugins", "overwrite": true, "expectedSha256": hashText("plugin-jar-bytes")}, "STOPPED")
	require.NoError(t, r.db.Model(&model.Instance{}).Where("id = ?", r.instanceID).Update("status", model.InstanceStatusStopped).Error)
	r.callOK("plugin_toggle", map[string]any{"id": float64(r.instanceID), "name": "NewPlugin.jar", "dir": "plugins", "expectedSha256": hashText("plugin-jar-bytes")})
	require.FileExists(t, filepath.Join(r.workDir, "plugins", "NewPlugin.jar.disabled"))
	r.callErr("plugin_delete", map[string]any{"id": float64(r.instanceID), "name": "NewPlugin.jar", "dir": "plugins", "confirmName": "Other.jar", "expectedSha256": hashText("plugin-jar-bytes")}, "confirmName")
	require.FileExists(t, filepath.Join(r.workDir, "plugins", "NewPlugin.jar.disabled"), "确认不符不得删除")
	r.callOK("plugin_delete", map[string]any{"id": float64(r.instanceID), "name": "NewPlugin.jar", "dir": "plugins", "confirmName": "NewPlugin.jar", "expectedSha256": hashText("plugin-jar-bytes")})
	require.NoFileExists(t, filepath.Join(r.workDir, "plugins", "NewPlugin.jar"))
	require.NoFileExists(t, filepath.Join(r.workDir, "plugins", "NewPlugin.jar.disabled"))
	r.callErr("plugin_delete", map[string]any{"id": float64(r.instanceID), "name": "Missing.jar", "dir": "plugins", "confirmName": "Missing.jar"}, "")

	// 密钥 metadata 与一次性 reveal/consume：普通列表与审批结果不含明文。
	meta := r.callOK("secret_metadata_list", map[string]any{"id": float64(r.instanceID)})
	require.NotContains(t, firstText(r.call("secret_metadata_list", map[string]any{"id": float64(r.instanceID)})), r.plaintext)
	require.NotEmpty(t, meta["items"])
	r.callErr("secret_reveal", map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": "pull-key/other/1", "reason": "验收", "idempotencyKey": "acceptance-reveal"}, "confirmSecretRef")
	grant := r.callOK("secret_reveal", map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": r.secretRef, "reason": "验收", "idempotencyKey": "acceptance-reveal"})
	revealID, _ := grant["revealId"].(string)
	require.NotEmpty(t, revealID)
	require.NotContains(t, firstText(r.call("secret_reveal", map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": r.secretRef, "reason": "验收", "idempotencyKey": "acceptance-reveal"})), r.plaintext)
}

func TestFRDSecurity_DevModeSecretConsumeOriginalTokenOnly(t *testing.T) {
	r := newFRDSecurityRig(t, true)
	r.callErr("secret_reveal", map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": "pull-key/other/1", "reason": "验收", "idempotencyKey": "acceptance-reveal"}, "confirmSecretRef")
	grant := r.callOK("secret_reveal", map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": r.secretRef, "reason": "验收", "idempotencyKey": "acceptance-reveal"})
	revealID := grant["revealId"].(string)
	// 其他 Token 不能消费。
	res := CallTool(context.Background(), r.deps, r.other, "secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID})
	require.True(t, res.IsError)
	// 原 Token 消费一次返回明文，第二次失败。
	consumed := r.callOK("secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID})
	require.Equal(t, r.plaintext, consumed["value"])
	r.callErr("secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID}, "")
}

type frdActionCase struct {
	name   string
	setup  func(*testing.T, *frdSecurityRig)
	args   func(*testing.T, *frdSecurityRig) map[string]any
	verify func(*testing.T, *frdSecurityRig)
}

func frdActionCases() []frdActionCase {
	return []frdActionCase{
		{
			name: "config_write_text",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "server.properties", "content": "motd=prod\n", "expectedSha256": hashText("motd=v1\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				b, err := os.ReadFile(filepath.Join(r.workDir, "server.properties"))
				require.NoError(t, err)
				require.Equal(t, "motd=prod\n", string(b))
			},
		},
		{
			name: "config_write_fields",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "server.properties", "updates": map[string]any{"motd": "prod-fields"}, "expectedSha256": hashText("motd=v1\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				b, err := os.ReadFile(filepath.Join(r.workDir, "server.properties"))
				require.NoError(t, err)
				require.Contains(t, string(b), "prod-fields")
			},
		},
		{
			name: "config_rollback",
			setup: func(t *testing.T, r *frdSecurityRig) {
				_, _, err := r.deps.Config.Write(r.instanceID, "server.properties", "motd=base\n", "seed", 1, nil)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(r.workDir, "server.properties"), []byte("motd=current\n"), 0644))
			},
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "server.properties", "versionId": 1, "confirmPath": "server.properties", "expectedRevision": 1, "expectedSha256": hashText("motd=current\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				b, err := os.ReadFile(filepath.Join(r.workDir, "server.properties"))
				require.NoError(t, err)
				require.Equal(t, "motd=base\n", string(b))
			},
		},
		{
			name: "file_write_text",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "notes.txt", "content": "prod-note\n", "expectedSha256": hashText("hello\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				b, err := os.ReadFile(filepath.Join(r.workDir, "notes.txt"))
				require.NoError(t, err)
				require.Equal(t, "prod-note\n", string(b))
			},
		},
		{
			name: "file_rename",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "oldPath": "notes.txt", "newPath": "renamed.txt", "expectedSha256": hashText("hello\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				require.NoFileExists(t, filepath.Join(r.workDir, "notes.txt"))
				require.FileExists(t, filepath.Join(r.workDir, "renamed.txt"))
			},
		},
		{
			name: "file_chmod",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "notes.txt", "mode": "600", "expectedSha256": hashText("hello\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				info, err := os.Stat(filepath.Join(r.workDir, "notes.txt"))
				require.NoError(t, err)
				if runtime.GOOS != "windows" {
					require.Equal(t, os.FileMode(0600), info.Mode().Perm())
				}
			},
		},
		{
			name: "file_delete",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "notes.txt", "confirmPath": "notes.txt", "expectedSha256": hashText("hello\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				require.NoFileExists(t, filepath.Join(r.workDir, "notes.txt"))
			},
		},
		{
			name: "file_rollback",
			args: func(t *testing.T, r *frdSecurityRig) map[string]any {
				var v model.FileVersion
				require.NoError(t, r.db.Where("instance_id = ? AND file_path = ?", r.instanceID, "rollback.txt").First(&v).Error)
				return map[string]any{"id": float64(r.instanceID), "path": "rollback.txt", "versionId": float64(v.ID), "confirmPath": "rollback.txt", "expectedRevision": float64(v.ID), "expectedSha256": hashText("v2\n")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				b, err := os.ReadFile(filepath.Join(r.workDir, "rollback.txt"))
				require.NoError(t, err)
				require.Equal(t, "v1\n", string(b))
			},
		},
		{
			name: "file_issue_transfer_ticket",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "path": "server.properties", "direction": "download"}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				var n int64
				require.NoError(t, r.db.Model(&model.AgentTransferTicket{}).Count(&n).Error)
				require.Equal(t, int64(1), n)
			},
		},
		{
			name: "plugin_deploy_from_asset",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "assetId": float64(r.assetID), "dir": "plugins", "overwrite": false}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				require.FileExists(t, filepath.Join(r.workDir, "plugins", "NewPlugin.jar"))
			},
		},
		{
			name: "plugin_toggle",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "name": "Existing.jar", "dir": "plugins", "expectedSha256": hashText("existing-jar")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				require.FileExists(t, filepath.Join(r.workDir, "plugins", "Existing.jar.disabled"))
			},
		},
		{
			name: "plugin_delete",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "name": "Existing.jar", "dir": "plugins", "confirmName": "Existing.jar", "expectedSha256": hashText("existing-jar")}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				require.NoFileExists(t, filepath.Join(r.workDir, "plugins", "Existing.jar"))
			},
		},
		{
			name: "secret_reveal",
			args: func(_ *testing.T, r *frdSecurityRig) map[string]any {
				return map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": r.secretRef, "reason": "审批验收", "idempotencyKey": "production-reveal"}
			},
			verify: func(t *testing.T, r *frdSecurityRig) {
				var n int64
				require.NoError(t, r.db.Model(&model.AgentSecretRevealGrant{}).Count(&n).Error)
				require.Equal(t, int64(1), n)
			},
		},
	}
}

func TestFRDSecurity_ProductionApprovalMatrix(t *testing.T) {
	for _, tc := range frdActionCases() {
		t.Run(tc.name, func(t *testing.T) {
			// 待审与驳回：出票与驳回阶段均不得产生副作用。
			r := newFRDSecurityRig(t, false)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			args := tc.args(t, r)
			ticketID, afterSetup := r.submit(tc.name, args)
			r.reject(ticketID)
			require.Equal(t, afterSetup, r.state(), "驳回后必须零副作用")

			// 撤回：待审撤回后零副作用。
			r = newFRDSecurityRig(t, false)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			args = tc.args(t, r)
			ticketID, afterSetup = r.submit(tc.name, args)
			_, err := r.deps.Approval.Withdraw(ticketID, 1)
			require.NoError(t, err)
			require.Error(t, r.exec.Execute(context.Background(), ticketID))
			require.Equal(t, afterSetup, r.state(), "撤回后必须零副作用")

			// 过期：超时后不得执行，且零副作用。
			r = newFRDSecurityRig(t, false)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			args = tc.args(t, r)
			ticketID, afterSetup = r.submit(tc.name, args)
			require.NoError(t, r.db.Model(&model.ApprovalTicket{}).Where("id = ?", ticketID).Update("expires_at", time.Now().Add(-time.Hour)).Error)
			_, _ = r.deps.Approval.ExpireStale()
			require.Error(t, r.exec.Execute(context.Background(), ticketID))
			require.Equal(t, afterSetup, r.state(), "过期后必须零副作用")

			// 审批服务缺失：生产模式失败关闭。
			r = newFRDSecurityRig(t, false)
			r.deps.Approval = nil
			if tc.setup != nil {
				tc.setup(t, r)
			}
			beforeMissing := r.state()
			r.callErr(tc.name, tc.args(t, r), "审批服务未装配")
			require.Equal(t, beforeMissing, r.state(), "审批服务缺失时零副作用")

			// 批准成功：真实回放后产生预期副作用。
			r = newFRDSecurityRig(t, false)
			if tc.setup != nil {
				tc.setup(t, r)
			}
			args = tc.args(t, r)
			ticketID, _ = r.submit(tc.name, args)
			r.approveAndExecute(ticketID)
			tc.verify(t, r)
		})
	}
}

func TestFRDSecurity_ProductionSecretApprovalResultAndConsume(t *testing.T) {
	r := newFRDSecurityRig(t, false)
	// 精确确认不符必须在出票前拒绝，且不留票据。
	bad := map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": "pull-key/other/1", "reason": "错误确认", "idempotencyKey": "bad-reveal"}
	r.callErr("secret_reveal", bad, "confirmSecretRef")
	var tickets int64
	require.NoError(t, r.db.Model(&model.ApprovalTicket{}).Count(&tickets).Error)
	require.Zero(t, tickets)

	args := map[string]any{"id": float64(r.instanceID), "secretRef": r.secretRef, "confirmSecretRef": r.secretRef, "reason": "审批验收", "idempotencyKey": "production-reveal"}
	ticketID, before := r.submit("secret_reveal", args)
	r.approveAndExecute(ticketID)
	require.NotEqual(t, before, r.state(), "批准后应生成一次性凭据记录")

	// approval_get 只返回一次性凭据字段，不出现明文；重复查询也不重签。
	getRes := r.call("approval_get", map[string]any{"id": float64(ticketID)})
	require.False(t, getRes.IsError, firstText(getRes))
	require.NotContains(t, firstText(getRes), r.plaintext)
	out := firstJSON(t, getRes)
	result, ok := out["result"].(map[string]any)
	require.True(t, ok, "应返回审批结果: %s", firstText(getRes))
	revealID, _ := result["revealId"].(string)
	require.NotEmpty(t, revealID)
	require.Equal(t, r.secretRef, result["secretRef"])

	// 其他 Token 消费失败；原 Token 只能成功一次。
	otherRes := CallTool(context.Background(), r.deps, r.other, "secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID})
	require.True(t, otherRes.IsError)
	consumed := r.callOK("secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID})
	require.Equal(t, r.plaintext, consumed["value"])
	r.callErr("secret_reveal_consume", map[string]any{"id": float64(r.instanceID), "revealId": revealID}, "")
}
