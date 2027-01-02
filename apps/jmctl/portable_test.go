package main

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGuidedNetworkChoices(t *testing.T) {
	list := []localAddress{
		{"main", netip.MustParsePrefix("192.0.2.11/24")},
		{"lan", netip.MustParsePrefix("192.168.42.9/24")},
		{"vpn", netip.MustParsePrefix("10.42.0.1/24")},
		{"dup", netip.MustParsePrefix("10.42.0.5/24")},
		{"wide", netip.MustParsePrefix("172.20.1.1/8")},
	}
	ui, out, _ := scriptedTUI([]string{"2", "", "9", "1，2,1", "1"})
	ip := ui.chooseAddress(list, "")
	require.Equal(t, "10.42.0.1", ip)
	require.NotContains(t, out.String(), "192.0.2.11")
	require.Equal(t, "10.42.0.0/24,192.168.42.0/24", ui.chooseSources(list, ip))
	require.Equal(t, "192.0.2.11", ui.chooseAddress(list, ip))
	require.Contains(t, out.String(), "非私网目的地址")
	require.Len(t, suggestedSources(list, ip), 2)
	ui, _, _ = scriptedTUI([]string{""})
	require.Equal(t, "127.0.0.1", ui.chooseAddress(list, ""))
	ui, _, _ = scriptedTUI([]string{"10.42.0.1", "10.42.0.7", ""})
	require.Equal(t, ip, ui.chooseAddress(list, ""))
	require.Equal(t, "10.42.0.7/32", ui.chooseSources(list, ip))
	require.Empty(t, ui.chooseAddress(list, ip))
	scopes, e := validatedSources(ip, "10.42.0.7/32")
	require.NoError(t, e)
	require.Equal(t, "10.42.0.7/32,10.42.0.1/32", scopes)
	for _, bad := range []string{"", "::1", "0", "0.0.0.0/0", "192.0.2.11", "10.0.1.3/24", "10.0.0.0/7", "192.168.0.0/12", "172.16.0.0/11", "1,", "5"} {
		_, ok := selectedSources(bad, suggestedSources(list, ip), ip)
		require.False(t, ok, bad)
	}
}
func TestPortableStageRequiresExpectedContents(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "source.pack")
	dst := filepath.Join(d, "copy.pack")
	current, err := os.Executable()
	require.NoError(t, err)
	data := readInstalledFile(t, current)
	require.NoError(t, os.WriteFile(src, data, 0600))
	good := fmt.Sprintf("%x", sha256.Sum256(data))
	require.Error(t, stagePortable(src, dst, strings.Repeat("0", 64)))
	if info, err := os.Stat(dst); err == nil {
		require.Zero(t, info.Mode().Perm()&0111)
	}
	require.NoError(t, stagePortable(src, dst+".ok", good))
	require.Error(t, stagePortable(src, dst+".ok", good))
	require.Equal(t, data, readInstalledFile(t, dst+".ok"))
}
func TestPortableRejectsUnrelatedDirectoryAndNoDiscovery(t *testing.T) {
	d := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(d, "other"), []byte("keep"), 0600))
	ui, _, calls := scriptedTUI(nil)
	ui.embedded = true
	ui.discover = func([]string) jmctlDiscoveryResult { t.Fatal("unexpected discovery"); return jmctlDiscoveryResult{} }
	require.Error(t, ui.portable(d))
	require.Empty(t, *calls)
	require.Equal(t, "keep", string(readInstalledFile(t, filepath.Join(d, "other"))))
}
func TestPortableWizardNoActionOnCancel(t *testing.T) {
	ui, _, calls := scriptedTUI([]string{"0"})
	require.NoError(t, ui.portable(""))
	require.Empty(t, *calls)
}
