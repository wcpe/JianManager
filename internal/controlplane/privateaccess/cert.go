// Package privateaccess serves an optional HTTPS management listener. It never
// changes host networking or publishes a name to an external DNS provider.
package privateaccess

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

var ErrIdentity = errors.New("private trust store unavailable")

type authority struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func writePrivate(name string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(name), ".pending-")
	if err != nil {
		return ErrIdentity
	}
	defer os.Remove(tmp.Name())
	_, we := tmp.Write(b)
	se := tmp.Sync()
	ce := tmp.Close()
	if we != nil || se != nil || ce != nil || os.Rename(tmp.Name(), name) != nil {
		return ErrIdentity
	}
	return nil
}
func readPrivate(name string) ([]byte, error) {
	i, e := os.Lstat(name)
	if e != nil {
		return nil, e
	}
	if !i.Mode().IsRegular() || runtime.GOOS != "windows" && i.Mode().Perm()&0o077 != 0 || i.Size() > 65536 {
		return nil, ErrIdentity
	}
	return os.ReadFile(name)
}

func serial() (*big.Int, error) {
	return rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
}
func loadAuthority(name string, create bool) (*authority, error) {
	raw, e := readPrivate(name)
	if errors.Is(e, os.ErrNotExist) && create {
		sk, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return nil, ErrIdentity
		}
		sn, err := serial()
		if err != nil {
			return nil, ErrIdentity
		}
		now := time.Now()
		ca := &x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: "JM private management root"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(5, 0, 0), IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign}
		der, err := x509.CreateCertificate(rand.Reader, ca, ca, &sk.PublicKey, sk)
		if err != nil {
			return nil, ErrIdentity
		}
		priv, err := x509.MarshalECPrivateKey(sk)
		if err != nil {
			return nil, ErrIdentity
		}
		raw = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv})...)
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return nil, ErrIdentity
		}
		_, err = f.Write(raw)
		se := f.Sync()
		ce := f.Close()
		if err != nil || se != nil || ce != nil {
			return nil, ErrIdentity
		}
	} else if e != nil {
		return nil, ErrIdentity
	}
	pair, e := tls.X509KeyPair(raw, raw)
	if e != nil || len(pair.Certificate) != 1 {
		return nil, ErrIdentity
	}
	crt, e := x509.ParseCertificate(pair.Certificate[0])
	sk, ok := pair.PrivateKey.(*ecdsa.PrivateKey)
	if e != nil || !ok || !crt.IsCA || crt.CheckSignatureFrom(crt) != nil {
		return nil, ErrIdentity
	}
	return &authority{crt, sk}, nil
}
func fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}
func (a *authority) public() []byte {
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: a.cert.Raw})
}
func (a *authority) issue(host string) (*tls.Certificate, error) {
	sk, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return nil, ErrIdentity
	}
	sn, e := serial()
	if e != nil {
		return nil, ErrIdentity
	}
	now := time.Now()
	end := now.Add(90 * 24 * time.Hour)
	if a.cert.NotAfter.Before(end) {
		end = a.cert.NotAfter
	}
	if end.Before(now.Add(24*time.Hour)) || now.Before(a.cert.NotBefore) {
		return nil, ErrIdentity
	}
	leaf := &x509.Certificate{SerialNumber: sn, DNSNames: []string{host}, Subject: pkix.Name{CommonName: host}, NotBefore: now.Add(-5 * time.Minute), NotAfter: end, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true}
	if ip := net.ParseIP(host); ip != nil {
		leaf.DNSNames = nil
		leaf.IPAddresses = []net.IP{ip}
	}
	der, e := x509.CreateCertificate(rand.Reader, leaf, a.cert, &sk.PublicKey, a.key)
	if e != nil {
		return nil, ErrIdentity
	}
	parsed, e := x509.ParseCertificate(der)
	if e != nil {
		return nil, ErrIdentity
	}
	trust := x509.NewCertPool()
	trust.AddCert(a.cert)
	if _, e = parsed.Verify(x509.VerifyOptions{Roots: trust, DNSName: host}); e != nil {
		return nil, ErrIdentity
	}
	return &tls.Certificate{Certificate: [][]byte{der}, PrivateKey: sk, Leaf: parsed}, nil
}
