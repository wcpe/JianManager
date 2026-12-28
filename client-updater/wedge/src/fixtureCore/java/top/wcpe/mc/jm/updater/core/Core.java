package top.wcpe.mc.jm.updater.core;

import java.io.IOException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.Map;
import java.util.concurrent.CountDownLatch;

/** 由楔子在独立类加载器中执行，模拟超时、异常和成功启动。 */
public final class Core {
    private Core() { }

    public static int run(Map<String, String> context) throws IOException, InterruptedException {
        if ("block".equals(context.get("testMode"))) {
            new CountDownLatch(1).await();
        }
        if ("throw".equals(context.get("testMode"))) {
            throw new IllegalStateException("模拟启动失败");
        }
        Path state = Paths.get(context.get("gameDir"), ".jm-updater");
        Files.createDirectories(state);
        Files.createFile(state.resolve("core-ran.marker"));
        return 0;
    }
}
