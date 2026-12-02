// Package certs embeds Mozilla's CA root certificates: the bundle curl
// publishes as https://curl.se/ca/cacert.pem, refreshed with update.sh in
// this directory. Pool() is what clockd's HTTPS clients verify publicly
// signed certificates with: on a clock the firmware's root store is
// Android's from 2021 (/system/etc/security/cacerts), which no longer knows
// every root a site chains to today.
//
// The bundle is unmodified data under MPL-2.0 (licenses/README.txt).
package certs

import (
	"crypto/x509"
	_ "embed"
	"strings"
	"sync"
)

//go:embed cacert.pem
var bundle string

// dateLine is the header line Date() reads.
const dateLine = "## Certificate data from Mozilla as of: "

var pool = sync.OnceValue(func() *x509.CertPool {
	// The system roots first (a store that can't be read is skipped: the
	// Mozilla roots alone verify a public certificate), then the bundle.
	p, _ := x509.SystemCertPool()
	if p == nil {
		p = x509.NewCertPool()
	}
	p.AppendCertsFromPEM([]byte(bundle))
	return p
})

// Pool returns the roots to verify HTTPS certificates with: the system roots
// (on a clock the firmware's 2021 Android bundle; a system pool error is
// ignored) plus the embedded Mozilla roots. It is built once and shared by
// every caller, so nobody may modify it (no AddCert, no AppendCertsFromPEM
// on the result): use it read-only, in tls.Config.RootCAs or
// x509.VerifyOptions.Roots.
func Pool() *x509.CertPool {
	return pool()
}

// Date is when Mozilla's certificate data was current, from the bundle's
// header ("Certificate data from Mozilla as of: ..."), e.g.
// "Thu Nov  5 04:12:01 2026 GMT". "" when the header has no such line.
func Date() string {
	i := strings.Index(bundle, dateLine)
	if i < 0 {
		return ""
	}
	rest := bundle[i+len(dateLine):]
	j := strings.IndexByte(rest, '\n')
	if j < 0 {
		j = len(rest)
	}
	return strings.TrimRight(rest[:j], "\r")
}
