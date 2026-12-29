package metrics

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// ProbeSnapshot 是从 ServerProbe `/metrics` 解析出的服务器运维指标子集。
//
// ServerProbe（第三方监控探针，作 git 子模块引入）以 Prometheus exposition 文本在
// `/metrics` 暴露 TPS/MSPT/JVM/线程/世界等指标；Worker 周期抓取本机端点并解析为本快照，
// 取代此前基于 RCON `list`/`tps` 文本解析的粗指标。
type ProbeSnapshot struct {
	sampledAt       time.Time            // 原始采样时刻，重读快照时保持不变。
	TPS             float64              // serverprobe_tps{window="1m"}
	MSPTAvgMillis   float64              // serverprobe_mspt_seconds{quantile="avg"} 转毫秒
	PlayersOnline   int32                // serverprobe_players_online（代理端回退 proxy_players_online）
	HeapUsedBytes   int64                // serverprobe_heap_used_bytes
	HeapMaxBytes    int64                // serverprobe_heap_max_bytes
	Threads         int32                // serverprobe_threads
	ProcessCPUCores *float64             // 采样窗口内占用的逻辑核数，nil 为缺测，0 为真实空闲
	SystemCPULoad   float64              // serverprobe_system_cpu_load（0~1，<0 表示不可用）
	UptimeSeconds   float64              // serverprobe_uptime_seconds
	Worlds          map[string]WorldStat // 按世界名聚合的世界负载
	observedRegionData

	// GC：cumulative counter，跨收集器（gc 标签）求和。不直接当曲线用，CP 侧据相邻差推导速率。
	GCCountTotal int64   // Σ serverprobe_gc_count_total{gc=...}
	GCTimeMillis float64 // Σ serverprobe_gc_time_seconds_total{gc=...} × 1000（秒→毫秒）

	// Bridge 桥自身的中转指标（本通道）；nil = 探针没上报（老探针）。
	//
	// 不能把 nil 当 0：“没丢”与“不知道有没丢”在运维上完全相反。
	Bridge *BridgeSnapshot
}

// BridgeSnapshot 是插件桥（ServerProbe ↔ JM）自身的运行状态。
//
// 与 ProbeSnapshot 其它字段的区别：那些描述「服务器在干什么」，这个描述
// 「中转通道承不承得住」。通道堵了业务可能一切正常、但事件发不出去，
// 所以必须独立观测，不能混进 TPS/堆里。
//
// 计数全为**累计值**：探针上报间隔可变，在探针侧算速率会把间隔变化
// 误读成流量变化；差分交给 CP（心跳节奏固定）。
type BridgeSnapshot struct {
	ReliableQueue          int32 // 可靠事件队列深度（帧）
	BestEffortQueue        int32 // 可丢事件队列深度（帧）
	ReliableRejectedTotal  int64 // 可靠事件因队列满被拒累计
	BestEffortDroppedTotal int64 // 可丢事件被丢累计
	ReceiptRejectedTotal   int64 // 命令回执被拒累计（回执被拒 → JM 误判业务失败）
	SpillDroppedTotal      int64 // 已受理但被落盘缓冲挤掉累计（仅 spill 开启时非零）
	WriteFailuresTotal     int64 // 写出失败累计
	WriteTimeoutsTotal     int64 // 写超时累计
}

// WorldStat 单个世界的负载（serverprobe_world_*{world="..."}）。
type WorldStat struct {
	LoadedChunks int64
	Entities     int64
	TileEntities int64
}

// promSample 一条 Prometheus 样本：指标名 + label 映射 + 数值。
type promSample struct {
	name   string
	labels map[string]string
	value  float64
}

