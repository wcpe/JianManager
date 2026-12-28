package top.wcpe.mc.jm.updater.wedge;

import org.junit.jupiter.api.BeforeAll;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import com.sun.net.httpserver.HttpServer;

import java.io.File;
import java.io.OutputStream;
import java.net.InetSocketAddress;
import java.net.Socket;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.Map;
import java.util.Properties;
import java.util.concurrent.atomic.AtomicInteger;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/**
 * Wedge.runUpdate 端到端测试（gradle-wrapper 模式）。
 *
 * <p>用 {@link HttpServer} 模拟 CP 端点，加载独立的测试 core，验证：
 * 首次启动拉取 core / 版本升级 / 版本相等 / CP 不可达用本地 / CP 不可达无本地 fail-open。
 */
class WedgePremainTest {

    private static byte[] fakeCore;

    @BeforeAll
    static void loadFixture() throws Exception {
        fakeCore = Files.readAllBytes(CoreLoaderTest.fixtureCoreJar().toPath());
    }

    private String sha256Hex(byte[] data) throws Exception {
        MessageDigest md = MessageDigest.getInstance("SHA-256");
        byte[] hash = md.digest(data);
        StringBuilder sb = new StringBuilder();
        for (byte b : hash) {
            sb.append(String.format("%02x", b));
        }
        return sb.toString();
    }

    private String writeConfig(File wedgeDir, String endpoint) throws Exception {
        wedgeDir.mkdirs();
        String json = "{\"channel\":\"test-ch\",\"key\":\"test-key\","
                + "\"endpoint\":\"" + endpoint + "\","
                + "\"timeoutSec\":15,\"bootConfirmSec\":1,"
                + "\"telemetry\":false,\"extraField\":\"hello\"}";
        Files.write(new File(wedgeDir, "jm-updater.json").toPath(), json.getBytes(StandardCharsets.UTF_8));
        return json;
    }

    private void stageLocalCore(File coreDir, String sha, long version) throws Exception {
        coreDir.mkdirs();
        byte[] jar = fakeCore;
        // 为了让本地 jar 与远程不同 sha，用不同内容（简单用版本号填充）
        Files.write(new File(coreDir, sha + ".jar").toPath(), jar);
        Properties p = new Properties();
        p.setProperty("selectedSha", sha);
        p.setProperty("selectedVersion", Long.toString(version));
        try (OutputStream out = Files.newOutputStream(new File(coreDir, "state.properties").toPath())) {
            p.store(out, null);
        }
    }

