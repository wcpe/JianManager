package grpc

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/wcpe/JianManager/internal/worker/decompiler"
	workerembed "github.com/wcpe/JianManager/internal/worker/embed"
	"github.com/wcpe/JianManager/internal/worker/process"
	"github.com/wcpe/JianManager/proto/workerpb"
)

// zeroReader 是无限零字节源，供测试造可控大小的 zip 条目。
type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

// makeDecompileJar 造一个反编译测试 jar：
//   - blobSize>0 时写一个填充条目 blobName：blobMethod=zip.Store 令其磁盘体积≈blobSize（不压缩）；
//     blobMethod=zip.Deflate 且全零 → 磁盘体积极小但解压后=blobSize（zip bomb 造型）。
//   - texts 为若干普通 Deflate 文本条目。
func makeDecompileJar(t *testing.T, path, blobName string, blobMethod uint16, blobSize int, texts map[string]string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	f, err := os.Create(path)
	require.NoError(t, err)
	defer func() { require.NoError(t, f.Close()) }()
	zw := zip.NewWriter(f)
	if blobSize > 0 {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: blobName, Method: blobMethod})
		require.NoError(t, err)
		_, err = io.CopyN(w, zeroReader{}, int64(blobSize))
		require.NoError(t, err)
	}
	for name, content := range texts {
		w, err := zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
}

// TestPrepareDecompileTarget_JarEntryUsesEntrySizeNotJarSize 复现缺陷：
// 宿主 jar 远超上限（如 server.jar 43MB），但其中单个 class 仅几字节，
// 单条目反编译不得被整 jar 体积拒绝——否则服务端核心 jar 内 class 永远无法单条目反编译。
func TestPrepareDecompileTarget_JarEntryUsesEntrySizeNotJarSize(t *testing.T) {
	srv := &Server{}
	work := t.TempDir()
	jar := filepath.Join(work, "server.jar")
	over := maxDecompileInputBytes + 1<<20 // 17MB 填充（Store 不压缩），令 jar 磁盘体积超整体上限
	makeDecompileJar(t, jar, "BigBlob.bin", zip.Store, over, map[string]string{
		"io/papermc/paperclip/Main.class": "FAKE-MAIN-CLASS",
	})
	info, err := os.Stat(jar)
	require.NoError(t, err)
	require.Greater(t, info.Size(), int64(maxDecompileInputBytes), "前置：宿主 jar 须超整体上限，才测得到点")

	target, jarEntry, cleanup, perr := srv.prepareDecompileTarget(jar, "server.jar", "io/papermc/paperclip/Main.class")
	if cleanup != nil {
		defer cleanup()
	}
	require.NoError(t, perr, "大 jar 内小 class 单条目反编译不应被整 jar 体积拒绝")
	require.Empty(t, jarEntry)
	b, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, "FAKE-MAIN-CLASS", string(b))
}

// TestPrepareDecompileTarget_OversizeEntryRejected 校验 zip bomb 防护：
// jar 磁盘体积很小（压缩后），但单条目解压后超上限 → 仍须拒绝，不得静默截断。
func TestPrepareDecompileTarget_OversizeEntryRejected(t *testing.T) {
	srv := &Server{}
	work := t.TempDir()
	jar := filepath.Join(work, "bomb.jar")
	makeDecompileJar(t, jar, "Huge.class", zip.Deflate, maxDecompileInputBytes+1<<20, nil) // 17MB 全零，deflate 后极小
	info, err := os.Stat(jar)
	require.NoError(t, err)
	require.Less(t, info.Size(), int64(maxDecompileInputBytes), "前置：jar 磁盘体积须小于上限，才能证明是条目守卫在拒绝")

	_, _, cleanup, perr := srv.prepareDecompileTarget(jar, "bomb.jar", "Huge.class")
	if cleanup != nil {
		defer cleanup()
	}
	require.Error(t, perr, "超大单 class 条目须被拒绝，不得静默截断")
	require.Contains(t, perr.Error(), "过大")
}

// TestPrepareDecompileTarget_WholeJarStillLimited 校验整 jar 反编译（entry 空）仍按整体大小判限。
func TestPrepareDecompileTarget_WholeJarStillLimited(t *testing.T) {
	srv := &Server{}
	work := t.TempDir()
	jar := filepath.Join(work, "big.jar")
	over := maxDecompileInputBytes + 1<<20
	makeDecompileJar(t, jar, "BigBlob.bin", zip.Store, over, map[string]string{"a.class": "x"})

	_, _, cleanup, perr := srv.prepareDecompileTarget(jar, "big.jar", "")
	if cleanup != nil {
		defer cleanup()
	}
	require.Error(t, perr, "整 jar 超整体上限须被拒绝")
	require.Contains(t, perr.Error(), "过大")
}

