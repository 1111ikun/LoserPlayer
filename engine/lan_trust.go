package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"errors"
	"math/big"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
)

// This is device state. It never travels with accounts or their exports.
// The TV knows only explicitly approved phone certificates, and each phone
// pins the TV identity delivered inside the verified pairing channel.
const deviceDNS = "remote.loserplayer.local"

type lanPeer struct {
	Cert    []byte
	Address string
}

type lanTrustData struct {
	Cert, Key []byte
	Peers     []lanPeer
	Selected  string
	Port      uint16
	Paused    bool `json:",omitempty"`
}

type lanStore struct {
	mu    sync.Mutex
	path  string
	crypt func([]byte, bool) ([]byte, error)
}
type knownPeer struct{ Pin, Name, Address string }
type knownDevices struct {
	Items    []knownPeer
	Selected string
}

func (p lanPeer) pin() string { return lanPin(p.Cert) }
func (p lanPeer) name() string {
	if cert, err := x509.ParseCertificate(p.Cert); err == nil {
		return deviceName(cert.Subject.CommonName)
	}
	return ""
}
func deviceName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	r := []rune(strings.Join(strings.Fields(name), " "))
	if len(r) == 0 {
		return "Loser Player"
	}
	return string(r[:min(36, len(r))])
}
func (d lanTrustData) find(pin string) *lanPeer {
	for i, p := range d.Peers {
		if p.pin() == pin {
			return &d.Peers[i]
		}
	}
	return nil
}
func (d lanTrustData) view() knownDevices {
	v := knownDevices{Selected: d.Selected}
	for _, p := range d.Peers {
		v.Items = append(v.Items, knownPeer{p.pin(), p.name(), p.Address})
	}
	return v
}

var errDeviceStore = errors.New("无法读写本机遥控授权，请检查存储空间")

func (s *lanStore) update(fn func(*lanTrustData) error) (lanTrustData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var d lanTrustData
	if s.path == "" {
		root, err := os.UserConfigDir()
		if err != nil {
			return d, errDeviceStore
		}
		s.path = filepath.Join(root, "LoserPlayer", "remote-devices.dat")
	}
	raw, err := os.ReadFile(s.path)
	if err == nil {
		plain, e := s.crypt(raw, false)
		if e != nil || json.Unmarshal(plain, &d) != nil || len(d.Cert) == 0 || len(d.Key) == 0 {
			return d, errDeviceStore
		}
	} else if !os.IsNotExist(err) {
		return d, errDeviceStore
	}
	if fn == nil {
		return d, nil
	}
	if err = fn(&d); err != nil {
		return d, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return d, errDeviceStore
	}
	b, err = s.crypt(b, true)
	if err != nil || os.MkdirAll(filepath.Dir(s.path), 0700) != nil || atomicSave(s.path, b) != nil {
		return d, errDeviceStore
	}
	return d, nil
}

func (d *lanTrustData) generate(title string) error {
	if len(d.Cert) != 0 {
		return nil
	}
	k, e := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if e != nil {
		return e
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: deviceName(title)},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().AddDate(30, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		DNSNames:    []string{deviceDNS},
	}
	d.Cert, e = x509.CreateCertificate(rand.Reader, cert, cert, &k.PublicKey, k)
	if e != nil {
		return e
	}
	d.Key, e = x509.MarshalECPrivateKey(k)
	return e
}

func (s *lanStore) identity(title string) (tls.Certificate, lanTrustData, error) {
	d, err := s.update(nil)
	if err == nil && len(d.Cert) == 0 {
		d, err = s.update(func(d *lanTrustData) error { return d.generate(title) })
	}
	if err != nil {
		return tls.Certificate{}, d, err
	}
	k, err := x509.ParseECPrivateKey(d.Key)
	if err != nil {
		return tls.Certificate{}, d, errDeviceStore
	}
	return tls.Certificate{Certificate: [][]byte{d.Cert}, PrivateKey: k}, d, nil
}

func (s *lanStore) savePeer(p lanPeer, port uint16, automatic bool) error {
	if _, err := x509.ParseCertificate(p.Cert); err != nil {
		return errLAN
	}
	_, err := s.update(func(d *lanTrustData) error {
		pin := p.pin()
		if old := d.find(pin); old != nil {
			old.Address = p.Address
		} else {
			if automatic {
				return errLAN
			} // never resurrect a removed authorization
			if len(d.Peers) >= 24 {
				return errors.New("已配对设备较多，请先移除不用的设备")
			}
			d.Peers = append(d.Peers, p)
		}
		if port != 0 {
			d.Port = port
		} else if !automatic {
			d.Selected = pin
		}
		return nil
	})
	return err
}

func (c *lanDevice) devices(q command) (any, error) {
	var edit func(*lanTrustData) error
	if q.Kind != "devices" {
		edit = func(d *lanTrustData) error {
			if q.Via == "" || d.find(q.Via) == nil {
				return errors.New("找不到已配对的设备")
			}
			if q.Kind == "select" {
				d.Selected = q.Via
			} else {
				d.Peers = slices.DeleteFunc(d.Peers, func(p lanPeer) bool { return p.pin() == q.Via })
				if d.Selected == q.Via {
					d.Selected = ""
				}
			}
			return nil
		}
	}
	d, e := c.store.update(edit)
	if e != nil {
		return nil, e
	}
	if edit != nil {
		if s := c.lan.Load(); s != nil && (s.auto || s.id == q.ID) {
			s.cancel()
		}
	}
	return d.view(), nil
}

func trustedConfig(id tls.Certificate, peers []lanPeer, server bool) (*tls.Config, error) {
	pool := x509.NewCertPool()
	if len(peers) == 0 {
		return nil, errLAN
	}
	pins := make(map[string]bool)
	for _, p := range peers {
		cert, e := x509.ParseCertificate(p.Cert)
		if e != nil {
			return nil, errLAN
		}
		pool.AddCert(cert)
		pins[p.pin()] = true
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{id}, MinVersion: tls.VersionTLS13,
		SessionTicketsDisabled: true,
		VerifyConnection: func(st tls.ConnectionState) error {
			if len(st.PeerCertificates) != 1 || !pins[lanPin(st.PeerCertificates[0].Raw)] {
				return errLAN
			}
			return nil
		},
	}
	if server {
		cfg.ClientCAs = pool
		cfg.ClientAuth = tls.RequireAndVerifyClientCert
	} else {
		cfg.RootCAs = pool
		cfg.ServerName = deviceDNS
	}
	return cfg, nil
}

// A saved address is just a fast path. Both sides must present a pinned
// device certificate even after rediscovery or a DHCP change.
func (s *lanSession) resumeClient(q command, d lanTrustData) (*tls.Config, error) {
	p := d.find(q.Via)
	if p == nil || d.Selected != q.Via {
		return nil, errLAN
	}
	if _, err := netip.ParseAddrPort(q.Server); err != nil {
		return nil, errLAN
	}
	s.peer = *p
	return trustedConfig(s.identity, []lanPeer{*p}, false)
}
