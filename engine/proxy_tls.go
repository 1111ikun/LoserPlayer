package main

import (
	"context"
	"crypto/x509"
	_ "embed"
	"errors"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/metacubex/mihomo/component/ca"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/tls"
	utls "github.com/metacubex/utls"
)

// Public issuing certificates from https://letsencrypt.org/certificates/.
// int-ye1, int-ye2, root-ye-by-x2 and root-x2-by-x1 are only chain
// candidates, never trust anchors. Do not fetch node-provided AIA URLs.
//
//go:embed letsencrypt-intermediates.crt
var missingIssuers []byte

var issuerPool = sync.OnceValue(func() *x509.CertPool {
	p := x509.NewCertPool()
	p.AppendCertsFromPEM(missingIssuers)
	return p
})

type nodeCertError string

func (e nodeCertError) Error() string { return string(e) }

// Preserve the cause, never an error string containing the endpoint.
func proxyFailure(err error) error {
	var invalid x509.CertificateInvalidError
	var unknown x509.UnknownAuthorityError
	var name x509.HostnameError
	switch {
	case errors.As(err, &invalid):
		if invalid.Reason == x509.Expired {
			if invalid.Cert != nil && time.Now().Before(invalid.Cert.NotBefore) {
				return nodeCertError("证书尚未生效")
			}
			return nodeCertError("证书已过期")
		}
		return nodeCertError("证书无效")
	case errors.As(err, &name):
		return nodeCertError("证书域名不符")
	case errors.As(err, &unknown):
		return nodeCertError("证书链不可信")
	case strings.Contains(err.Error(), "certificate fingerprints do not match"):
		return nodeCertError("证书指纹不符")
	}
	return errors.New("代理节点连接失败，请检查节点或更换线路")
}

// Only TLS proxy adapters can use the validated leaf as the identity on
// the retry. Never override a configured certificate pin, SNI override for
// validation, or a transport with a second TLS endpoint.
func tlsPeer(m map[string]any) string {
	switch m["type"] {
	case "trojan", "anytls", "hysteria", "hysteria2", "tuic":
	case "vmess", "vless", "http", "socks5":
		if secure, _ := m["tls"].(bool); !secure {
			return ""
		}
	default:
		return ""
	}
	for _, key := range []string{"fingerprint", "name-cert-verify", "shadow-tls-opts", "restls-opts", "jls-opts", "reality-opts"} {
		if v := m[key]; v != nil && v != "" {
			return ""
		}
	}
	key := "sni"
	if m["type"] == "vmess" || m["type"] == "vless" {
		key = "servername"
	}
	if name, _ := m[key].(string); name != "" && m["type"] != "socks5" {
		return name
	}
	host, _ := m["server"].(string)
	return host
}

func verifiedLeaf(err error, host string, roots, issuers *x509.CertPool, now time.Time, allowExpired bool) (string, time.Time, error) {
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	var leaf *x509.Certificate
	switch {
	case errors.As(err, &unknown):
		leaf = unknown.Cert
	case allowExpired && errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		leaf = invalid.Cert
	}
	if host == "" || leaf == nil || leaf.IsCA || now.Before(leaf.NotBefore) {
		return "", time.Time{}, err
	}
	// Include intermediates supplied by the peer for every CA. They must
	// chain to an existing root and are never shared between nodes.
	var chain []*x509.Certificate
	var native *tls.CertificateVerificationError
	var browser *utls.CertificateVerificationError
	switch {
	case errors.As(err, &native):
		chain = native.UnverifiedCertificates
	case errors.As(err, &browser):
		chain = browser.UnverifiedCertificates
	}
	if len(chain) > 1 && chain[0].Equal(leaf) {
		issuers = issuers.Clone()
		for _, cert := range chain[1:] {
			issuers.AddCert(cert)
		}
	}
	// For a proxy allowing expired certificates, retain issuer, DNS name and
	// server EKU authentication. Trust only that exact leaf during the retry.
	checkAt := now
	expired := now.After(leaf.NotAfter)
	if expired && allowExpired {
		checkAt = leaf.NotAfter
	}
	chains, verifyErr := leaf.Verify(x509.VerifyOptions{DNSName: host, CurrentTime: checkAt, Roots: roots, Intermediates: issuers})
	if verifyErr != nil {
		return "", time.Time{}, verifyErr
	}
	until := now.Add(time.Hour)
	for i, cert := range chains[0] {
		if i == 0 && expired && allowExpired {
			continue
		}
		if now.After(cert.NotAfter) {
			return "", time.Time{}, x509.CertificateInvalidError{Cert: cert, Reason: x509.Expired}
		}
		if cert.NotAfter.Before(until) {
			until = cert.NotAfter
		}
	}
	return ca.CalculateFingerprint(leaf.Raw), until, nil
}

// A normal handshake always runs first. The fallback is scoped to this
// adapter and never persists a derived fingerprint.
type chainProxy struct {
	C.Proxy
	node   proxyNode
	host   string
	mu     sync.Mutex
	retry  C.Proxy
	until  time.Time
	closed bool
}

func (p *chainProxy) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	if p.retry != nil {
		_ = p.retry.Close()
	}
	return p.Proxy.Close()
}

func (p *chainProxy) DialContext(ctx context.Context, dst *C.Metadata) (C.Conn, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, net.ErrClosed
	}
	retry := p.retry
	valid := retry != nil && time.Now().Before(p.until)
	p.mu.Unlock()
	if valid {
		c, e := retry.DialContext(ctx, dst)
		if e == nil || ctx.Err() != nil || !strings.Contains(e.Error(), "certificate fingerprints do not match") {
			return c, e
		}
		// A rotated certificate requires another normal, fully verified handshake.
		p.mu.Lock()
		if p.retry == retry {
			p.until = time.Time{}
		}
		p.mu.Unlock()
	}
	c, e := p.Proxy.DialContext(ctx, dst)
	if e == nil || ctx.Err() != nil {
		return c, e
	}
	var unknown x509.UnknownAuthorityError
	var invalid x509.CertificateInvalidError
	if !errors.As(e, &unknown) && !(!p.node.RequireValidDates && errors.As(e, &invalid) && invalid.Reason == x509.Expired) {
		return nil, e
	}
	fp, until, e := verifiedLeaf(e, p.host, ca.GetCertPool(), issuerPool(), time.Now(), !p.node.RequireValidDates)
	if e != nil {
		return nil, e
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, net.ErrClosed
	}
	if p.retry == nil || !time.Now().Before(p.until) {
		next, err := p.node.newAdapter(fp)
		if err != nil {
			p.mu.Unlock()
			return nil, err
		}
		if p.retry != nil {
			_ = p.retry.Close()
		}
		p.retry, p.until = next, until
	}
	retry = p.retry
	p.mu.Unlock()
	return retry.DialContext(ctx, dst)
}
