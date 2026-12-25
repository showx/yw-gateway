package main

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"golang.org/x/crypto/ocsp"
)

func TestUsageTLSIdentity(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ip := net.IPv4(10, 2, 3, 4).String()
	config, public, err := usageTLSConfig(dir, ip, now)
	if err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil || len(files) != 1 || files[0].Name() != usageTLSFile {
		t.Fatal("expected a single server identity file")
	}
	info, err := files[0].Info()
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("unsafe TLS file permissions")
	}
	block, tail := pem.Decode(public)
	if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) != 0 || len(tail) != 0 || !bytes.Equal(public, pem.EncodeToMemory(block)) {
		t.Fatal("client CA download must contain just one certificate")
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !ca.IsCA || !ca.MaxPathLenZero || ca.CheckSignatureFrom(ca) != nil ||
		!ca.PermittedDNSDomainsCritical || len(ca.PermittedIPRanges) != 1 || ca.PermittedIPRanges[0].String() != ip+"/32" ||
		len(ca.ExcludedDNSDomains) != 1 || ca.ExcludedDNSDomains[0] != "" {
		t.Fatal("issuer is not restricted to the configured IP")
	}
	pair, leaf := config.Certificates[0], config.Certificates[0].Leaf
	criticalSAN := false
	for _, ext := range leaf.Extensions {
		if ext.Id.Equal([]int{2, 5, 29, 17}) {
			criticalSAN = ext.Critical
		}
	}
	if len(leaf.Subject.Names) != 0 || !criticalSAN || len(leaf.IPAddresses) != 1 || leaf.IPAddresses[0].String() != ip {
		t.Fatal("Windows requires an IP-only identity with no CN under the DNS-excluding issuer")
	}
	if config.MinVersion != tls.VersionTLS12 || len(pair.Certificate) != 1 || leaf == nil || leaf.IsCA ||
		leaf.CheckSignatureFrom(ca) != nil || bytes.Equal(leaf.RawSubjectPublicKeyInfo, ca.RawSubjectPublicKeyInfo) {
		t.Fatal("expected a separate server key signed by the published issuer")
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: net.IPv4(10, 2, 3, 5).String()}); err == nil {
		t.Fatal("server certificate accepted for another gateway IP")
	}
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}); err == nil {
		t.Fatal("server certificate accepted for client authentication")
	}
	reloaded, again, err := usageTLSConfig(dir, ip, now.Add(time.Hour))
	if err != nil || !bytes.Equal(again, public) || !bytes.Equal(reloaded.Certificates[0].Leaf.Raw, leaf.Raw) {
		t.Fatal("server identity changed after restart")
	}

	// Use only the public CA and in-memory connections. No trust store writes.
	for _, version := range []uint16{tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13} {
		left, right := net.Pipe()
		left.SetDeadline(time.Now().Add(3 * time.Second))
		right.SetDeadline(time.Now().Add(3 * time.Second))
		done := make(chan error, 1)
		go func() { done <- tls.Server(left, reloaded).Handshake() }()
		client := tls.Client(right, &tls.Config{RootCAs: roots, ServerName: ip, MinVersion: version, MaxVersion: version})
		clientErr := client.Handshake()
		serverErr := <-done
		left.Close()
		right.Close()
		valid := version >= tls.VersionTLS12
		if (clientErr == nil) != valid || (serverErr == nil) != valid {
			t.Fatalf("TLS version %d: client=%v server=%v", version, clientErr, serverErr)
		}
		if valid {
			status, err := ocsp.ParseResponseForCert(client.ConnectionState().OCSPResponse, leaf, ca)
			if err != nil || status.Status != ocsp.Good || status.Certificate == nil || status.Certificate.IsCA ||
				len(status.Certificate.ExtKeyUsage) != 1 || status.Certificate.ExtKeyUsage[0] != x509.ExtKeyUsageOCSPSigning ||
				status.ThisUpdate.After(time.Now()) || !status.NextUpdate.After(time.Now()) || status.NextUpdate.After(leaf.NotAfter) {
				t.Fatalf("invalid delegated OCSP staple for TLS %d: %v", version, err)
			}
		}
	}
}

