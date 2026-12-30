// 验收缺口补足的**最小游戏服夹具**（真实 java 进程，非 sleep 假进程）。
//
// 为什么必须有它：收养（adopt）链路的三个下游验收项——心跳报 RUNNING、健康巡检覆盖、
// Stop 可用——此前的端到端用例要么只断言内存表快照，要么拿 `sleep` 当替身。`sleep` 与真实
// MC 服务端的差别恰好落在被判定的那几处：它不写日志（采集侧观察不到）、不读 stdin（wrapper
// 的 `stop` 控制帧无人消费 → 只能等超时强杀）、不响应 SIGTERM（优雅退出链路完全没被走到）、
// 不监听端口（响应维度探针恒失败）。用它做替身等于把「链路是否真的通了」换成了「函数是否
// 被调到了」。
//
// 约束（刻意）：只用 JDK 自带 API、Java 8 兼容、不依赖任何 MC 服务端 jar。CI 上没有 java
// 时用例直接 t.Skip——夹具本身不做任何环境探测。
//
// 行为（与真实 MC 服务端的可观测特征一一对应）：
//   - 启动后周期性向 stdout 追加日志行（模拟服务端日志），供采集/Terminal 侧观察；
//   - 读 stdin 的 `stop` 后走优雅关服序列再退出——wrapper 的
//     `stop` 控制帧因此能被消费，停止不再是「等到超时被强杀」；
//   - 注册 SIGTERM shutdown hook，收到信号同样走优雅关服序列（direct/强杀路径验收用）；
//   - --metrics 由系统分配空闲端口，启动成功后通过独立的回环连接告知测试端。
//   - 该连接只传生命周期事件，不依赖控制台转发、日志文案或轮询磁盘。

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
import com.sun.net.httpserver.HttpServer;

import java.io.BufferedReader;
import java.io.DataOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.Socket;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

public final class MinecraftServerStub {

    private static final AtomicBoolean stopping = new AtomicBoolean(false);
    private static volatile String name = "stub";
    // 与 Go 夹具的事件编号一致。信号、EOF 以及 end 均不能冒充 stop 指令。
    private static final int READY = 1;
    private static final int CONSOLE_STOP = 2;
    private static final int SAVED = 3;
    private static final int NORMAL_EXIT = 4;
    private static final CountDownLatch saved = new CountDownLatch(1);
    private static DataOutputStream events;

    public static void main(String[] args) throws Exception {
        boolean metrics = false;
        int eventPort = 0;
        for (int i = 0; i < args.length; i++) {
            if ("--metrics".equals(args[i])) {
                metrics = true;
            } else if ("--name".equals(args[i])) {
                name = args[++i];
            } else if ("--events".equals(args[i])) {
                eventPort = Integer.parseInt(args[++i]);
            }
        }
        try (Socket socket = new Socket("127.0.0.1", eventPort)) {
            events = new DataOutputStream(socket.getOutputStream());
            Runtime.getRuntime().addShutdownHook(new Thread(() -> shutdown("SIGTERM-hook")));

            log("Starting minecraft server stub " + name);
            log("Done (0.421s)! For help, type \"help\"");

            HttpServer server = metrics ? startHttp(0) : null;
            ScheduledExecutorService ticker = Executors.newSingleThreadScheduledExecutor();
            try {
                events.writeByte(READY);
                events.writeShort(server == null ? 0 : server.getAddress().getPort());
                events.flush();
                runUntilStopped(ticker);
            } finally {
                ticker.shutdownNow();
                if (server != null) {
                    server.stop(0);
                }
            }
            reportShutdown(NORMAL_EXIT);
        }
    }

    private static void runUntilStopped(ScheduledExecutorService ticker) throws InterruptedException {
        ticker.scheduleAtFixedRate(new Runnable() {
            private int n = 0;

            @Override
            public void run() {
                if (stopping.get()) {
                    return;
                }
                n++;
                log("[Server thread/INFO] tick " + n + " players=0 tps=20.0");
            }
        }, 1, 1, TimeUnit.SECONDS);

        // stdin 控制台：真实 MC 服务端常驻读 stdin，wrapper 的 stop 帧即写在这里。
        // 读到 EOF 也退出（wrapper 关闭 stdin 管道是它的停止意图）。
        Thread console = new Thread(new Runnable() {
            @Override
            public void run() {
                try {
                    InputStream in = System.in;
                    BufferedReader reader = new BufferedReader(new InputStreamReader(in, StandardCharsets.UTF_8));
                    String line;
                    while ((line = reader.readLine()) != null) {
                        String cmd = line.trim();
                        if (cmd.isEmpty()) {
                            continue;
                        }
                        log("[Server thread/INFO] console command: " + cmd);
                        if ("stop".equalsIgnoreCase(cmd) || "end".equalsIgnoreCase(cmd)) {
                            shutdown("console-" + cmd);
                            break;
                        }
                    }
                    // EOF：wrapper 关掉了 stdin 管道（停止意图），按优雅关服处理。
                    shutdown("stdin-eof");
                } catch (IOException e) {
                    shutdown("stdin-error");
                }
            }
        });
        console.setDaemon(true);
        console.setName("console");
        console.start();

        // 收到停止意图时保存可能尚未完成，等到 shutdown 确实收尾再退出。
        saved.await();
    }

    private static void shutdown(String reason) {
        if (!stopping.compareAndSet(false, true)) {
            return;
        }
        try {
            if ("console-stop".equalsIgnoreCase(reason)) {
                reportShutdown(CONSOLE_STOP);
            }
            log("[Server thread/INFO] Stopping the server (" + reason + ")");
            log("[Server thread/INFO] Saving worlds");
            reportShutdown(SAVED);
        } finally {
            saved.countDown();
        }
    }

    // 用例可能先关闭事件接收端。回执写入失败不能中断保存和退出。
    private static void reportShutdown(int event) {
        try {
            events.writeByte(event);
            events.flush();
        } catch (IOException ex) {
            log("Shutdown event " + event + " not delivered: " + ex.getMessage());
        }
    }

    private static HttpServer startHttp(int port) throws IOException {
        HttpServer srv = HttpServer.create(new InetSocketAddress("127.0.0.1", port), 0);
        srv.createContext("/metrics", new HttpHandler() {
            @Override
            public void handle(HttpExchange ex) throws IOException {
                byte[] body = ("# stub metrics\nstub_up 1\nstub_name{" + name + "} 1\n")
                        .getBytes(StandardCharsets.UTF_8);
                ex.getResponseHeaders().set("Content-Type", "text/plain; charset=utf-8");
                ex.sendResponseHeaders(200, body.length);
                OutputStream os = ex.getResponseBody();
                os.write(body);
                os.close();
            }
        });
        // 简单探针使用 HttpServer 自带的执行器，stop 不会回收外部线程池。
        srv.start();
        return srv;
    }

    private static void log(String line) {
        System.out.println(line);
        System.out.flush();
    }
}
