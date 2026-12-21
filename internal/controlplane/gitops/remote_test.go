package gitops

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/controlplane/model"
)

const (
	remoteBase    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	remoteTip     = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	remoteRoot    = "cccccccccccccccccccccccccccccccccccccccc"
	remoteNewTree = "dddddddddddddddddddddddddddddddddddddddd"
	remoteTree    = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	remoteReader  = "JM_GITOPS_TOKEN_READER"
	remoteWriter  = "JM_GITOPS_WRITE_TOKEN_7"
)

// 先启动空配置源再放入已观测版本，避免轮询器与待验证操作争抢同一份传输脚本。
func remoteFixture(t *testing.T, route func(*http.Request, string) *http.Response) (*Service, model.GitOpsSource) {
	t.Helper()
	t.Setenv(remoteReader, "read-fixture")
	t.Setenv(remoteWriter, "")
	db := testDB(t)
	s := start(db, func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "https", req.URL.Scheme)
		require.Equal(t, "api.github.com", req.URL.Host)
		require.Nil(t, req.URL.User)
		require.True(t, strings.HasPrefix(req.URL.Path, "/repos/team/config/"))
		require.Empty(t, req.URL.Fragment)
		require.NotContains(t, req.URL.String(), "fixture")
		if req.Method == http.MethodGet {
			require.Equal(t, "Bearer read-fixture", req.Header.Get("Authorization"))
		} else {
			require.Equal(t, "Bearer write-fixture", req.Header.Get("Authorization"))
			require.Equal(t, "application/json", req.Header.Get("Content-Type"))
		}
		return route(req, strings.TrimPrefix(req.URL.RequestURI(), "/repos/team/config/")), nil
	})
	t.Cleanup(s.Close)
	src := model.GitOpsSource{ID: 1, GitOpsBinding: binding(), State: "ready", Commit: remoteBase, Tree: remoteTree}
	src.Revision, src.TokenEnv = 7, remoteReader
	require.NoError(t, db.Create(&src).Error)
	return s, src
}

func remoteObject(sha, tree string, parents ...string) string {
	ids := make([]string, len(parents))
	for i, parent := range parents {
		ids[i] = fmt.Sprintf(`{"sha":%q}`, parent)
	}
	return fmt.Sprintf(`{"sha":%q,"tree":{"sha":%q},"parents":[%s],"committer":{"date":"2026-02-01T12:00:00Z"},"message":"不应透出上游提交说明"}`, sha, tree, strings.Join(ids, ","))
}

func remoteListing(tree string, entries ...string) *http.Response {
	return response(200, fmt.Sprintf(`{"sha":%q,"truncated":false,"tree":[%s]}`, tree, strings.Join(entries, ",")))
}

func fixtureBlobSHA(text string) string {
	return fmt.Sprintf("%x", sha1.Sum([]byte(fmt.Sprintf("blob %d\x00%s", len(text), text))))
}

func fixtureEntry(path, mode, text string) string {
	return fmt.Sprintf(`{"type":"blob","mode":%q,"path":%q,"size":%d,"sha":%q}`, mode, path, len(text), fixtureBlobSHA(text))
}

func fixtureBlob(text string) *http.Response {
	return response(200, fmt.Sprintf(`{"sha":%q,"encoding":"base64","size":%d,"content":%q}`, fixtureBlobSHA(text), len(text), base64.StdEncoding.EncodeToString([]byte(text))+"\n"))
}