// ScrapeServerProbe 抓取实例本机的 ServerProbe `/metrics` 并解析为指标快照。
// host 固定 localhost（探针与实例同机，与 RCON 一致）；token 非空时带 `Authorization: Bearer`。
// 抓取失败（端点未开/未装探针/鉴权失败）返回 error，调用方据此优雅降级。
func ScrapeServerProbe(host string, port int, token string) (*ProbeSnapshot, error) {
	url := fmt.Sprintf("http://%s:%d/metrics", host, port)
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	// HTTP 客户端超时取共享契约值（internal/platform/directprobe）：它同时被心跳采集预算
	// 计入「单实例同源串行最坏」，两处必须是同一个数（复审 NEW-ISSUE A）。
	client := &http.Client{Timeout: probeScrapeTimeoutCap}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("ServerProbe /metrics 抓取失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ServerProbe /metrics 返回状态 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	return parseServerProbeMetrics(string(body)), nil
}

// parseServerProbeMetrics 解析 Prometheus 文本，提取关心的 serverprobe_* 指标。
// 纯函数、无 IO，便于对真实 /metrics 样本穷举测试。
func parseServerProbeMetrics(text string) *ProbeSnapshot {
	snap := &ProbeSnapshot{PlayersOnline: -1, TPS: -1, MSPTAvgMillis: -1, Worlds: map[string]WorldStat{}}
	// gcTimeVariant 记录 GC 耗时首个命中的指标命名变体（见下方 S2 说明）。
	gcTimeVariant := ""
	var observed observedProm
	sc := bufio.NewScanner(strings.NewReader(text))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue // 跳过空行与 # HELP/# TYPE 注释
		}
		// 在拆分标签前限制单行长度，避免异常标签占用整份快照的预算。
		if strings.HasPrefix(line, observedPrefix) && len(line) > 4096 {
			observed.data.truncated = true
			continue
		}
		s, ok := parsePromLine(line)
		if !ok || !strings.HasPrefix(s.name, "serverprobe_") {
			continue
		}
		observed.add(s)
		switch s.name {
		case "serverprobe_tps":
			// 取 1 分钟窗口为代表 TPS；无 window 标签时也接受。
			if w := s.labels["window"]; w == "1m" || w == "" {
				snap.TPS = s.value
			}
		case "serverprobe_mspt_seconds":
			if s.labels["quantile"] == "avg" {
				snap.MSPTAvgMillis = s.value * 1000
			}
		case "serverprobe_players_online":
			if validPlayerCount(s.value) {
				snap.PlayersOnline = int32(s.value)
			}
		case "serverprobe_proxy_players_online":
			// 代理端无 players_online，用代理总在线回退。
			if snap.PlayersOnline < 0 && validPlayerCount(s.value) {
				snap.PlayersOnline = int32(s.value)
			}
		case "serverprobe_heap_used_bytes":
			snap.HeapUsedBytes = int64(s.value)
		case "serverprobe_heap_max_bytes":
			snap.HeapMaxBytes = int64(s.value)
		case "serverprobe_threads":
			snap.Threads = int32(s.value)
		case "serverprobe_process_cpu_cores":
			snap.ProcessCPUCores = &s.value
		case "serverprobe_snapshot_timestamp_seconds":
			// 显式上报的非法时间不能降级为“刚刚采集”。
			snap.sampledAt = time.UnixMilli(int64(s.value * 1000))
		case "serverprobe_system_cpu_load":
			snap.SystemCPULoad = s.value
		case "serverprobe_uptime_seconds":
			snap.UptimeSeconds = s.value
		case "serverprobe_gc_count_total":
			// GC 事件计数（counter），按 gc 收集器标签累加求和。
			snap.GCCountTotal += int64(s.value)
		case "serverprobe_gc_time_seconds_total":
			// GC 耗时（counter，秒），按 gc 收集器标签累加并转毫秒。
			if gcTimeVariant == "" || gcTimeVariant == s.name {
				snap.GCTimeMillis += s.value * 1000
				gcTimeVariant = s.name
			}
		case "serverprobe_gc_time_millis_total", "serverprobe_gc_time_ms_total":
			// 探针以毫秒暴露耗时的变体命名，直接累加。
			// S2：耗时命名有多个变体，同一份 exposition 只会暴露其中一种。
			// 记录首个命中的变体，同变体的多收集器行继续累加，异变体行一律忽略——
			// 避免「未来多命名并存」时把同一份耗时重复累加、成倍放大 GC 占用。
			if gcTimeVariant == "" || gcTimeVariant == s.name {
				snap.GCTimeMillis += s.value
				gcTimeVariant = s.name
			}
		case "serverprobe_world_loaded_chunks":
			w := snap.Worlds[s.labels["world"]]
			w.LoadedChunks = int64(s.value)
			snap.Worlds[s.labels["world"]] = w
		case "serverprobe_world_entities":
			w := snap.Worlds[s.labels["world"]]
			w.Entities = int64(s.value)
			snap.Worlds[s.labels["world"]] = w
		case "serverprobe_world_tile_entities":
			w := snap.Worlds[s.labels["world"]]
			w.TileEntities = int64(s.value)
			snap.Worlds[s.labels["world"]] = w
		}
	}
	snap.observedRegionData = observed.result()
	if !snap.sampledAt.IsZero() {
		snap.observedRegionData.collectedAtMs = snap.sampledAt.UnixMilli()
	}
	return snap
}

func validPlayerCount(value float64) bool {
	return value >= 0 && value <= math.MaxInt32 && value == math.Trunc(value)
}

// parsePromLine 解析一行 Prometheus exposition：`name{k="v",...} value` 或 `name value`。
func parsePromLine(line string) (promSample, bool) {
	s := promSample{labels: map[string]string{}}
	if brace := strings.IndexByte(line, '{'); brace >= 0 {
		end := strings.LastIndexByte(line, '}')
		if end <= brace {
			return s, false
		}
		s.name = line[:brace]
		if !parseLabels(line[brace+1:end], s.labels) {
			return s, false
		}
		v, err := strconv.ParseFloat(firstField(strings.TrimSpace(line[end+1:])), 64)
		if err != nil {
			return s, false
		}
		s.value = v
		return s, true
	}
	i := strings.IndexByte(line, ' ')
	if i < 0 {
		return s, false
	}
	s.name = line[:i]
	v, err := strconv.ParseFloat(firstField(strings.TrimSpace(line[i+1:])), 64)
	if err != nil {
		return s, false
	}
	s.value = v
	return s, true
}

// firstField 返回首个以空白分隔的字段（忽略可选的时间戳列）。
func firstField(s string) string {
	if i := strings.IndexAny(s, " \t"); i >= 0 {
		return s[:i]
	}
	return s
}

// 标签允许转义的双引号和逗号；重名标签会造成世界或区域身份歧义，整行弃用。
func parseLabels(s string, out map[string]string) bool {
	for s = strings.TrimSpace(s); s != ""; {
		key, rest, ok := strings.Cut(s, "=")
		key, rest = strings.TrimSpace(key), strings.TrimSpace(rest)
		if !ok || key == "" || !strings.HasPrefix(rest, `"`) {
			return false
		}
		if _, duplicate := out[key]; duplicate {
			return false
		}
		quoted, err := strconv.QuotedPrefix(rest)
		if err != nil {
			return false
		}
		// 仅扫描坐标标签的语法边界；无需解码或保存坐标值。
		if key != "chunk_x" && key != "chunk_z" {
			value, err := strconv.Unquote(quoted)
			if err != nil {
				return false
			}
			out[key] = value
		}
		s = strings.TrimSpace(rest[len(quoted):])
		if s != "" {
			if s[0] != ',' {
				return false
			}
			s = strings.TrimSpace(s[1:])
		}
	}
	return true
}
