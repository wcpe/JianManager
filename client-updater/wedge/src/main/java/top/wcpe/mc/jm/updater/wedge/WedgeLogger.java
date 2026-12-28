package top.wcpe.mc.jm.updater.wedge;

import java.io.File;
import java.io.IOException;
import java.nio.file.Files;
import java.util.function.Consumer;
import java.util.logging.FileHandler;
import java.util.logging.Formatter;
import java.util.logging.Level;
import java.util.logging.LogRecord;


/** 楔子本地诊断日志，写入 gameDir/.jm-updater/logs/wedge.log。 */
final class WedgeLogger implements AutoCloseable {

    private static final Formatter FORMATTER = new Formatter() {
        @Override
        public String format(LogRecord record) {
            return String.format("%1$tF %1$tT.%1$tL [%2$s] [jm-updater-wedge] %3$s%n",
                    record.getMillis(), levelName(record.getLevel()), formatMessage(record));
        }
    };

    private final Consumer<LogRecord> sink;
    private final FileHandler handler;

    WedgeLogger(Consumer<LogRecord> sink) {
        this(sink, null);
    }

    private WedgeLogger(Consumer<LogRecord> sink, FileHandler handler) {
        this.sink = sink;
        this.handler = handler;
    }

    static WedgeLogger create(File gameDir) {
        FileHandler handler = null;
        try {
            File logDir = new File(new File(gameDir, ".jm-updater"), "logs");
            Files.createDirectories(logDir.toPath());
            File logFile = new File(logDir, "wedge.log");
            LocalLogRotator.prepare(logFile);
            handler = new FileHandler(logFile.getAbsolutePath(), true);
            handler.setEncoding("UTF-8");
            handler.setFormatter(FORMATTER);
            handler.setLevel(Level.ALL);
            return new WedgeLogger(handler::publish, handler);
        } catch (IOException | SecurityException e) {
            if (handler != null) {
                handler.close();
            }
            return new WedgeLogger(record -> { });
        }
    }

    private void publish(Level level, String msg, Throwable cause) {
        LogRecord record = new LogRecord(level, msg);
        record.setThrown(cause);
        sink.accept(record);
    }

    void info(String msg) {
        publish(Level.INFO, msg, null);
    }

    void warn(String msg) {
        warn(msg, null);
    }

    void warn(String msg, Throwable cause) {
        publish(Level.WARNING, msg, cause);
    }

    void error(String msg) {
        error(msg, null);
    }

    void error(String msg, Throwable cause) {
        publish(Level.SEVERE, msg, cause);
    }

    void debug(String msg) {
        publish(Level.FINE, msg, null);
    }

    @Override
    public void close() {
        if (handler != null) {
            handler.close();
        }
    }

    private static String levelName(Level level) {
        if (level.intValue() >= Level.SEVERE.intValue()) {
            return "ERROR";
        }
        if (level.intValue() >= Level.WARNING.intValue()) {
            return "WARN";
        }
        if (level.intValue() >= Level.INFO.intValue()) {
            return "INFO";
        }
        return "DEBUG";
    }
}
