package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"github.com/metacubex/tls"
	"math/big"
	"testing"
	"time"
)

func TestTLSProxyProtocolsAndStrictPolicy(t *testing.T) {
	for _, kind := range []string{"trojan", "anytls", "vmess", "vless", "hysteria", "hysteria2", "tuic", "http", "socks5"} {
		m := map[string]any{"server": "proxy.test", "type": kind, "tls": true}
		if tlsPeer(m) != "proxy.test" {
			t.Error(kind)
		}
		m["fingerprint"] = "pinned"
		if tlsPeer(m) != "" {
			t.Fatal("must not override a pin")
		}
	}
	for _, policy := range []string{"", ", skip-cert-verify: false", ", skip-cert-verify: true"} {
		nodes, e := parseNodes("a", []byte("proxies:\n - {name: demo, type: trojan, server: proxy.test, port: 443, password: demo"+policy+"}"))
		if e != nil || len(nodes) != 1 || nodes[0].RequireValidDates != (policy == ", skip-cert-verify: false") {
			t.Fatal(policy, e)
		}
	}
}
func TestExpiredProxyLeafRequiresMatchingNameAndIssuer(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	makeCert := func(id int64, parent *x509.Certificate, key ed25519.PrivateKey) (*x509.Certificate, ed25519.PrivateKey) {
		pub, priv, e := ed25519.GenerateKey(rand.Reader)
		if e != nil {
			t.Fatal(e)
		}
		cert := &x509.Certificate{SerialNumber: big.NewInt(id), NotBefore: now.Add(-48 * time.Hour), NotAfter: now.Add(time.Hour), BasicConstraintsValid: true, IsCA: id != 3, KeyUsage: x509.KeyUsageCertSign}
		if parent == nil {
			parent, key = cert, priv
		}
		if id == 3 {
			cert.NotAfter = now.Add(-time.Hour)
			cert.DNSNames = []string{"proxy.test"}
			cert.KeyUsage = x509.KeyUsageDigitalSignature
		}
		raw, e := x509.CreateCertificate(rand.Reader, cert, parent, pub, key)
		if e != nil {
			t.Fatal(e)
		}
		parsed, e := x509.ParseCertificate(raw)
		if e != nil {
			t.Fatal(e)
		}
		return parsed, priv
	}
	root, key := makeCert(1, nil, nil)
	issuer, key := makeCert(2, root, key)
	leaf, _ := makeCert(3, issuer, key)
	err := &tls.CertificateVerificationError{UnverifiedCertificates: []*x509.Certificate{leaf, issuer}, Err: x509.CertificateInvalidError{Cert: leaf, Reason: x509.Expired}}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	for _, c := range []struct {
		name      string
		roots     *x509.CertPool
		allow, ok bool
	}{
		{"proxy.test", roots, true, true}, {"proxy.test", roots, false, false}, {"wrong.test", roots, true, false}, {"proxy.test", x509.NewCertPool(), true, false},
	} {
		fp, _, e := verifiedLeaf(err, c.name, c.roots, x509.NewCertPool(), now, c.allow)
		if (e == nil && fp != "") != c.ok {
			t.Fatalf("%s %v %v", c.name, c.allow, e)
		}
	}
}
