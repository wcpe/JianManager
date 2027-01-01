package jm.maintenance;

import java.nio.file.*;
import java.security.MessageDigest;
import java.util.HexFormat;
import java.util.Map;
import java.util.TreeMap;
import com.google.gson.Gson;
import org.bukkit.plugin.Plugin;
import org.bukkit.plugin.java.JavaPlugin;

/** Capture loaded plugin sources once at startup. Never re-hash a replacement as live code. */
public final class WindowReceipt extends JavaPlugin {
    private final Map<String, String> hashes = new TreeMap<>();
    @Override public void onEnable() {
        try {
            Class.forName("io.papermc.paper.threadedregions.RegionizedServer");
            getServer().getGlobalRegionScheduler().runAtFixedRate(this, task -> publish(), 20, 20);
        } catch (ClassNotFoundException ordinaryServer) {
            getServer().getScheduler().runTaskTimer(this, this::publish, 20, 20);
        }
    }
    private String source(Plugin plugin) {
        try {
            var url = plugin.getClass().getProtectionDomain().getCodeSource().getLocation();
            if (!"file".equals(url.getProtocol())) return "";
            var path = Path.of(url.toURI());
            if (!Files.isRegularFile(path, LinkOption.NOFOLLOW_LINKS)) return "";
            var digest = MessageDigest.getInstance("SHA-256");
            try (var input = Files.newInputStream(path, LinkOption.NOFOLLOW_LINKS)) {
                byte[] chunk = new byte[65536];
                for (int n; (n = input.read(chunk)) != -1;) digest.update(chunk, 0, n);
            }
            return HexFormat.of().formatHex(digest.digest());
        } catch (Exception unavailable) { return ""; }
    }
    private void publish() {
        try {
            Path dir = getDataFolder().toPath();
            Files.createDirectories(dir);
            if (Files.isSymbolicLink(dir)) return;
            var items = new java.util.ArrayList<Map<String, Object>>();
            for (Plugin plugin : getServer().getPluginManager().getPlugins()) {
                String name = plugin.getName();
                var hash = hashes.computeIfAbsent(name, key -> source(plugin));
                items.add(Map.of("name", name, "version", plugin.getDescription().getVersion(),
                        "enabled", plugin.isEnabled(), "sha256", hash));
            }
            String json = new Gson().toJson(Map.of("pid", ProcessHandle.current().pid(), "port", getServer().getPort(),
                    "time", System.currentTimeMillis(), "online", getServer().getOnlinePlayers().size(), "plugins", items));
            Path tmp = Files.createTempFile(dir, "status-", ".pending");
            Files.writeString(tmp, json);
            Files.move(tmp, dir.resolve("status.json"), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
        } catch (Exception ignored) {
            // Stale reports are never treated as evidence of a running plugin.
        }
    }
}
