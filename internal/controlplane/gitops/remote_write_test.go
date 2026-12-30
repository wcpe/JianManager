package gitops

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

// TestRemoteManagedInputs 工作区和导入方共用准入边界，配置占位符不能借用仓库读写或通知授权。
func TestRemoteManagedInputs(t *testing.T) {
	for _, path := range []string{"server.properties", "env/一服/paper.yml", "config/bungee.yaml", "types/arena.json", "plugins/module/base.toml", "conf/main.conf", "misc.ini", "eula.txt"} {
		require.True(t, ValidRemotePath(path), path)
	}
	for _, path := range []string{"", ".", "../server.yml", "/etc/config.yml", "a\\b.ini", "a//b.txt", "a/./b.txt", "a\nb.yml", "C:/abc.txt", "a/.git/hooks.yml", "a/.env.yml", "a/.ssh/foo.txt", "world/abc.yml", "WORLD_THE_END/abc.yml", "backups/current.yml", "region/map.json", "playerdata/names.json", "secrets/test.yml", "credentials.json", "API-Token.ini", "private_key.txt", "id_rsa.txt", "config.jar", "file.zip", "file.yml.exe", "a/CON.txt", "a/config.yml ", "a:stream.txt"} {
		require.False(t, ValidRemotePath(path), path)
	}
	for _, text := range []string{"", "motd=正常\r\nrcon.password=\n", "token: ${JM_GITOPS_VALUE_NAME}", `{"password":"${JM_GITOPS_VALUE_DB_PASSWORD}"}`} {
		require.NoError(t, ValidateRemoteText(text), text)
	}
	privateKeyReference := "-----BEGIN " + "PRIVATE KEY-----"
	for _, text := range []string{"motd=${JM_GITOPS_TOKEN_READER}", "${JM_GITOPS_WRITE_TOKEN_7}", "${JM_GITOPS_WEBHOOK_SYNC}", "${HOME}", "${JM_GITOPS_VALUE_}", "${JM_GITOPS_VALUE_D:-x}", "api-key: fixture", `{"password":"fixture"}`, "rcon.password=fixture", privateKeyReference} {
		require.ErrorIs(t, ValidateRemoteText(text), ErrInvalidReference, text)
	}
	require.ErrorIs(t, ValidateRemoteText("a\x01b"), ErrInvalidPath)
	require.ErrorIs(t, ValidateRemoteText(string([]byte{0xff})), ErrInvalidPath)
	require.ErrorIs(t, ValidateRemoteText(strings.Repeat("x", (512<<10)+1)), ErrPayloadTooLarge)
}

// TestRemoteWriteRequiresDedicatedGrant 旧的只读绑定和其他修订下的授权均不能用于写入。
func TestRemoteWriteRequiresDedicatedGrant(t *testing.T) {
	s, src := remoteFixture(t, func(_ *http.Request, _ string) *http.Response {
		t.Fatal("未获授权或输入不合规时不应访问远端")
		return nil
	})
	ctx := t.Context()
	t.Setenv("JM_GITOPS_WRITE_TOKEN_6", "old-write-fixture")
	parent := RemoteRevision{Commit: remoteBase, Tree: remoteTree}
	_, err := s.CreateRemoteCommit(ctx, src, parent, "更新配置", map[string]string{"server.yml": "test: true"})
	require.ErrorIs(t, err, ErrReferenceUnavailable)
	require.ErrorIs(t, s.CreateRemoteBranch(ctx, src, "dev", remoteBase), ErrReferenceUnavailable)
	require.ErrorIs(t, s.UpdateRemoteBranch(ctx, src, "dev", remoteBase, remoteTip), ErrReferenceUnavailable)
	t.Setenv(remoteWriter, "write-fixture")
	_, err = s.Branches(ctx, src.Owner, src.Repo, remoteWriter, 1)
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = s.github.request(ctx, src.Owner, src.Repo, src.TokenEnv, http.MethodPost, "/git/refs", struct{}{}, &struct{}{})
	require.ErrorIs(t, err, ErrInvalidRequest)
	for _, branch := range []string{"main", "MASTER"} {
		require.ErrorIs(t, s.CreateRemoteBranch(ctx, src, branch, remoteBase), ErrBranchProtected)
		require.ErrorIs(t, s.UpdateRemoteBranch(ctx, src, branch, remoteBase, remoteTip), ErrBranchProtected)
	}
	require.ErrorIs(t, s.CreateRemoteBranch(ctx, src, "../dev", remoteBase), ErrInvalidRequest)
	require.ErrorIs(t, s.UpdateRemoteBranch(ctx, src, "dev", "", remoteTip), ErrInvalidRequest)
	_, err = s.CreateRemoteCommit(ctx, src, parent, "更新配置", map[string]string{"world/data.yml": "test: true"})
	require.ErrorIs(t, err, ErrInvalidPath)
	_, err = s.CreateRemoteCommit(ctx, src, parent, "更新配置", map[string]string{"server.yml": "key: ${JM_GITOPS_TOKEN_READER}"})
	require.ErrorIs(t, err, ErrInvalidReference)
	_, err = s.CreateRemoteCommit(ctx, src, parent, "更新配置", map[string]string{})
	require.ErrorIs(t, err, ErrInvalidRequest)
}

