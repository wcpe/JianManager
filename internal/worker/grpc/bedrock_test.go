package grpc

import (
	"encoding/binary"
	"github.com/stretchr/testify/require"
	"github.com/wcpe/JianManager/proto/workerpb"
	"os"
	"path/filepath"
	"testing"
)

func TestBedrockRequiresFreshPong(t *testing.T) {
	nonce := []byte("12345678")
	raw := make([]byte, 35)
	raw[0] = 28
	copy(raw[1:], nonce)
	copy(raw[17:], offlineMagic)
	raw = append(raw, []byte("MCPE;Test;827;1.21.3;2;8;")...)
	binary.BigEndian.PutUint16(raw[33:], uint16(len(raw)-35))
	v := parsePong(raw, nonce)
	require.True(t, v.PlayersAvailable)
	require.EqualValues(t, 2, v.OnlinePlayers)
	require.False(t, parsePong(raw, []byte("87654321")).PlayersAvailable)
	for k := 0; k < len(raw); k++ {
		require.False(t, parsePong(raw[:k], nonce).PlayersAvailable)
	}
	raw[18] ^= 1
	require.False(t, parsePong(raw, nonce).PlayersAvailable)
}
func TestNeoForgeSharesVendorDependencies(t *testing.T) {
	dir := t.TempDir()
	lib := filepath.Join(dir, "libraries", "net")
	require.NoError(t, os.MkdirAll(filepath.Join(lib, "minecraftforge", "srgutils"), 0700))
	f := filepath.Join(lib, "neoforged", "neoforge", "20.2.93")
	require.NoError(t, os.MkdirAll(f, 0700))
	for _, n := range []string{"unix_args.txt", "win_args.txt"} {
		require.NoError(t, os.WriteFile(filepath.Join(f, n), []byte("-p libraries/bootstrap.jar\n--launchTarget forgeserver"), 0600))
	}
	var r workerpb.InspectServerDirResponse
	detectImportPlatform(dir, &r)
	require.Equal(t, "neoforge", r.DetectedPlatform)
	require.False(t, r.Ambiguous)
	require.Len(t, r.Jars, 1)
	require.NoError(t, os.MkdirAll(filepath.Join(lib, "minecraftforge", "forge"), 0700))
	var both workerpb.InspectServerDirResponse
	detectImportPlatform(dir, &both)
	require.True(t, both.Ambiguous)
}
func TestNetherInfoNeverAssumesZero(t *testing.T) {
	for _, data := range []string{"", "{}", `{"version":"1.2","maxPlayers":10}`, `{"version":"1.2","maxPlayers":1,"players":2}`} {
		require.False(t, netherInfo([]byte(data)).PlayersAvailable)
	}
	require.True(t, netherInfo([]byte(`{"version":"1.26","maxPlayers":10,"players":0}`)).PlayersAvailable)
}
