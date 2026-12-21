package main

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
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
		!ca.PermittedDNSDomainsCritical || len(ca.PermittedIPRanges) != 1 || ca.PermittedIPRanges[0].String() != ip+"/32" {
		t.Fatal("issuer is not restricted to the configured IP")
	}
	pair, leaf := config.Certificates[0], config.Certificates[0].Leaf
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
