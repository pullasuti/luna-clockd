package haapi

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// MediaTLS lets a certificate through when it is the pinned one or valid
// for the name under Roots; anything else is a CertError with its fingerprint.
func TestMediaTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	fp := fingerprintOf(srv.Certificate().Raw)
	trusted := x509.NewCertPool()
	trusted.AddCert(srv.Certificate())
	old := Roots
	defer func() { Roots = old }()

	dial := func(host, pin string) error {
		c, err := tls.Dial("tcp", addr, MediaTLS(host, pin))
		if err == nil {
			c.Close()
		}
		return err
	}
	Roots = func() *x509.CertPool { return x509.NewCertPool() } // nothing trusted
	var ce *CertError
	if err := dial("127.0.0.1", ""); !errors.As(err, &ce) || ce.Fingerprint != fp {
		t.Fatalf("self-signed, no pin: %v (want a CertError with %s)", err, fp)
	}
	if err := dial("127.0.0.1", fp); err != nil {
		t.Fatalf("self-signed, pinned: %v", err)
	}
	if err := dial("127.0.0.1", "00"+fp[2:]); !errors.As(err, &ce) {
		t.Fatalf("another pin: %v", err)
	}
	Roots = func() *x509.CertPool { return trusted }
	if err := dial("127.0.0.1", ""); err != nil {
		t.Fatalf("valid for the name: %v", err)
	}
	if err := dial("example.com", ""); err != nil {
		t.Fatalf("valid for example.com (in the test cert): %v", err)
	}
	if err := dial("homeassistant.local", ""); !errors.As(err, &ce) {
		t.Fatalf("trusted CA but another name: %v", err)
	}
}

// The REST API with a pin takes only the pinned certificate, even one the
// CA list would accept.
func TestRESTPinOnly(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	trusted := x509.NewCertPool()
	trusted.AddCert(srv.Certificate())
	old := Roots
	defer func() { Roots = old }()
	Roots = func() *x509.CertPool { return trusted }
	m := &Manager{}
	for _, c := range []struct {
		pin string
		ok  bool
	}{{"", true}, {fingerprintOf(srv.Certificate().Raw), true}, {"ab" + fingerprintOf(srv.Certificate().Raw)[2:], false}} {
		tr, err := m.transport("127.0.0.1", c.pin)
		if err != nil {
			t.Fatal(err)
		}
		res, err := (&http.Client{Transport: tr}).Get(srv.URL)
		if err == nil {
			res.Body.Close()
		}
		if (err == nil) != c.ok {
			t.Errorf("pin %q: err %v, want ok=%v", c.pin, err, c.ok)
		}
	}
	m.Close()
}