// TestRemoteReadImportFiles 同时验证选择发生在下载之前，历史快照不会隐式跟随分支漂移。
func TestRemoteReadImportFiles(t *testing.T) {
	const text = "motd=测试\r\n"
	var calls []string
	s, src := remoteFixture(t, func(req *http.Request, route string) *http.Response {
		require.Equal(t, http.MethodGet, req.Method)
		calls = append(calls, route)
		switch route {
		case "branches/release%2Fone":
			return version("release/one", "a")
		case "git/commits/" + remoteBase:
			return response(200, remoteObject(remoteBase, remoteTree, remoteRoot))
		case "git/trees/" + remoteTree + "?recursive=1":
			return remoteListing(remoteTree, fixtureEntry("server.properties", "100644", text),
				fixtureEntry("world_nether/config.yml", "100644", "不应读取"), fixtureEntry(".env", "100644", "不应读取"),
				fixtureEntry("key.yml", "120000", "不应读取"), fixtureEntry("credentials/abc.yml", "100644", "不应读取"),
				fixtureEntry("runtime.jar", "100644", "不应读取"), fixtureEntry("ignored.yml", "100644", "未选"),
				fmt.Sprintf(`{"mode":"160000","path":"submodule","type":"commit","sha":%q}`, remoteRoot))
		case "git/blobs/" + fixtureBlobSHA(text):
			return fixtureBlob(text)
		case "git/blobs/" + fixtureBlobSHA("未选"):
			return fixtureBlob("未选")
		default:
			t.Fatalf("未授权读取 %s", route)
			return nil
		}
	})
	files, err := s.ReadImportFiles(t.Context(), src, func(path string) bool { return path == "server.properties" })
	require.NoError(t, err)
	require.Equal(t, map[string]string{"server.properties": text}, files)
	require.Equal(t, []string{"branches/release%2Fone", "git/commits/" + remoteBase, "git/trees/" + remoteTree + "?recursive=1", "git/blobs/" + fixtureBlobSHA(text), "branches/release%2Fone"}, calls)
	calls = nil
	files, err = s.ReadRemoteFiles(t.Context(), src, remoteBase, remoteTree, nil)
	require.NoError(t, err)
	require.Equal(t, map[string]string{"server.properties": text, "ignored.yml": "未选"}, files)
	require.NotContains(t, calls, "branches/release%2Fone")
	calls = nil
	files, err = s.ReadImportFiles(t.Context(), src, func(name string) bool { return name == "environments/default/types/arena/server.properties" })
	require.NoError(t, err)
	require.Equal(t, map[string]string{}, files)
	require.Equal(t, []string{"branches/release%2Fone", "git/commits/" + remoteBase, "git/trees/" + remoteTree + "?recursive=1", "branches/release%2Fone"}, calls)
}

// TestRemoteRejectChangedSource 旧绑定、观测前进、远端分支变化均不可产生可用导入快照。
func TestRemoteRejectChangedSource(t *testing.T) {
	for _, scenario := range []string{"源标识", "绑定修订", "仓库", "停用", "观测前进", "远端已变化", "远端读取中前进", "读取中重绑"} {
		t.Run(scenario, func(t *testing.T) {
			var svc *Service
			heads, calls := 0, 0
			s, src := remoteFixture(t, func(_ *http.Request, route string) *http.Response {
				calls++
				switch route {
				case "branches/release%2Fone":
					heads++
					if scenario == "远端已变化" || (scenario == "远端读取中前进" && heads == 2) {
						return version("release/one", "b")
					}
					return version("release/one", "a")
				case "git/commits/" + remoteBase:
					return response(200, remoteObject(remoteBase, remoteTree))
				case "git/trees/" + remoteTree + "?recursive=1":
					if scenario == "读取中重绑" {
						require.NoError(t, svc.store.db.Model(&model.GitOpsSource{}).Where("id = 1").Update("revision", 8).Error)
					}
					return remoteListing(remoteTree)
				default:
					t.Fatalf("意外请求 %s", route)
					return nil
				}
			})
			svc = s
			want := ErrSourceChanged
			switch scenario {
			case "源标识":
				src.ID++
			case "绑定修订":
				src.Revision++
			case "仓库":
				src.Repo = "other"
			case "停用":
				require.NoError(t, s.store.db.Model(&src).Update("enabled", false).Error)
				want = ErrSourceDisabled
			case "观测前进":
				src.Commit = remoteTip
			}
			files, err := s.ReadImportFiles(t.Context(), src, nil)
			require.ErrorIs(t, err, want)
			require.Nil(t, files)
			if !strings.HasPrefix(scenario, "远端") && scenario != "读取中重绑" {
				require.Zero(t, calls)
			}
		})
	}
}

