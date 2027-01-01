package grpc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"github.com/wcpe/JianManager/proto/workerpb"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func detectBedrock(dir string, r *workerpb.InspectServerDirResponse) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !r.PropsFound || r.ServerPort < 1 || r.ServerPort > 65535 || r.Ambiguous || r.ProxyKind != "" || len(r.Jars) > 0 {
		return
	}
	if _, e := os.Lstat(filepath.Join(dir, "bedrock_server.exe")); !os.IsNotExist(e) {
		return
	}
	file := filepath.Join(dir, "bedrock_server")
	info, e := os.Lstat(file)
	if e != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 || info.Mode()&(os.ModeSetuid|os.ModeSetgid) != 0 || info.Size() > hashFileHardMaxBytes {
		return
	}
	f, e := os.Open(file)
	if e != nil {
		return
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(st, info) {
		return
	}
	var header [20]byte
	if _, e = f.ReadAt(header[:], 0); e != nil || !bytes.Equal(header[:6], []byte{127, 'E', 'L', 'F', 2, 1}) || binary.LittleEndian.Uint16(header[18:]) != 62 {
		return
	}
	h := sha256.New()
	if n, e := io.Copy(h, io.LimitReader(f, hashFileHardMaxBytes+1)); e != nil || n != st.Size() {
		return
	}
	listener, e := net.ListenUDP("udp4", &net.UDPAddr{Port: int(r.ServerPort)})
	if e != nil {
		r.ActiveListener = true
		return
	}
	listener.Close()
	tcp, err := net.ListenTCP("tcp4", &net.TCPAddr{Port: int(r.ServerPort)})
	if err != nil {
		r.ActiveListener = true
		return
	}
	tcp.Close()
	r.RequiresLauncher = false
	r.Jars = []*workerpb.ImportJarCandidate{{Path: "bedrock_server", MainClassHint: "bedrock", Size: st.Size(), LauncherDigest: hex.EncodeToString(h.Sum(nil))}}
}

var offlineMagic = []byte{0, 255, 255, 0, 254, 254, 254, 254, 253, 253, 253, 253, 18, 52, 86, 120}

func bedrockPing(port int) *workerpb.GetInstanceMetricsResponse {
	empty := &workerpb.GetInstanceMetricsResponse{}
	if port < 1 || port > 65535 {
		return empty
	}
	c, e := net.DialUDP("udp4", nil, &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1), Port: port})
	if e != nil {
		return empty
	}
	defer c.Close()
	msg := make([]byte, 33)
	if _, e = rand.Read(msg); e != nil {
		return empty
	}
	msg[0] = 1
	copy(msg[9:], offlineMagic)
	if c.SetDeadline(time.Now().Add(1500*time.Millisecond)) != nil {
		return empty
	}
	if _, e = c.Write(msg); e != nil {
		return empty
	}
	var b [2048]byte
	n, e := c.Read(b[:])
	if e != nil {
		return empty
	}
	return parsePong(b[:n], msg[1:9])
}
func parsePong(b, nonce []byte) *workerpb.GetInstanceMetricsResponse {
	r := &workerpb.GetInstanceMetricsResponse{}
	if len(b) < 35 || b[0] != 28 || !bytes.Equal(b[1:9], nonce) || !bytes.Equal(b[17:33], offlineMagic) || int(binary.BigEndian.Uint16(b[33:35])) != len(b)-35 {
		return r
	}
	fields := strings.Split(string(b[35:]), ";")
	if len(fields) < 6 || fields[0] != "MCPE" || len(fields[3]) == 0 || len(fields[3]) > 24 || strings.Trim(fields[3], "0123456789.") != "" {
		return r
	}
	n, e := strconv.ParseInt(fields[4], 10, 32)
	max, err := strconv.ParseInt(fields[5], 10, 32)
	if e != nil || err != nil || n < 0 || max < 1 || n > max {
		return r
	}
	r.PlayersAvailable = true
	r.OnlinePlayers = int32(n)
	r.MaxPlayersAvailable = true
	r.MaxPlayers = int32(max)
	r.VersionAvailable = true
	r.Version = fields[3]
	return r
}

// NetherNet uses HTTP signaling. A ready TCP port or an empty 2xx alone
// cannot establish that the server is empty. Never follow redirects.
func (s *Server) nativeMetrics(ctx context.Context, id string, port int) *workerpb.GetInstanceMetricsResponse {
	r := &workerpb.GetInstanceMetricsResponse{}
	if !s.manager.NativeGame(id, port) {
		return r
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(port))+"/v1/join", nil)
	if e != nil {
		return r
	}
	req.Header.Set("Accept", "application/json")
	tr := &http.Transport{DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 8192}
	client := &http.Client{Transport: tr, Timeout: 950 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, e := client.Do(req)
	if e != nil {
		return bedrockPing(port)
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return r
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 8193))
	if e != nil || len(b) > 8192 {
		return r
	}
	if len(b) == 0 {
		n, max, ok := s.manager.NativePlayers(ctx, id, port)
		if ok {
			r.PlayersAvailable = true
			r.MaxPlayersAvailable = true
			r.OnlinePlayers = n
			r.MaxPlayers = max
		}
		return r
	}
	return netherInfo(b)
}
func netherInfo(data []byte) *workerpb.GetInstanceMetricsResponse {
	var info struct {
		Version string `json:"version"`
		Online  *int32 `json:"players"`
		Max     int32  `json:"maxPlayers"`
	}
	r := &workerpb.GetInstanceMetricsResponse{}
	if json.Unmarshal(data, &info) != nil || info.Online == nil || *info.Online < 0 || info.Max <= 0 || *info.Online > info.Max || len(info.Version) == 0 || len(info.Version) > 24 || strings.Trim(info.Version, "0123456789.") != "" {
		return r
	}
	r.OnlinePlayers = *info.Online
	r.MaxPlayers = info.Max
	r.Version = info.Version
	r.PlayersAvailable = true
	r.MaxPlayersAvailable = true
	r.VersionAvailable = true
	return r
}
