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
	"errors"
	"net"
	"os"
	"path/filepath"
	"time"
)

const usageTLSFile = "usage-tls.pem"

// The CA signing key exists only during issuance. Neither persisted key
// can issue another certificate trusted by an employee's client.
func newUsageBundle(ip net.IP, now time.Time) ([]byte, error) {
	issuer, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	server, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	ca := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "YW Gateway Usage CA " + ip.String()},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0),
		IsCA: true, BasicConstraintsValid: true, MaxPathLenZero: true,
		KeyUsage: x509.KeyUsageCertSign, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		PermittedDNSDomainsCritical: true,
		PermittedIPRanges:           []*net.IPNet{{IP: ip, Mask: net.CIDRMask(32, 32)}},
		ExcludedDNSDomains:          []string{""},
	}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, &issuer.PublicKey, issuer)
	if err != nil {
		return nil, err
	}
	ca, err = x509.ParseCertificate(caDER)
	if err != nil {
		return nil, err
	}
	// Windows also checks a leaf CN against DNS name constraints when
	// there is only an IP SAN. Leave the subject empty so Go emits a
	// critical SAN and the CA can continue to exclude every DNS name.
	leaf := &x509.Certificate{
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		BasicConstraintsValid: true, IPAddresses: []net.IP{ip},
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &server.PublicKey, issuer)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(server)
	if err != nil {
		return nil, err
	}
	statusDER, statusKey, err := newUsageResponder(ca, issuer)
	if err != nil {
		return nil, err
	}
	var bundle bytes.Buffer
	for _, block := range []pem.Block{
		{Type: "CERTIFICATE", Bytes: leafDER},
		{Type: "PRIVATE KEY", Bytes: keyDER},
		{Type: "CERTIFICATE", Bytes: statusDER},
		{Type: "PRIVATE KEY", Bytes: statusKey},
		{Type: "CERTIFICATE", Bytes: caDER},
	} {
		if err := pem.Encode(&bundle, &block); err != nil {
			return nil, err
		}
	}
	return bundle.Bytes(), nil
}

func usageTLSConfig(dir, ip string, now time.Time) (*tls.Config, []byte, error) {
	return loadUsageTLSConfig(dir, ip, now, true)
}

func loadUsageTLSConfig(dir, ip string, now time.Time, allowCreate bool) (*tls.Config, []byte, error) {
	addr := net.ParseIP(ip).To4()
	if !addr.IsPrivate() || ip != addr.String() {
		return nil, nil, errors.New("余量服务需要有效的私有 IPv4 地址")
	}
	path := filepath.Join(dir, usageTLSFile)
	info, err := os.Lstat(path)
	fresh := os.IsNotExist(err)
	var bundle []byte
	if fresh {
		if !allowCreate {
			return nil, nil, errors.New("未找到既有 usage-tls.pem，无法复用局域网 HTTPS 证书")
		}
		bundle, err = newUsageBundle(addr, now)
	} else if err == nil && info.Mode().IsRegular() && info.Size() <= 16<<10 {
		bundle, err = os.ReadFile(path)
	} else {
		return nil, nil, errors.New("请检查余量服务证书包的文件类型、大小和访问权限")
	}
	if err != nil {
		return nil, nil, err
	}

	// Accept only canonical blocks, including the original 3-block format.
	// pem.Decode alone skips garbage. Only the verified final CA is public.
	invalid := errors.New("余量服务证书包损坏、已失效或与局域网 IP 不匹配，请检查 usage-tls.pem")
	rest := bundle
	var blocks []*pem.Block
	for _, kind := range []string{"CERTIFICATE", "PRIVATE KEY", "CERTIFICATE", "PRIVATE KEY", "CERTIFICATE"} {
		b, tail := pem.Decode(rest)
		if b == nil || b.Type != kind || len(b.Headers) != 0 || !bytes.Equal(rest[:len(rest)-len(tail)], pem.EncodeToMemory(b)) {
			return nil, nil, invalid
		}
		blocks, rest = append(blocks, b), tail
		if len(blocks) == 3 && len(rest) == 0 {
			break
		}
	}
	if len(rest) != 0 {
		return nil, nil, invalid
	}
	// Keep accepting the original CN-bearing identity. Replacing it here
	// would silently invalidate the CA already distributed to clients.
	leaf, err := x509.ParseCertificate(blocks[0].Bytes)
	if err != nil || leaf.IsCA || leaf.KeyUsage != x509.KeyUsageDigitalSignature ||
		len(leaf.IPAddresses) != 1 || !leaf.IPAddresses[0].Equal(addr) || len(leaf.DNSNames)+len(leaf.URIs)+len(leaf.EmailAddresses) != 0 {
		return nil, nil, invalid
	}
	caBlock := blocks[len(blocks)-1]
	ca, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil || !ca.IsCA || !ca.MaxPathLenZero || ca.KeyUsage != x509.KeyUsageCertSign ||
		!bytes.Equal(ca.RawSubject, ca.RawIssuer) || ca.CheckSignatureFrom(ca) != nil ||
		!ca.PermittedDNSDomainsCritical || len(ca.PermittedIPRanges) != 1 ||
		!ca.PermittedIPRanges[0].IP.Equal(addr) || !bytes.Equal(ca.PermittedIPRanges[0].Mask, net.CIDRMask(32, 32)) ||
		len(ca.ExcludedDNSDomains) != 1 || ca.ExcludedDNSDomains[0] != "" {
		return nil, nil, invalid
	}
	for _, cert := range []*x509.Certificate{leaf, ca} {
		if !now.Before(cert.NotAfter) || len(cert.UnknownExtKeyUsage) != 0 ||
			len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageServerAuth {
			return nil, nil, invalid
		}
	}
	private, err := x509.ParsePKCS8PrivateKey(blocks[1].Bytes)
	key, ok := private.(*ecdsa.PrivateKey)
	if err != nil || !ok || !key.PublicKey.Equal(leaf.PublicKey) || key.PublicKey.Equal(ca.PublicKey) {
		return nil, nil, invalid
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: ip, CurrentTime: now}); err != nil {
		return nil, nil, invalid
	}
	pair := tls.Certificate{Certificate: [][]byte{leaf.Raw}, PrivateKey: key, Leaf: leaf}
	config := &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}, NextProtos: []string{"http/1.1"}}
	if len(blocks) == 5 {
		if err := configureUsageStatus(config, ca, blocks[2].Bytes, blocks[3].Bytes, dir, now); err != nil {
			return nil, nil, err
		}
	} else if leaf.Subject.CommonName != "YW Gateway Usage" {
		return nil, nil, invalid
	}
	if fresh {
		// Never overwrite a previously distributed identity, even on a race.
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return nil, nil, err
		}
		_, err = f.Write(bundle)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return nil, nil, errors.New("余量服务证书包写入失败，请检查磁盘和目录权限")
		}
	}
	return config, pem.EncodeToMemory(caBlock), nil
}
