package jm.maintenance;

import com.google.inject.Inject;
import com.velocitypowered.api.command.SimpleCommand;
import com.velocitypowered.api.event.PostOrder;
import com.velocitypowered.api.event.Subscribe;
import com.velocitypowered.api.event.connection.LoginEvent;
import com.velocitypowered.api.event.connection.PreLoginEvent;
import com.velocitypowered.api.event.player.ServerConnectedEvent;
import com.velocitypowered.api.event.player.ServerPreConnectEvent;
import java.util.TreeMap;
import java.util.concurrent.ConcurrentHashMap;
import com.velocitypowered.api.event.proxy.ProxyInitializeEvent;
import com.velocitypowered.api.event.ResultedEvent;
import com.velocitypowered.api.plugin.annotation.DataDirectory;
import com.velocitypowered.api.proxy.ProxyServer;
import net.kyori.adventure.text.Component;
import java.nio.file.*;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;

/** One dedicated proxy. A closed window survives a proxy restart. */
public final class WindowGate implements SimpleCommand {
    private final ProxyServer proxy;
    private final Path directory;
    private final AtomicLong joined = new AtomicLong();
    private final AtomicLong denied = new AtomicLong();
    private final ConcurrentHashMap<String, AtomicLong> entries = new ConcurrentHashMap<>();
    private volatile String refuge = "";
    private volatile String owner = "unavailable";
    private static final Component PAUSED = Component.text("Server under maintenance");
    @Inject
    public WindowGate(ProxyServer proxy, @DataDirectory Path directory) {
        this.proxy = proxy;
        this.directory = directory;
    }
    private void save(String path, String value) throws Exception {
        Path tmp = Files.createTempFile(directory, "window-", ".pending");
        Files.writeString(tmp, value);
        Files.move(tmp, directory.resolve(path), StandardCopyOption.ATOMIC_MOVE, StandardCopyOption.REPLACE_EXISTING);
    }
    @Subscribe
    public void start(ProxyInitializeEvent event) throws Exception {
        Files.createDirectories(directory);
        if (Files.isSymbolicLink(directory)) throw new IllegalStateException();
        Path marker = directory.resolve("owner");
        if (Files.notExists(marker, LinkOption.NOFOLLOW_LINKS)) save("owner", "open");
        if (!Files.isRegularFile(marker, LinkOption.NOFOLLOW_LINKS)) throw new IllegalStateException();
        String previous = Files.readString(marker);
        if (previous.matches("open|[a-f0-9]{64}")) owner = previous;
        if (previous.matches("[a-f0-9]{64}:[a-z0-9_-]{1,64}")) {
            refuge = previous.substring(65);
            owner = previous.substring(0,64);
        }
        proxy.getCommandManager().register("jmwindow", this);
        proxy.getScheduler().buildTask(this, this::report).repeat(1, TimeUnit.SECONDS).schedule();
    }
    @Subscribe(order = PostOrder.LAST)
    public void preLogin(PreLoginEvent event) {
        if (!owner.equals("open")) {
            denied.incrementAndGet();
            event.setResult(PreLoginEvent.PreLoginComponentResult.denied(PAUSED));
        }
    }
    @Subscribe(order = PostOrder.LAST)
    public void login(LoginEvent event) {
        if (!owner.equals("open")) event.setResult(ResultedEvent.ComponentResult.denied(PAUSED));
    }
    @Subscribe(order = PostOrder.LAST)
    public void preventReturn(ServerPreConnectEvent event) {
        if (!owner.equals("open") && event.getResult().isAllowed()
                && !event.getResult().getServer().map(s -> refuge.equals(s.getServerInfo().getName())).orElse(false)) {
            event.setResult(ServerPreConnectEvent.ServerResult.denied());
        }
    }
    @Subscribe
    public synchronized void connected(ServerConnectedEvent event) {
        if (owner.equals("open")) {
            joined.incrementAndGet();
            entries.computeIfAbsent(event.getServer().getServerInfo().getName(), key -> new AtomicLong()).incrementAndGet();
        }
    }
    @Override public boolean hasPermission(Invocation invocation) {
        return invocation.source() == proxy.getConsoleCommandSource();
    }
    @Override public synchronized void execute(Invocation invocation) {
        String[] args = invocation.arguments();
        if (!hasPermission(invocation) || (args.length != 2 && args.length != 3) || !args[1].matches("[a-f0-9]{64}")) return;
        try {
            if (args.length == 3) {
                if (!args[2].matches("[a-z0-9_-]{1,64}")) return;
                var safe = proxy.getServer(args[2]).orElseThrow();
                if (args[0].equals("hold") && owner.equals("open")) {
                    save("owner", args[1] + ":" + args[2]);
                    refuge = args[2];
                    owner = args[1];
                } else if (args[0].equals("move") && owner.equals(args[1]) && refuge.equals(args[2])) {
                    for (var player : proxy.getAllPlayers()) {
                        if (player.getCurrentServer().map(s -> !s.getServer().equals(safe)).orElse(false)) {
                            player.createConnectionRequest(safe).fireAndForget();
                        }
                    }
                }
            } else if (args[0].equals("close") && owner.equals("open") && proxy.getAllServers().size()==1) {
                save("owner", args[1]);
                owner = args[1];
            } else if (args[0].equals("open") && owner.equals(args[1])) {
                save("owner", "open");
                joined.set(0);
                entries.clear();
                refuge = "";
                owner = "open";
            } else if (args[0].equals("notice") && owner.equals(args[1])) {
                proxy.getAllPlayers().forEach(p -> p.sendMessage(Component.text("Maintenance scheduled. Please log out safely.")));
            }
            report();
        } catch (Exception failure) {
            throw new IllegalStateException("Could not persist maintenance state");
        }
    }
    private synchronized void report() {
        try {
            var routes = proxy.getAllServers();
            var rows = new TreeMap<String, Object>();
            for (var route : routes) {
                String name = route.getServerInfo().getName();
                if (!name.matches("[a-z0-9_-]{1,64}")) return;
                var address = route.getServerInfo().getAddress();
                rows.put(name, java.util.Map.of("port",address.getPort(),"online",route.getPlayersConnected().size(),
                        "joined",entries.getOrDefault(name,new AtomicLong()).get(),"host",address.getHostString()));
            }
            int port = routes.size() == 1 ? routes.iterator().next().getServerInfo().getAddress().getPort() : 0;
            var report = new TreeMap<String,Object>();
            report.put("pid",ProcessHandle.current().pid());
            report.put("owner",owner);
            report.put("port",port);
            report.put("online",proxy.getPlayerCount());
            report.put("time",System.currentTimeMillis());
            report.put("denied",denied.get());
            report.put("joined",joined.get());
            report.put("routes",rows);
            report.put("refuge",refuge);
            save("status.json",new com.google.gson.Gson().toJson(report));
        } catch (Exception ignored) {
            // The controller rejects missing or stale reports.
        }
    }
}
