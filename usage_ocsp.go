package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/crypto/ocsp"
)

// Some Windows clients require a signed revocation status even for an
// internal root. Delegate only OCSP signing, never keep the issuer key.
func newUsageResponder(ca *x509.Certificate, issuer *ecdsa.PrivateKey) ([]byte, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	template := &x509.Certificate{
		Subject:   pkix.Name{Organization: []string{"YW Gateway Usage OCSP"}},
		NotBefore: ca.NotBefore, NotAfter: ca.NotAfter,
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageOCSPSigning},
		// RFC 6960 section 4.2.2.2.1: avoid recursive status checks of
		// this dedicated responder. Its lifetime ends with this one CA.
		ExtraExtensions: []pkix.Extension{{Id: []int{1, 3, 6, 1, 5, 5, 7, 48, 1, 5}, Value: []byte{5, 0}}},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca, &key.PublicKey, issuer)
	if err != nil {
		return nil, nil, err
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	return der, private, err
}

func configureUsageStatus(cfg *tls.Config, ca *x509.Certificate, der, keyDER []byte, dir string, now time.Time) error {
	invalid := errors.New("请检查独立 HTTPS 证书包中的 OCSP 签名证书和密钥")
	signer, err := x509.ParseCertificate(der)
	if err != nil || signer.IsCA || !signer.BasicConstraintsValid || signer.CheckSignatureFrom(ca) != nil ||
		signer.KeyUsage != x509.KeyUsageDigitalSignature || len(signer.ExtKeyUsage) != 1 ||
		signer.ExtKeyUsage[0] != x509.ExtKeyUsageOCSPSigning || len(signer.UnknownExtKeyUsage)+len(signer.UnhandledCriticalExtensions) != 0 ||
		!signer.NotBefore.Equal(ca.NotBefore) || !signer.NotAfter.Equal(ca.NotAfter) {
		return invalid
	}
	pair := cfg.Certificates[0]
	leaf := pair.Leaf
	private, err := x509.ParsePKCS8PrivateKey(keyDER)
	key, ok := private.(*ecdsa.PrivateKey)
	if err != nil || !ok || !key.PublicKey.Equal(signer.PublicKey) || key.PublicKey.Equal(ca.PublicKey) || key.PublicKey.Equal(leaf.PublicKey) {
		return invalid
	}
	// This CA has only one server certificate. The local withdrawal marker
	// stops new handshakes, including resumption, before any status is sent.
	marker := filepath.Join(dir, "usage-tls.revoked")
	var mu sync.Mutex
	var current *tls.Config
	var issued, refresh time.Time
	configAt := func(at time.Time) (*tls.Config, error) {
		if _, err := os.Lstat(marker); !os.IsNotExist(err) {
			return nil, errors.New("独立 HTTPS 证书已停用或无法检查 usage-tls.revoked")
		}
		if at.Before(leaf.NotBefore) || !at.Before(leaf.NotAfter) {
			return nil, errors.New("独立 HTTPS 证书不在有效期内")
		}
		mu.Lock()
		defer mu.Unlock()
		if current != nil && !at.Before(issued) && at.Before(refresh) {
			return current, nil
		}
		next := at.Add(6 * time.Hour)
		if next.After(leaf.NotAfter) {
			next = leaf.NotAfter
		}
		staple, err := ocsp.CreateResponse(ca, signer, ocsp.Response{
			Certificate: signer, SerialNumber: leaf.SerialNumber, Status: ocsp.Good,
			ThisUpdate: at.Add(-time.Minute), NextUpdate: next,
		}, key)
		if err != nil {
			return nil, invalid
		}
		// Never mutate a certificate or config after handing it to crypto/tls.
		updated := pair
		updated.OCSPStaple = staple
		current = cfg.Clone()
		current.GetConfigForClient = nil
		current.Certificates = []tls.Certificate{updated}
		issued, refresh = at, at.Add(3*time.Hour)
		return current, nil
	}
	if _, err := configAt(now); err != nil {
		return err
	}
	cfg.GetConfigForClient = func(*tls.ClientHelloInfo) (*tls.Config, error) {
		return configAt(time.Now())
	}
	return nil
}
