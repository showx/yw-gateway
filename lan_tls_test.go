package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

const testLANIP = "192.0.2.6"

// Use synthetic LAN hosts for tests that require net.IP.IsPrivate().
func testPrivateIP(host byte) string {
	return net.IPv4(10, 0, 0, host).String()
}

func testLANPair(t *testing.T, dir string, modify func(*x509.Certificate)) *x509.CertPool {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	c := &x509.Certificate{
		SerialNumber: big.NewInt(10),
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		IPAddresses:  []net.IP{net.ParseIP(testLANIP)},
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if modify != nil {
		modify(c)
	}
	der, err := x509.CreateCertificate(rand.Reader, c, c, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(dir, "lan.crt"), certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lan.key"), keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("invalid test cert")
	}
	return roots
}

func TestLANTLSInvalidBeforeBind(t *testing.T) {
	app := &App{cfg: Config{LAN: testLANIP, Port: 27831, LANTLS: true}}
	reject := func(dir string) {
		t.Helper()
		socket, err := app.listenLAN(dir, func(string, string) (net.Listener, error) {
			t.Fatal("invalid TLS configuration must not open a port")
			return nil, errors.New("unexpected bind")
		})
		if socket != nil || err == nil || app.lanBase != "" || app.lanCertExpiry != nil {
			t.Fatal("invalid certificate accepted")
		}
	}
	reject(t.TempDir())
	for _, modify := range []func(*x509.Certificate){
		func(c *x509.Certificate) { c.IPAddresses = nil; c.DNSNames = []string{testLANIP} },
		func(c *x509.Certificate) { c.IPAddresses = []net.IP{net.ParseIP("192.0.2.7")} },
		func(c *x509.Certificate) { c.NotBefore = time.Now().Add(time.Hour) },
		func(c *x509.Certificate) { c.NotAfter = time.Now().Add(-time.Minute) },
		func(c *x509.Certificate) { c.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth} },
	} {
		dir := t.TempDir()
		testLANPair(t, dir, modify)
		reject(dir)
	}
	dir := t.TempDir()
	testLANPair(t, dir, nil)
	oldKey, err := os.ReadFile(filepath.Join(dir, "lan.key"))
	if err != nil {
		t.Fatal(err)
	}
	testLANPair(t, dir, nil)
	if err := os.WriteFile(filepath.Join(dir, "lan.key"), oldKey, 0600); err != nil {
		t.Fatal(err)
	}
	reject(dir)
}

// Use a single in-memory pipe. No network interface or system trust store.
type lanTestSocket struct{ conn net.Conn }

func (s lanTestSocket) Addr() net.Addr            { return &net.TCPAddr{IP: net.ParseIP(testLANIP), Port: 27831} }
func (s lanTestSocket) Accept() (net.Conn, error) { return s.conn, nil }
func (s lanTestSocket) Close() error              { return s.conn.Close() }

func TestLANTLSHandshake(t *testing.T) {
	dir := t.TempDir()
	roots := testLANPair(t, dir, nil)
	for _, version := range []uint16{0, tls.VersionTLS11, tls.VersionTLS12, tls.VersionTLS13} {
		app := &App{cfg: Config{LAN: testLANIP, Port: 27831, LANTLS: version != 0}}
		left, right := net.Pipe()
		socket := lanTestSocket{conn: left}
		listener, err := app.listenLAN(dir, func(network, addr string) (net.Listener, error) {
			if network != "tcp4" || addr != socket.Addr().String() {
				t.Fatal("incorrect bind address")
			}
			return socket, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if version == 0 {
			if listener != socket || app.lanBase != "http://"+testLANIP+":27831/v1" || app.lanCertExpiry != nil {
				t.Fatal("legacy HTTP changed")
			}
			left.Close()
			right.Close()
			continue
		}
		if app.lanBase != "https://"+testLANIP+":27831/v1" || app.lanCertExpiry == nil || time.Until(*app.lanCertExpiry) < 23*time.Hour {
			t.Fatal("wrong HTTPS metadata")
		}
		accepted, err := listener.Accept()
		if err != nil {
			t.Fatal(err)
		}
		server, ok := accepted.(*tls.Conn)
		if !ok {
			t.Fatal("expected TLS listener")
		}
		left.SetDeadline(time.Now().Add(3 * time.Second))
		right.SetDeadline(time.Now().Add(3 * time.Second))
		client := tls.Client(right, &tls.Config{MinVersion: version, MaxVersion: version, ServerName: testLANIP, RootCAs: roots})
		result := make(chan error, 1)
		go func() { result <- server.Handshake() }()
		clientErr := client.Handshake()
		serverErr := <-result
		left.Close()
		right.Close()
		if version == tls.VersionTLS11 {
			if clientErr == nil || serverErr == nil {
				t.Fatal("obsolete TLS allowed")
			}
		} else if clientErr != nil || serverErr != nil {
			t.Fatalf("TLS version %d: client=%v server=%v", version, clientErr, serverErr)
		}
	}
}