func TestCheckFileSize(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.class")
	require.NoError(t, os.WriteFile(small, []byte("cafebabe"), 0o644))
	require.NoError(t, checkFileSize(small, maxDecompileInputBytes))

	// 超限拒绝。
	require.Error(t, checkFileSize(small, 4))
	// 目录拒绝。
	require.Error(t, checkFileSize(dir, maxDecompileInputBytes))
	// 不存在拒绝。
	require.Error(t, checkFileSize(filepath.Join(dir, "nope"), maxDecompileInputBytes))
}

func TestExtractClassFromJar(t *testing.T) {
	work := t.TempDir()
	jar := filepath.Join(work, "plugin.jar")
	makeTestZip(t, jar, map[string]string{
		"com/example/Foo.class": "FAKE-CLASS-BYTES",
		"plugin.yml":            "name: Foo\n",
	})

	tmp, err := extractClassFromJar(jar, "com/example/Foo.class")
	require.NoError(t, err)
	defer os.Remove(tmp)
	require.True(t, strings.HasSuffix(tmp, ".class"))
	b, err := os.ReadFile(tmp)
	require.NoError(t, err)
	require.Equal(t, "FAKE-CLASS-BYTES", string(b))

	// 不存在的条目报错。
	_, err = extractClassFromJar(jar, "no/such/Class.class")
	require.Error(t, err)
}

// newDecompileServer 起一个带已注册实例的 Server（不注入 decompiler）。
func newDecompileServer(t *testing.T) (*Server, string, string) {
	t.Helper()
	tmp := t.TempDir()
	srv := NewServer(process.NewManager(tmp), "test-node", nil, nil, nil)
	const uuid = "22222222-2222-2222-2222-222222222222"
	workDir := filepath.Join(tmp, "inst")
	resp, err := srv.CreateInstance(context.Background(), &workerpb.CreateInstanceRequest{
		InstanceUuid: uuid,
		Name:         "dec",
		StartCommand: "noop",
		WorkDir:      workDir,
		ProcessType:  "direct",
	})
	require.NoError(t, err)
	require.True(t, resp.Success, resp.Error)
	return srv, uuid, workDir
}

func TestDecompileClass_NoProvider(t *testing.T) {
	srv, uuid, _ := newDecompileServer(t)
	// 未注入 decompiler → 降级（success=false），不报 gRPC 错误。
	resp, err := srv.DecompileClass(context.Background(), &workerpb.DecompileClassRequest{
		InstanceUuid: uuid,
		Path:         "Foo.class",
	})
	require.NoError(t, err)
	require.False(t, resp.Success)
	require.Contains(t, resp.Error, "反编译")
}

func TestDecompileClass_InstanceNotFound(t *testing.T) {
	srv, _, _ := newDecompileServer(t)
	_, err := srv.DecompileClass(context.Background(), &workerpb.DecompileClassRequest{
		InstanceUuid: "nope",
		Path:         "Foo.class",
	})
	require.Error(t, err)
}

func TestDecompileClass_PathTraversalRejected(t *testing.T) {
	srv, uuid, _ := newDecompileServer(t)
	srv.SetDecompiler(decompiler.NewProvider(decompiler.Config{}))
	_, err := srv.DecompileClass(context.Background(), &workerpb.DecompileClassRequest{
		InstanceUuid: uuid,
		Path:         "../../etc/passwd.class",
	})
	require.Error(t, err) // 越界在 java 解析前被 validatePath 拦截
}

// findJavacForTest 找 JAVA_HOME 下的 javac（编译测试 class 用）；无则空串。
func findJavacForTest() (javaBin, javacBin string) {
	exeJava, exeJavac := "java", "javac"
	if runtime.GOOS == "windows" {
		exeJava, exeJavac = "java.exe", "javac.exe"
	}
	jh := os.Getenv("JAVA_HOME")
	if jh == "" {
		jb, errJava := exec.LookPath(exeJava)
		jc, errJavac := exec.LookPath(exeJavac)
		if errJava == nil && errJavac == nil {
			return jb, jc
		}
		return "", ""
	}
	jb := filepath.Join(jh, "bin", exeJava)
	jc := filepath.Join(jh, "bin", exeJavac)
	if fileStat(jb) && fileStat(jc) {
		return jb, jc
	}
	return "", ""
}

