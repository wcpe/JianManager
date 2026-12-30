package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func localPanelFixture(t *testing.T) TLSInstallOptions {
	t.Helper()
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	fixture.Close()
	pair := fixture.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	dir := t.TempDir()
	options := TLSInstallOptions{Enabled: true, CertFile: filepath.Join(dir, "cp.crt"), KeyFile: filepath.Join(dir, "cp.key")}
	require.NoError(t, os.WriteFile(options.CertFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}), 0600))
	require.NoError(t, os.WriteFile(options.KeyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
	return options
}

func TestInstallPeerTLS(t *testing.T) {
	for _, bind := range []string{"127.0.0.2", "127.0.0.1"} {
		t.Run("localhost-to-"+bind, func(t *testing.T) {
			req := installTestRequest(t)
			req.Mode = InstallCP
			pair := localPanelFixture(t)
			req.Options = InstallOptions{GRPCBind: bind, TLS: pair}
			_, err := InstallFromSource(req)
			require.NoError(t, err)
			req.Mode = InstallWorker
			req.Options = InstallOptions{TLS: TLSInstallOptions{
				ControlPlane: "localhost:9100", ServerName: "example.com", CAFile: pair.CertFile,
			}}
			_, err = InstallFromSource(req)
			if bind == "127.0.0.2" {
				require.ErrorContains(t, err, "监听")
				require.NoDirExists(t, filepath.Join(req.Destination, "workers", req.WorkerName))
				host, err := localPanelHost("127.0.0.2:9100", bind, 9100)
				require.NoError(t, err)
				require.Equal(t, bind, host)
				return
			}
			require.NoError(t, err)
			m, err := loadJmctlManifest(req.Destination)
			require.NoError(t, err)
			var cfg installWorkerConfig
			require.NoError(t, readInstallConfig(req.Destination, m.Components[2], &cfg))
			require.Equal(t, "localhost:9100", cfg.ControlPlane)
			checkWorkerTLSHandshake(t, pair, cfg)
		})
	}
	for _, addr := range []string{"127.0.0.1:9100", "[::1]:9100"} {
		t.Run(addr, func(t *testing.T) {
			req := installTestRequest(t)
			req.Mode = InstallCP
			req.Options.TLS = localPanelFixture(t)
			ca := req.Options.TLS.CertFile
			_, err := InstallFromSource(req)
			require.NoError(t, err)
			req.Mode = InstallWorker
			req.Options.TLS = TLSInstallOptions{ControlPlane: addr}
			_, err = InstallFromSource(req)
			require.ErrorContains(t, err, "CA")
			require.NoDirExists(t, filepath.Join(req.Destination, "workers", req.WorkerName))
			req.Options.TLS.CAFile = ca
			_, err = InstallFromSource(req)
			require.NoError(t, err)
			m, err := loadJmctlManifest(req.Destination)
			require.NoError(t, err)
			require.Equal(t, "tls", m.Components[2].TLSMode)
			require.Equal(t, addr, m.Components[2].ControlPlaneAddress)
		})
	}
	t.Run("mismatched-bind", func(t *testing.T) {
		req := installTestRequest(t)
		req.Mode = InstallCP
		req.Options.GRPCBind = "::1"
		_, err := InstallFromSource(req)
		require.NoError(t, err)
		req.Mode = InstallWorker
		req.Options = InstallOptions{TLS: TLSInstallOptions{ControlPlane: "127.0.0.1:9100"}}
		_, err = InstallFromSource(req)
		require.ErrorContains(t, err, "监听")
		require.NoDirExists(t, filepath.Join(req.Destination, "workers", req.WorkerName))
	})
	t.Run("mismatched-name", func(t *testing.T) {
		req := installTestRequest(t)
		req.Options.TLS = localPanelFixture(t)
		req.Options.TLS.ServerName = "wrong.example.test"
		_, err := InstallFromSource(req)
		require.ErrorContains(t, err, "服务名")
		require.NoFileExists(t, jmctlManifestPath(req.Destination))
	})
	t.Run("unrelated-ca", func(t *testing.T) {
		req := installTestRequest(t)
		req.Options.TLS = localPanelFixture(t)
		public, private, err := ed25519.GenerateKey(rand.Reader)
		require.NoError(t, err)
		cert := &x509.Certificate{
			SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true,
			NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		}
		der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
		require.NoError(t, err)
		req.Options.TLS.CAFile = filepath.Join(t.TempDir(), "another.crt")
		require.NoError(t, os.WriteFile(req.Options.TLS.CAFile,
			pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
		_, err = InstallFromSource(req)
		require.ErrorContains(t, err, "CA 校验")
		require.NoFileExists(t, jmctlManifestPath(req.Destination))
	})
	t.Run("existing-plaintext", func(t *testing.T) {
		req := installTestRequest(t)
		req.Mode = InstallCP
		_, err := InstallFromSource(req)
		require.NoError(t, err)
		req.Mode = InstallWorker
		req.Options.TLS = TLSInstallOptions{ControlPlane: "localhost:9100", Enabled: true}
		_, err = InstallFromSource(req)
		require.ErrorContains(t, err, "TLS")
		require.NoDirExists(t, filepath.Join(req.Destination, "workers", req.WorkerName))
		req.Options.TLS.ControlPlane = "panel.example.test:9100"
		_, err = InstallFromSource(req)
		require.NoError(t, err)
	})
	t.Run("explicit-bind", func(t *testing.T) {
		req := installTestRequest(t)
		req.Mode = InstallCP
		req.Options.GRPCBind = "192.0.2.15"
		req.Options.TLS = localPanelFixture(t)
		_, err := InstallFromSource(req)
		require.NoError(t, err)
		req.Mode = InstallWorker
		req.Options = InstallOptions{TLS: TLSInstallOptions{ControlPlane: "192.0.2.15:9100", ServerName: "wrong.example.test"}}
		_, err = InstallFromSource(req)
		require.ErrorContains(t, err, "服务名")
	})
}