func TestUsageStatusRefreshAndWithdrawal(t *testing.T) {
	dir, ip, now := t.TempDir(), testPrivateIP(1), time.Now()
	// A running process must refresh its staple without rotating the CA.
	cfg, ca, err := usageTLSConfig(dir, ip, now.Add(-8*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	first, err := cfg.GetConfigForClient(nil)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(ca)
	root, _ := x509.ParseCertificate(block.Bytes)
	pair := first.Certificates[0]
	status, err := ocsp.ParseResponseForCert(pair.OCSPStaple, pair.Leaf, root)
	if err != nil || !status.NextUpdate.After(now) || status.NextUpdate.After(now.Add(7*time.Hour)) {
		t.Fatal("stale or excessively long-lived status")
	}
	if again, err := cfg.GetConfigForClient(nil); err != nil || again != first {
		t.Fatal("did not reuse fresh signed status")
	}
	if err := os.WriteFile(filepath.Join(dir, "usage-tls.revoked"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := cfg.GetConfigForClient(nil); err == nil || got != nil {
		t.Fatal("withdrawal must take precedence over cached status")
	}
	if _, _, err := usageTLSConfig(dir, ip, now); err == nil {
		t.Fatal("withdrew certificate but restarted service")
	}
}

func TestUsageLegacyIdentityRemainsReadable(t *testing.T) {
	dir, ip, now := t.TempDir(), testPrivateIP(2), time.Now()
	addr := net.ParseIP(ip).To4()
	issuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{
		Subject: pkix.Name{CommonName: "YW Gateway Usage CA " + ip}, NotBefore: now.Add(-time.Minute), NotAfter: now.Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true, KeyUsage: x509.KeyUsageCertSign,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, PermittedDNSDomainsCritical: true,
		PermittedIPRanges: []*net.IPNet{{IP: addr, Mask: net.CIDRMask(32, 32)}}, ExcludedDNSDomains: []string{""},
	}
	leaf := &x509.Certificate{
		Subject: pkix.Name{CommonName: "YW Gateway Usage"}, IPAddresses: []net.IP{addr}, NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: ca.ExtKeyUsage, BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &issuer.PublicKey, issuer)
	if err != nil {
		t.Fatal(err)
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, issuer)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	public := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	old := bytes.Join([][]byte{pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), public}, nil)
	path := filepath.Join(dir, usageTLSFile)
	if err := os.WriteFile(path, old, 0600); err != nil {
		t.Fatal(err)
	}
	cfg, got, err := usageTLSConfig(dir, ip, now)
	if err != nil || !bytes.Equal(public, got) || !bytes.Equal(leafDER, cfg.Certificates[0].Leaf.Raw) {
		t.Fatalf("legacy identity lost: %v", err)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(old, after) {
		t.Fatal("unexpected legacy rotation")
	}
}

func TestUsageTLSNoSilentRotation(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	ip := net.IPv4(10, 2, 3, 4).String()
	path := filepath.Join(dir, usageTLSFile)
	for _, bad := range []string{"", "localhost", "127.0.0.1", "192.0.2.1", "::1"} {
		if _, _, err := usageTLSConfig(dir, bad, now); err == nil {
			t.Fatal("invalid LAN address accepted")
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("invalid address caused certificate creation")
	}
	cfg, _, err := usageTLSConfig(dir, ip, now)
	if err != nil {
		t.Fatal(err)
	}
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	reject := func(host string, when time.Time) {
		t.Helper()
		before := read()
		server, public, err := usageTLSConfig(dir, host, when)
		if err == nil || server != nil || public != nil || !bytes.Equal(before, read()) {
			t.Fatal("invalid certificate accepted or replaced")
		}
	}
	reject(net.IPv4(10, 2, 3, 5).String(), now)
	reject(ip, cfg.Certificates[0].Leaf.NotAfter)
	reject(ip, now.Add(-time.Hour))
	data := read()
	other, err := newUsageBundle(net.ParseIP(ip).To4(), now)
	if err != nil {
		t.Fatal(err)
	}
	_, afterLeaf := pem.Decode(data)
	_, afterOtherLeaf := pem.Decode(other)
	mismatch := append(bytes.Clone(data[:len(data)-len(afterLeaf)]), afterOtherLeaf...)
	for _, bad := range [][]byte{nil, data[:len(data)/2], append(bytes.Clone(data), 'x'), mismatch} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		reject(ip, now)
	}
}
