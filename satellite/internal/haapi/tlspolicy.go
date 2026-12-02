package haapi

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
)

// The HTTPS rules, one place for every fetch from Home Assistant:
//
//   - the REST API (the token goes along): with a pinned fingerprint only
//     that certificate; without one a certificate valid for the URL's name
//     under Roots (transport in haapi.go)
//   - audio and media URLs (TTS answers, announcements, media; no token):
//     the pinned certificate or one valid for the URL's name (MediaTLS),
//     so a self-signed Home Assistant that is pinned serves its TTS too
//
// An address tried instead of a name (Home Assistant's peer address when the
// name doesn't resolve) is only dialled: the check stays on the name.

// Roots are the CA certificates the checks trust. clockd sets it to
// internal/certs' pool (Mozilla's list plus the firmware's); by default the
// system's.
var Roots = func() *x509.CertPool {
	p, _ := x509.SystemCertPool()
	return p
}

func fingerprintOf(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// checkChain: raw (leaf first) is valid for host under Roots.
func checkChain(raw [][]byte, host string) error {
	if len(raw) == 0 {
		return errors.New("no certificate")
	}
	certs := make([]*x509.Certificate, 0, len(raw))
	for _, r := range raw {
		c, err := x509.ParseCertificate(r)
		if err != nil {
			return &CertError{Fingerprint: fingerprintOf(raw[0]), Subject: subject(raw[0]), Err: err}
		}
		certs = append(certs, c)
	}
	inter := x509.NewCertPool()
	for _, c := range certs[1:] {
		inter.AddCert(c)
	}
	if _, err := certs[0].Verify(x509.VerifyOptions{DNSName: host, Intermediates: inter, Roots: Roots()}); err != nil {
		return &CertError{Fingerprint: fingerprintOf(raw[0]), Subject: subject(raw[0]), Err: err}
	}
	return nil
}

// MediaTLS is the TLS setup for an audio or media URL on host: the
// certificate pinned for Home Assistant (pin, normalised; "" = none) or one
// valid for host under Roots.
func MediaTLS(host, pin string) *tls.Config {
	return &tls.Config{
		ServerName:         host,
		MinVersion:         tls.VersionTLS12,
		InsecureSkipVerify: true, // checked below: the pin or the chain for host
		VerifyPeerCertificate: func(raw [][]byte, _ [][]*x509.Certificate) error {
			if pin != "" && len(raw) > 0 && fingerprintOf(raw[0]) == pin {
				return nil
			}
			return checkChain(raw, host)
		},
	}
}