// TestRemoteSingleParentCommit 原有未管理文件只经树标识保留，不能在构造新提交时下载或改写。
func TestRemoteSingleParentCommit(t *testing.T) {
	for _, scenario := range []string{"成功", "目标为软链", "回读丢失文件", "上游返回合并提交", "提交错树", "创建中解绑"} {
		t.Run(scenario, func(t *testing.T) {
			var svc *Service
			var mutations []string
			unchanged := fixtureEntry("a.jar", "100644", "不可读取")
			s, src := remoteFixture(t, func(req *http.Request, route string) *http.Response {
				if req.Method != http.MethodGet {
					mutations = append(mutations, route)
				}
				switch req.Method + " " + route {
				case "GET git/commits/" + remoteBase:
					return response(200, remoteObject(remoteBase, remoteTree, remoteRoot))
				case "GET git/trees/" + remoteTree + "?recursive=1":
					mode := "100644"
					if scenario == "目标为软链" {
						mode = "120000"
					}
					return remoteListing(remoteTree, unchanged, fixtureEntry("server.yml", mode, "old"))
				case "POST git/trees":
					assertRemoteJSON(t, req, fmt.Sprintf(`{"base_tree":%q,"tree":[{"path":"server.yml","mode":"100644","type":"blob","content":"title: 测试"},{"path":"z.json","mode":"100644","type":"blob","content":"{}"}]}`, remoteTree))
					if scenario == "创建中解绑" {
						require.NoError(t, svc.store.db.Model(&model.GitOpsSource{}).Where("id=1").Update("enabled", false).Error)
					}
					return response(201, fmt.Sprintf(`{"sha":%q}`, remoteNewTree))
				case "GET git/trees/" + remoteNewTree + "?recursive=1":
					entries := []string{fixtureEntry("server.yml", "100644", "title: 测试"), fixtureEntry("z.json", "100644", "{}")}
					if scenario != "回读丢失文件" {
						entries = append(entries, unchanged)
					}
					return remoteListing(remoteNewTree, entries...)
				case "POST git/commits":
					assertRemoteJSON(t, req, fmt.Sprintf(`{"message":"更新测试配置","tree":%q,"parents":[%q]}`, remoteNewTree, remoteBase))
					switch scenario {
					case "上游返回合并提交":
						return response(201, remoteObject(remoteTip, remoteNewTree, remoteBase, remoteRoot))
					case "提交错树":
						return response(201, remoteObject(remoteTip, remoteTree, remoteBase))
					}
					return response(201, remoteObject(remoteTip, remoteNewTree, remoteBase))
				default:
					t.Fatalf("意外请求 %s %s", req.Method, route)
					return nil
				}
			})
			svc = s
			t.Setenv(remoteWriter, "write-fixture")
			got, err := s.CreateRemoteCommit(t.Context(), src, RemoteRevision{Commit: remoteBase, Tree: remoteTree}, "更新测试配置", map[string]string{"z.json": "{}", "server.yml": "title: 测试"})
			switch scenario {
			case "成功":
				require.NoError(t, err)
				require.Equal(t, RemoteRevision{Commit: remoteTip, Tree: remoteNewTree}, got)
				require.Equal(t, []string{"git/trees", "git/commits"}, mutations)
			case "目标为软链":
				require.ErrorIs(t, err, ErrInvalidPath)
				require.Empty(t, mutations)
			case "创建中解绑":
				require.ErrorIs(t, err, ErrSourceDisabled)
				require.Equal(t, []string{"git/trees"}, mutations)
			default:
				require.ErrorIs(t, err, errInvalidResponse)
				require.Zero(t, got)
				if scenario == "回读丢失文件" {
					require.Equal(t, []string{"git/trees"}, mutations)
				}
			}
		})
	}
}