// TestRemoteRejectUntrustedObjects 专门覆盖上游虽返回成功状态、内容却不完整或身份不符的情形。
func TestRemoteRejectUntrustedObjects(t *testing.T) {
	entry := fixtureEntry("server.properties", "100644", "abc")
	large := strings.Replace(entry, `"size":3`, `"size":524289`, 1)
	batch := func(count, size int) *http.Response {
		items := make([]string, count)
		for i := range items {
			items[i] = fmt.Sprintf(`{"type":"blob","mode":"100644","path":"config/%d.yml","size":%d,"sha":%q}`, i, size, remoteBase)
		}
		return remoteListing(remoteTree, items...)
	}
	for _, tc := range []struct {
		name       string
		commit     string
		tree, blob *http.Response
		want       error
	}{
		{"提交错配", remoteObject(remoteTip, remoteTree), nil, nil, errInvalidResponse},
		{"提交树不匹配", remoteObject(remoteBase, remoteRoot), nil, nil, ErrSourceChanged},
		{"错树", "", remoteListing(remoteRoot, entry), nil, errInvalidResponse},
		{"截断树", "", response(200, fmt.Sprintf(`{"sha":%q,"truncated":true,"tree":[]}`, remoteTree)), nil, ErrPayloadTooLarge},
		{"缺少完整性标识", "", response(200, fmt.Sprintf(`{"sha":%q,"tree":[]}`, remoteTree)), nil, errInvalidResponse},
		{"重名路径", "", remoteListing(remoteTree, entry, entry), nil, errInvalidResponse},
		{"选中软链接", "", remoteListing(remoteTree, fixtureEntry("link.yml", "120000", "abc")), nil, ErrInvalidPath},
		{"选中越界路径", "", remoteListing(remoteTree, fixtureEntry("../private.yml", "100644", "abc")), nil, ErrInvalidPath},
		{"选中敏感路径", "", remoteListing(remoteTree, fixtureEntry("World/config.yml", "100644", "abc")), nil, ErrInvalidPath},
		{"大小未知", "", remoteListing(remoteTree, strings.Replace(entry, `"size":3,`, "", 1)), nil, errInvalidResponse},
		{"元数据超限", "", remoteListing(remoteTree, entry, strings.Replace(large, "server.properties", "other.yml", 1)), nil, ErrPayloadTooLarge},
		{"文件数量超限", "", batch(257, 0), nil, ErrPayloadTooLarge},
		{"文件总量超限", "", batch(9, 512<<10), nil, ErrPayloadTooLarge},
		{"响应体超限", "", response(200, strings.Repeat(" ", (2<<20)+1)), nil, ErrPayloadTooLarge},
		{"自定义世界目录", "", remoteListing(remoteTree, fixtureEntry("lobby/level.dat", "100644", ""), fixtureEntry("lobby/paper-world.yml", "100644", "abc")), nil, ErrInvalidPath},
		{"祖先为链接", "", remoteListing(remoteTree, fixtureEntry("config", "120000", ""), fixtureEntry("config/server.yml", "100644", "abc")), nil, ErrInvalidPath},
		{"截断正文", "", remoteListing(remoteTree, entry), response(200, fmt.Sprintf(`{"sha":%q,"size":3,"encoding":"base64","content":"YWJj","truncated":true}`, fixtureBlobSHA("abc"))), ErrPayloadTooLarge},
		{"错误对象", "", remoteListing(remoteTree, entry), fixtureBlob("xyz"), errInvalidResponse},
		{"正文错配", "", remoteListing(remoteTree, entry), response(200, fmt.Sprintf(`{"sha":%q,"size":3,"encoding":"base64","content":"eHl6"}`, fixtureBlobSHA("abc"))), errInvalidResponse},
		{"非文本", "", remoteListing(remoteTree, fixtureEntry("server.properties", "100644", "a\x00b")), fixtureBlob("a\x00b"), ErrInvalidPath},
		{"明文配置", "", remoteListing(remoteTree, fixtureEntry("server.properties", "100644", fmt.Sprintf("rcon.%s=fixture-value", "pass"+"word"))), fixtureBlob(fmt.Sprintf("rcon.%s=fixture-value", "pass"+"word")), ErrInvalidReference},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, src := remoteFixture(t, func(_ *http.Request, route string) *http.Response {
				switch route {
				case "git/commits/" + remoteBase:
					if tc.commit != "" {
						return response(200, tc.commit)
					}
					return response(200, remoteObject(remoteBase, remoteTree))
				case "git/trees/" + remoteTree + "?recursive=1":
					require.NotNil(t, tc.tree)
					return tc.tree
				default:
					require.NotNil(t, tc.blob, "不应下载任何文件")
					return tc.blob
				}
			})
			files, err := s.ReadRemoteFiles(t.Context(), src, remoteBase, remoteTree, func(name string) bool {
				return !strings.HasSuffix(name, "level.dat") && name != "config"
			})
			require.ErrorIs(t, err, tc.want)
			require.NotContains(t, err.Error(), "fixture-value")
			require.Nil(t, files)
		})
	}
}