    private HttpServer startCoreEndpointServer(byte[] jarBytes, long version) throws Exception {
        String sha = sha256Hex(jarBytes);
        HttpServer server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        int port = server.getAddress().getPort();

        server.createContext("/api/v1/client-channels/test-ch/updater-core", exchange -> {
            String json = "{\"version\":" + version + ",\"sha256\":\"" + sha + "\","
                    + "\"downloadUrl\":\"http://127.0.0.1:" + port + "/core.jar\","
                    + "\"size\":" + jarBytes.length + "}";
            exchange.sendResponseHeaders(200, json.length());
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(json.getBytes(StandardCharsets.UTF_8));
            }
        });
        server.createContext("/core.jar", exchange -> {
            exchange.sendResponseHeaders(200, jarBytes.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(jarBytes);
            }
        });
        server.start();
        return server;
    }

    private void runUpdate(File wedgeDir, File gameDir) throws Exception {
        // 测试自己控制确认时机，不在临时目录回收后留下后台写入。
        try (WedgeLogger log = new WedgeLogger(record -> { })) {
            Wedge.runUpdate(wedgeDir, gameDir.getAbsolutePath(), Messages.forLanguage("en"), log,
                    (seconds, task) -> {
                        assertEquals(1, seconds);
                        task.run();
                    });
        }
    }

    private boolean coreRan(File gameDir) {
        return new File(gameDir, ".jm-updater/core-ran.marker").isFile();
    }

    @Test
    void configurationKeyIsMaskedBeforeFormatting() {
        assertEquals("<empty>", Wedge.maskKey(null));
        assertEquals("t***", Wedge.maskKey("test-key"));
        assertEquals("123456789***", Wedge.maskKey("123456789abcdef"));
    }

    @Test
    void firstStartDownloadsCoreAndRunsIt(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();
        byte[] jar = fakeCore;

        HttpServer server = startCoreEndpointServer(jar, 1);
        try {
            String url = "http://127.0.0.1:" + server.getAddress().getPort() + "/api/v1";
            writeConfig(wedgeDir, url);

            runUpdate(wedgeDir, gameDir);

            assertTrue(coreRan(gameDir), "首次启动应下载 core 并调用 Core.run");
            File coreDir = new File(gameDir, ".jm-updater/core");
            String sha = sha256Hex(jar);
            assertTrue(new File(coreDir, sha + ".jar").isFile(), "core jar 应下载到 core/<sha>.jar");
            assertTrue(CoreSelector.readSummary(coreDir).hasPending);
            assertTrue(new File(coreDir, "pending.confirmed").isFile());
        } finally {
            server.stop(0);
        }
    }

    @Test
    void versionUpgradeDownloadsNewAndTrials(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();
        File coreDir = new File(gameDir, ".jm-updater/core");
        byte[] jar = fakeCore;

        // 本地已有一个旧版 core（version=1）
        stageLocalCore(coreDir, "oldSha123", 1);
        // 清除 marker（stageLocalCore 用的 jar 与远程同内容，但 sha 标记不同）
        new File(gameDir, ".jm-updater/core-ran.marker").delete();

        HttpServer server = startCoreEndpointServer(jar, 2); // CP 返回 version=2 > 本地 1
        try {
            String url = "http://127.0.0.1:" + server.getAddress().getPort() + "/api/v1";
            writeConfig(wedgeDir, url);

            runUpdate(wedgeDir, gameDir);

            assertTrue(coreRan(gameDir), "应下载新版 core 并调用 Core.run");
            String newSha = sha256Hex(jar);
            assertTrue(new File(coreDir, newSha + ".jar").isFile(), "新版 core jar 应被下载");
            Properties st = new Properties();
            try (java.io.InputStream in = Files.newInputStream(new File(coreDir, "state.properties").toPath())) {
                st.load(in);
            }
            // 新版应处于 pending trial 状态（pendingTried=true，因为 CoreSelector.select 已执行）
            assertEquals(newSha, st.getProperty("pendingSha"), "新版应设为 pending");
            assertEquals("2", st.getProperty("pendingVersion"));
        } finally {
            server.stop(0);
        }
    }

    @Test
    void versionEqualUsesLocalCore(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();
        File coreDir = new File(gameDir, ".jm-updater/core");
        byte[] jar = fakeCore;

        stageLocalCore(coreDir, "localSha", 3);
        new File(gameDir, ".jm-updater/core-ran.marker").delete();

        // CP 返回 version=3 = 本地 selected → 不下载
        AtomicInteger downloadCount = new AtomicInteger(0);
        HttpServer server = startCoreEndpointServer(jar, 3);
        // 覆盖 /core.jar handler 来计数下载
        server.removeContext("/core.jar");
        server.createContext("/core.jar", exchange -> {
            downloadCount.incrementAndGet();
            exchange.sendResponseHeaders(200, jar.length);
            try (OutputStream os = exchange.getResponseBody()) {
                os.write(jar);
            }
        });
        try {
            String url = "http://127.0.0.1:" + server.getAddress().getPort() + "/api/v1";
            writeConfig(wedgeDir, url);

            runUpdate(wedgeDir, gameDir);

            // 本地 jar 是 fakeCore 的内容，可以被加载和运行
            // 但 stageLocalCore 用的 sha 是 "localSha" 不是真实 sha，所以 jar 文件名不同
            // CoreSelector.select 会返回 selected jar → CoreLoader.loadAndRun → Core.run
            assertTrue(coreRan(gameDir), "版本相等应直接用本地 core");
            assertEquals(0, downloadCount.get(), "版本相等不应下载");
        } finally {
            server.stop(0);
        }
    }

    private void runWithOfflineEndpoint(File wedgeDir, File gameDir) throws Exception {
        // 仅绑定回环端口，不监听；调用结束前始终占有该端口。
        try (Socket port = new Socket()) {
            port.bind(new InetSocketAddress("127.0.0.1", 0));
            writeConfig(wedgeDir, "http://127.0.0.1:" + port.getLocalPort() + "/api/v1");
            runUpdate(wedgeDir, gameDir);
        }
    }

    @Test
    void cpUnreachableWithLocalCoreUsesLocal(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();
        File coreDir = new File(gameDir, ".jm-updater/core");

        stageLocalCore(coreDir, "localSha", 1);
        new File(gameDir, ".jm-updater/core-ran.marker").delete();

        runWithOfflineEndpoint(wedgeDir, gameDir);

        assertTrue(coreRan(gameDir), "CP 不可达但有本地 core → 应使用本地 core");
    }

    @Test
    void cpUnreachableNoLocalCoreFailsOpen(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();

        runWithOfflineEndpoint(wedgeDir, gameDir);

        assertFalse(coreRan(gameDir), "CP 不可达且无本地 core → fail-open 放行，不调用 Core.run");
        assertFalse(gameDir.exists() && new File(gameDir, ".jm-updater/core").isDirectory(),
                "不应创建 core 目录");
    }

    @Test
    void configJsonPassedToCoreCtx() {
        String configJson = "{\n  \"channel\": \"stable\", \"telemetry\": false, \"future\": 123\n}";
        WedgeConfig config = WedgeConfig.fromJson(configJson);
        Map<String, String> ctx = Wedge.buildContext("game", config, 17L, configJson);

        assertEquals(configJson, ctx.get("configJson"), "未知键和空白也应原样保留");
        assertEquals("game", ctx.get("gameDir"));
        assertEquals("stable", ctx.get("channel"));
        assertEquals("false", ctx.get("telemetry"));
        assertEquals("17", ctx.get("coreVersion"));
    }
}