func remoteRef(status int, branch, sha string) *http.Response {
	return response(status, fmt.Sprintf(`{"ref":"refs/heads/%s","object":{"sha":%q,"type":"commit"}}`, branch, sha))
}

// TestRemoteBranchWrites 只创建完整分支引用，更新前核对单父链、保护标记和期望分支头，更新后核对回执。
func TestRemoteBranchWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		want   error
		writes int
	}{
		{"创建", nil, 1}, {"创建已存在", ErrRevisionConflict, 1}, {"创建回执错误", errInvalidResponse, 1},
		{"快进", nil, 1}, {"远程前进", ErrRevisionConflict, 0}, {"分支保护", ErrBranchProtected, 0}, {"保护状态缺失", errInvalidResponse, 0},
		{"历史分叉", ErrRevisionConflict, 0}, {"存在合并提交", ErrMergeConflict, 0}, {"快进失败", ErrRevisionConflict, 1},
		{"快进回执错误", errInvalidResponse, 1}, {"重定向", errUnavailable, 1}, {"写授权不足", errAuth, 1}, {"写限流", errRateLimited, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writes := 0
			s, src := remoteFixture(t, func(req *http.Request, route string) *http.Response {
				switch req.Method + " " + route {
				case "GET git/commits/" + remoteTip:
					if tc.name == "存在合并提交" {
						return response(200, remoteObject(remoteTip, remoteNewTree, remoteRoot, remoteBase))
					}
					return response(200, remoteObject(remoteTip, remoteNewTree, remoteRoot))
				case "GET git/commits/" + remoteRoot:
					if tc.name == "历史分叉" {
						return response(200, remoteObject(remoteRoot, remoteTree))
					}
					return response(200, remoteObject(remoteRoot, remoteTree, remoteBase))
				case "GET branches/work%2Frelease":
					if tc.name == "保护状态缺失" {
						return version("work/release", "a")
					}
					head := remoteBase
					if tc.name == "远程前进" {
						head = remoteRoot
					}
					return response(200, fmt.Sprintf(`{"name":"work/release","protected":%t,"commit":{"sha":%q,"commit":{"tree":{"sha":%q}}}}`, tc.name == "分支保护", head, remoteTree))
				case "POST git/refs":
					writes++
					assertRemoteJSON(t, req, fmt.Sprintf(`{"ref":"refs/heads/work/release","sha":%q}`, remoteTip))
					switch tc.name {
					case "创建已存在":
						return response(422, "fixture-value")
					case "创建回执错误":
						return remoteRef(201, "other", remoteTip)
					}
					return remoteRef(201, "work/release", remoteTip)
				case "PATCH git/refs/heads/work%2Frelease":
					writes++
					assertRemoteJSON(t, req, fmt.Sprintf(`{"sha":%q,"force":false}`, remoteTip))
					switch tc.name {
					case "快进失败":
						return response(409, "fixture-value")
					case "快进回执错误":
						return remoteRef(200, "work/release", remoteRoot)
					case "重定向":
						res := response(307, "fixture-value")
						res.Header.Set("Location", "https://example.invalid/redirect")
						return res
					case "写授权不足":
						return response(403, "fixture-value")
					case "写限流":
						return response(429, "fixture-value")
					}
					return remoteRef(200, "work/release", remoteTip)
				default:
					t.Fatalf("意外请求 %s %s", req.Method, route)
					return nil
				}
			})
			t.Setenv(remoteWriter, "write-fixture")
			var err error
			if strings.HasPrefix(tc.name, "创建") {
				err = s.CreateRemoteBranch(t.Context(), src, "work/release", remoteTip)
			} else {
				err = s.UpdateRemoteBranch(t.Context(), src, "work/release", remoteBase, remoteTip)
			}
			require.ErrorIs(t, err, tc.want)
			if err != nil {
				require.NotContains(t, err.Error(), "fixture-value")
			}
			require.Equal(t, tc.writes, writes)
		})
	}
}
