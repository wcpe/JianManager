package top.wcpe.mc.jm.updater.core;

import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertTrue;

/** 客户端机器码：格式、稳定（持久化复用 + 容错）、不可逆、never-throw。 */
class MachineIdTest {

    // 确定性输入，不读取开发机的网卡、主机名、用户目录或 DNS。
    private static String fixtureId() {
        return MachineId.compute("test", "cpu", "a", 4, 8192L, "host", "adapter");
    }

    private static String unexpectedProbe() {
        throw new AssertionError("已持久化有效值时不应重新采集特征");
    }

    @Test
    void computeIsHex64AndStable() {
        String first = fixtureId();
        assertEquals(64, first.length());
        assertEquals(first, fixtureId());
        assertNotEquals(first, MachineId.compute("test", "cpu", "a", 4, 8192L, "other", "adapter"));
    }

    @Test
    void getPersistsAndReuses(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("machine-id");
        String id1 = MachineId.get(file, MachineIdTest::fixtureId);
        assertEquals(fixtureId(), id1);
        assertTrue(Files.isRegularFile(file), "应持久化机器码");
        // 第二次（模拟下次启动）应读持久值，与首次一致。
        String id2 = MachineId.get(file, MachineIdTest::unexpectedProbe);
        assertEquals(id1, id2, "持久化后应稳定复用");
    }

    @Test
    void reusesPersistedEvenIfHardwareChanged(@TempDir Path tmp) throws Exception {
        // 持久化一个已知机器码（模拟历史身份）→ 即使本机特征不同也应原样返回（部分变化容错）。
        Path file = tmp.resolve("machine-id");
        String known = new String(new char[64]).replace('\0', 'a'); // Java 8（无 String.repeat）
        Files.createDirectories(file.getParent());
        Files.write(file, known.getBytes(StandardCharsets.UTF_8));
        assertEquals(known, MachineId.get(file, MachineIdTest::unexpectedProbe), "已持久化身份应稳定复用，硬件变化不改之");
    }

    @Test
    void ignoresCorruptPersistedAndRecomputes(@TempDir Path tmp) throws Exception {
        Path file = tmp.resolve("machine-id");
        Files.write(file, "not-a-valid-hash".getBytes(StandardCharsets.UTF_8));
        String id = MachineId.get(file, MachineIdTest::fixtureId);
        assertEquals(fixtureId(), id);
        assertEquals(id, MachineId.get(file, MachineIdTest::unexpectedProbe));
    }

    @Test
    void encodesOnlyTheV1Digest() {
        // 用户名即使是合法十六进制字符，也只按协议编码核对完整结果。
        String seed = "jm-machine|v1|os=test|arch=cpu|user=a|cpu=4|mem=8192|host=host|mac=adapter";
        assertEquals(Hashes.sha256(seed.getBytes(StandardCharsets.UTF_8)), fixtureId());
    }

    @Test
    void neverThrowsWhenPersistUnwritable(@TempDir Path tmp) throws Exception {
        // 父路径是一个文件 → createDirectories 失败 → 持久化失败，但 get 仍应返回合法机器码。
        Path blocker = tmp.resolve("blocker");
        Files.write(blocker, new byte[] { 1 });
        Path unwritable = blocker.resolve("machine-id");
        String id = MachineId.get(unwritable, MachineIdTest::fixtureId);
        assertEquals(fixtureId(), id, "持久化不可写时仍应返回合法机器码（best-effort 不抛）");
    }
}
