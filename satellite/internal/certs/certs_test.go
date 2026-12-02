package certs

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"strings"
	"testing"
)

// blocks splits the embedded bundle into its PEM blocks.
func blocks(t *testing.T) []pem.Block {
	t.Helper()
	var out []pem.Block
	rest := []byte(bundle)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			break
		}
		out = append(out, *b)
	}
	if strings.TrimSpace(string(rest)) != "" {
		t.Fatalf("bundle ends with %d bytes that are not PEM", len(rest))
	}
	return out
}

func TestBundleParses(t *testing.T) {
	bl := blocks(t)
	if len(bl) <= 100 {
		t.Fatalf("%d certificates in the bundle, want more than 100", len(bl))
	}
	for i, b := range bl {
		if b.Type != "CERTIFICATE" {
			t.Fatalf("block type %q", b.Type)
		}
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatalf("certificate %d: %v", i+1, err)
		}
		if !c.IsCA {
			t.Errorf("%s is not a CA", c.Subject)
		}
	}
	fresh := x509.NewCertPool()
	if !fresh.AppendCertsFromPEM([]byte(bundle)) {
		t.Error("the bundle does not append to a new pool")
	}
}

func TestWellKnownRoot(t *testing.T) {
	for _, b := range blocks(t) {
		c, err := x509.ParseCertificate(b.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		if c.Subject.CommonName == "ISRG Root X1" {
			if !c.IsCA || c.CheckSignatureFrom(c) != nil {
				t.Error("ISRG Root X1 is not a self-signed CA")
			}
			return
		}
	}
	t.Error("no ISRG Root X1 in the bundle")
}

func TestPool(t *testing.T) {
	p := Pool()
	if p == nil {
		t.Fatal("Pool() is nil")
	}
	if p != Pool() {
		t.Error("Pool() built a second pool")
	}
	// one of the bundle's roots verifies against it
	bl := blocks(t)
	c, _ := x509.ParseCertificate(bl[0].Bytes)
	if _, err := c.Verify(x509.VerifyOptions{Roots: p}); err != nil {
		t.Errorf("a root of the bundle does not verify against Pool(): %v", err)
	}
}

func TestDate(t *testing.T) {
	d := Date()
	if d == "" {
		t.Fatal("Date() is empty")
	}
	if !strings.Contains(bundle, dateLine+d+"\n") {
		t.Errorf("Date() = %q is not the bundle's header line", d)
	}
}

// The embedded bundle is the pinned one: cacert.pem.sha256 names the hash of
// the file as downloaded (update.sh), so a bundle changed by hand fails here.
func TestPinnedHash(t *testing.T) {
	pin, err := os.ReadFile("cacert.pem.sha256")
	if err != nil {
		t.Fatal(err)
	}
	want := ""
	for _, l := range strings.Split(string(pin), "\n") {
		if strings.HasPrefix(l, "#") || strings.TrimSpace(l) == "" {
			continue
		}
		want = strings.Fields(l)[0]
		break
	}
	sum := sha256.Sum256([]byte(bundle))
	if got := hex.EncodeToString(sum[:]); got != want {
		t.Errorf("cacert.pem hashes to %s, cacert.pem.sha256 pins %s", got, want)
	}
	if !strings.Contains(string(pin), "# Certificate data from Mozilla as of: "+Date()+"\n") {
		t.Errorf("cacert.pem.sha256 has no date line for %q", Date())
	}
}
