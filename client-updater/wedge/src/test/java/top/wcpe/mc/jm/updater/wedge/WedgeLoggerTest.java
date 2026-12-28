package top.wcpe.mc.jm.updater.wedge;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.io.File;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.List;
import java.util.logging.Level;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** Wedge 本地日志文件回归测试：玩家侧排障必须能看到楔子启动与失败原因。 */
class WedgeLoggerTest {

    @Test
    void writesWedgeLogFileWhenConfigMissing(@TempDir Path tmp) throws Exception {
        File wedgeDir = tmp.resolve("wedge").toFile();
        File gameDir = tmp.resolve("game").toFile();
        wedgeDir.mkdirs();

        Wedge.runUpdate(wedgeDir, gameDir.getAbsolutePath(), Messages.forLanguage("zh"));

        Path logFile = gameDir.toPath().resolve(".jm-updater/logs/wedge.log");
        assertTrue(Files.isRegularFile(logFile), "楔子应写入 .jm-updater/logs/wedge.log");
        assertTrue(Files.size(logFile) > 0);
    }

    @Test
    void missingConfigWarnsAndSkipsCore(@TempDir Path tmp) throws Exception {
        List<Level> levels = new ArrayList<>();
        File gameDir = tmp.resolve("game").toFile();
        try (WedgeLogger log = new WedgeLogger(record -> levels.add(record.getLevel()))) {
            Wedge.runUpdate(tmp.toFile(), gameDir.getAbsolutePath(), Messages.forLanguage("zh"), log);
        }
        assertEquals(Level.WARNING, levels.get(levels.size() - 1));
        assertFalse(new File(gameDir, ".jm-updater/core").exists());
    }
}