func fileStat(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// 只替换传输层，固定摘要、落盘与缓存均走真实 Provider，不访问公共仓库。
func offlineCFRProvider(t *testing.T, jar []byte) *decompiler.Provider {
	t.Helper()
	return decompiler.NewProvider(decompiler.Config{
		CacheDir:      t.TempDir(),
		AllowDownload: true,
		HTTPClient: &http.Client{Transport: testHTTPTransport(func(req *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(jar)), Request: req}, nil
		})},
	})
}

func TestDecompileClass_RejectsWrongCFRFixture(t *testing.T) {
	prov := offlineCFRProvider(t, []byte("invalid"))
	path, err := prov.Resolve()
	require.Error(t, err)
	require.Empty(t, path)
}

// TestDecompileClass_RealCFR 真机端到端。准备依赖与测试分离，专用入口缺少 JAR 或 JDK 必须失败。
func TestDecompileClass_RealCFR(t *testing.T) {
	var jar []byte
	if path := os.Getenv("JM_TEST_CFR_JAR"); path != "" {
		var err error
		jar, err = os.ReadFile(path)
		require.NoError(t, err, "读取 CFR 测试制品失败")
	} else {
		if testing.Short() {
			t.Skip("short 模式跳过真机反编译")
		}
		jar = workerembed.CFRJar()
		if len(jar) == 0 {
			t.Skip("未准备 CFR，请先执行 make embed-cfr 或设置 JM_TEST_CFR_JAR")
		}
	}
	java, javac := findJavacForTest()
	require.NotEmpty(t, javac, "反编译验收需要完整 JDK")
	prov := offlineCFRProvider(t, jar)
	_, err := prov.Resolve()
	require.NoError(t, err, "CFR 测试制品校验失败")
	srv, uuid, workDir := newDecompileServer(t)
	require.NoError(t, os.MkdirAll(workDir, 0o755))
	srv.SetDecompiler(prov)

	// 在实例工作目录里编译一个最小类。
	require.NoError(t, os.WriteFile(filepath.Join(workDir, "Hi.java"),
		[]byte("public class Hi {\n  public int add(int a,int b) { return a+b; }\n  public String greet(){ return \"hello\"; }\n}\n"), 0o644))
	out, err := exec.CommandContext(t.Context(), javac, "-d", workDir, filepath.Join(workDir, "Hi.java")).CombinedOutput()
	require.NoError(t, err, "javac 失败: %s", out)

	// 重编译时只允许解析返回的源码。原始 class 不在编译和执行的类路径上。
	check := func(t *testing.T, resp *workerpb.DecompileClassResponse) {
		t.Helper()
		require.True(t, resp.Success, resp.Error)
		require.False(t, resp.Truncated)
		require.Equal(t, "CFR "+decompiler.CFRVersion, resp.Decompiler)
		dir := t.TempDir()
		const probe = `public class Check {
    public static void main(String[] args) {
        Hi hi = new Hi();
        if (hi.add(19, -7) != 12 || !"hello".equals(hi.greet())) {
            throw new AssertionError();
        }
    }
}`
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Hi.java"), []byte(resp.Source), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "Check.java"), []byte(probe), 0o600))
		for _, cmd := range []*exec.Cmd{
			exec.CommandContext(t.Context(), javac, "-encoding", "UTF-8", "-proc:none", "-classpath", ".", "Hi.java", "Check.java"),
			exec.CommandContext(t.Context(), java, "-cp", ".", "Check"),
		} {
			cmd.Dir = dir
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		}
	}

	t.Run("反编译工作目录内 class", func(t *testing.T) {
		resp, err := srv.DecompileClass(context.Background(), &workerpb.DecompileClassRequest{
			InstanceUuid: uuid,
			Path:         "Hi.class",
		})
		require.NoError(t, err)
		check(t, resp)
	})

	t.Run("反编译 jar 内 class", func(t *testing.T) {
		// 把 Hi.class 打进一个 jar。
		jarPath := filepath.Join(workDir, "lib.jar")
		classBytes, rerr := os.ReadFile(filepath.Join(workDir, "Hi.class"))
		require.NoError(t, rerr)
		f, cerr := os.Create(jarPath)
		require.NoError(t, cerr)
		zw := zip.NewWriter(f)
		w, werr := zw.Create("Hi.class")
		require.NoError(t, werr)
		_, werr = w.Write(classBytes)
		require.NoError(t, werr)
		require.NoError(t, zw.Close())
		require.NoError(t, f.Close())

		resp, err := srv.DecompileClass(context.Background(), &workerpb.DecompileClassRequest{
			InstanceUuid: uuid,
			Path:         "lib.jar",
			Entry:        "Hi.class",
		})
		require.NoError(t, err)
		check(t, resp)
	})
}
