package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"time"
)

// Validate the LAN identity before opening a socket. Clients must still trust
// the issuing CA. The loopback admin listener does not use this configuration.
func lanTLSConfig(dir, ip string, now time.Time) (*tls.Config, *time.Time, error) {
	pair, err := tls.LoadX509KeyPair(filepath.Join(dir, "lan.crt"), filepath.Join(dir, "lan.key"))
	if err != nil {
		return nil, nil, errors.New("请检查 lan.crt 和 lan.key 是否存在且匹配")
	}
	var expiry time.Time
	var previous *x509.Certificate
	for i, der := range pair.Certificate {
		cert, err := x509.ParseCertificate(der)
		if err != nil {
			return nil, nil, errors.New("局域网证书格式错误")
		}
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
			return nil, nil, errors.New("局域网证书已过期或尚未生效")
		}
		if expiry.IsZero() || cert.NotAfter.Before(expiry) {
			expiry = cert.NotAfter
		}
		if len(cert.ExtKeyUsage)+len(cert.UnknownExtKeyUsage) > 0 && !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageServerAuth) && !slices.Contains(cert.ExtKeyUsage, x509.ExtKeyUsageAny) {
			return nil, nil, errors.New("局域网证书不支持服务器身份验证")
		}
		if i == 0 {
			if cert.VerifyHostname(ip) != nil {
				return nil, nil, errors.New("局域网证书的 IP SAN 与 lan_ip 不匹配")
			}
			pair.Leaf = cert
		} else if previous.CheckSignatureFrom(cert) != nil {
			return nil, nil, errors.New("请检查局域网证书链顺序和签名")
		}
		previous = cert
	}
	return &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}, NextProtos: []string{"http/1.1"}}, &expiry, nil
}

func (a *App) listenLAN(dir string, listen func(string, string) (net.Listener, error)) (net.Listener, error) {
	var config *tls.Config
	var expiry *time.Time
	var ca []byte
	var err error
	if a.cfg.LANTLS && a.cfg.LANUseUsageCert {
		// Reuse the verified identity and its OCSP responder. Never create a
		// replacement root as a side effect of starting the main API.
		config, ca, err = loadUsageTLSConfig(dir, a.cfg.LAN, time.Now(), false)
		if err != nil {
			return nil, err
		}
		leaf := config.Certificates[0].Leaf
		if leaf.Subject.CommonName != "" {
			return nil, errors.New("旧版余量证书不支持主端口复用，请先更新证书")
		}
		expiry = &leaf.NotAfter
	} else if a.cfg.LANTLS {
		config, expiry, err = lanTLSConfig(dir, a.cfg.LAN, time.Now())
		if err != nil {
			return nil, err
		}
	}
	addr := net.JoinHostPort(a.cfg.LAN, strconv.Itoa(a.cfg.Port))
	l, err := listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	scheme := "http"
	if config != nil {
		if a.cfg.LANUseUsageCert {
			a.sharedTLS = config
			a.setUsageCertificate(config, ca)
		}
		if a.cfg.LANHTTPCompat {
			l = newLANCompatListener(l, config)
		} else {
			l = tls.NewListener(l, config)
		}
		scheme = "https"
	}
	a.lanCertExpiry = expiry
	a.lanBase = scheme + "://" + l.Addr().String() + "/v1"
	return l, nil
}