// TestRemoteHistoryAndBranches 历史按父标识逐项核实，既不盲信列表顺序也不向上层返回提交原文。
func TestRemoteHistoryAndBranches(t *testing.T) {
	s, src := remoteFixture(t, func(_ *http.Request, route string) *http.Response {
		switch route {
		case "branches?per_page=50&page=2":
			return response(200, `[{"name":"release/one"}]`)
		case "branches/release%2Fone":
			return version("release/one", "a")
		case "git/commits/" + remoteBase:
			return response(200, remoteObject(remoteBase, remoteTree, remoteRoot))
		case "git/commits/" + remoteRoot:
			return response(200, remoteObject(remoteRoot, remoteTree))
		case "git/commits/" + remoteTip:
			return response(200, remoteObject(remoteTip, remoteNewTree, remoteBase, remoteRoot))
		default:
			t.Fatalf("意外请求 %s", route)
			return nil
		}
	})
	page, err := s.RemoteBranches(t.Context(), src, 2)
	require.NoError(t, err)
	require.Equal(t, []string{src.Branch}, page.Branches)
	head, err := s.RemoteHead(t.Context(), src, src.Branch)
	require.NoError(t, err)
	require.Equal(t, RemoteRevision{Commit: remoteBase, Tree: remoteTree}, head)
	v, err := s.RemoteCommit(t.Context(), src, remoteBase)
	require.NoError(t, err)
	require.Equal(t, head, v)
	rows, err := s.RemoteHistory(t.Context(), src, remoteBase, 10)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, remoteRoot, rows[0].Parent)
	require.Equal(t, remoteRoot, rows[1].Commit)
	require.True(t, rows[0].CommittedAt.Equal(time.Date(2026, 2, 1, 12, 0, 0, 0, time.UTC)))
	require.NotContains(t, fmt.Sprint(rows), "不应透出上游提交说明")
	_, err = s.RemoteHistory(t.Context(), src, remoteTip, 2)
	require.ErrorIs(t, err, ErrMergeConflict)
	_, err = s.RemoteHistory(t.Context(), src, remoteBase, 101)
	require.ErrorIs(t, err, ErrInvalidRequest)
	_, err = s.RemoteCommit(t.Context(), src, "heads/main")
	require.ErrorIs(t, err, ErrInvalidRequest)
}

// TestRemoteCloseCancelsRead 中止生命周期时不让数据读取继续等待整个网络超时。
func TestRemoteCloseCancelsRead(t *testing.T) {
	started := make(chan struct{})
	s, src := remoteFixture(t, func(req *http.Request, _ string) *http.Response {
		close(started)
		<-req.Context().Done()
		return response(408, "")
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.RemoteCommit(context.Background(), src, remoteBase)
		done <- err
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("未发起读取")
	}
	s.Close()
	select {
	case err := <-done:
		require.Error(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("在途读取未取消")
	}
}

func assertRemoteJSON(t *testing.T, req *http.Request, want string) {
	t.Helper()
	var body json.RawMessage
	require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
	require.JSONEq(t, want, string(body))
}
