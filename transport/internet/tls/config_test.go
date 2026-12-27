package tls_test

import (
	"bytes"
	gotls "crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/protocol/tls/cert"
	. "github.com/xtls/xray-core/transport/internet/tls"
)

func TestFileCertificateReloadKeepsPreviousSnapshot(t *testing.T) {
	dir := t.TempDir()
	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")
	previous, _ := cert.MustGenerate(nil, cert.CommonName("localhost"))
	replacement, _ := cert.MustGenerate(nil, cert.CommonName("localhost"))
	previousCert, previousKey := previous.ToPEM()
	replacementCert, replacementKey := replacement.ToPEM()
	write := func(path string, data []byte) {
		t.Helper()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(certPath, previousCert)
	write(keyPath, previousKey)
	entry := &Certificate{Certificate: previousCert, Key: previousKey, CertificatePath: certPath, KeyPath: keyPath, OcspStapling: 1}
	config := (&Config{Certificate: []*Certificate{entry}}).GetTLSConfig()
	get := func() *gotls.Certificate {
		t.Helper()
		value, err := config.GetCertificate(&gotls.ClientHelloInfo{ServerName: "localhost"})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	first := get()
	write(certPath, replacementCert)
	for deadline := time.Now().Add(1100 * time.Millisecond); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if get() != first {
			t.Fatal("mismatched certificate and key replaced the working pair")
		}
	}
	write(keyPath, replacementKey)
	for deadline := time.Now().Add(5 * time.Second); get() == first; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("reload did not publish a new snapshot")
		}
	}
	if !bytes.Equal(first.Certificate[0], previous.Certificate) || !bytes.Equal(get().Certificate[0], replacement.Certificate) {
		t.Fatal("reload failed to preserve the previous snapshot or publish the replacement")
	}
	if !bytes.Equal(entry.Certificate, previousCert) || !bytes.Equal(entry.Key, previousKey) {
		t.Fatal("reload changed the shared TLS config input")
	}
}

func TestCertificateIssuing(t *testing.T) {
	ct, _ := cert.MustGenerate(nil, cert.Authority(true), cert.KeyUsage(x509.KeyUsageCertSign))
	certificate := ParseCertificate(ct)
	certificate.Usage = Certificate_AUTHORITY_ISSUE

	c := &Config{
		Certificate: []*Certificate{
			certificate,
		},
	}

	tlsConfig := c.GetTLSConfig()
	xrayCert, err := tlsConfig.GetCertificate(&gotls.ClientHelloInfo{
		ServerName: "www.example.com",
	})
	common.Must(err)

	x509Cert, err := x509.ParseCertificate(xrayCert.Certificate[0])
	common.Must(err)
	if !x509Cert.NotAfter.After(time.Now()) {
		t.Error("NotAfter: ", x509Cert.NotAfter)
	}
}

func TestIssuedCertificatesDoNotMutateTLSConfig(t *testing.T) {
	ca, _ := cert.MustGenerate(nil, cert.Authority(true), cert.KeyUsage(x509.KeyUsageCertSign))
	entry := ParseCertificate(ca)
	entry.Usage = Certificate_AUTHORITY_ISSUE
	config := (&Config{Certificate: []*Certificate{entry}}).GetTLSConfig()
	pool := x509.NewCertPool()
	parent, err := x509.ParseCertificate(ca.Certificate)
	if err != nil {
		t.Fatal(err)
	}
	pool.AddCert(parent)
	for _, domain := range []string{"one.example.test", "two.example.test", "one.example.test"} {
		t.Run(domain, func(t *testing.T) {
			t.Parallel()
			serverConn, clientConn := net.Pipe()
			defer serverConn.Close()
			defer clientConn.Close()
			_ = serverConn.SetDeadline(time.Now().Add(5 * time.Second))
			_ = clientConn.SetDeadline(time.Now().Add(5 * time.Second))
			server := gotls.Server(serverConn, config)
			client := gotls.Client(clientConn, &gotls.Config{RootCAs: pool, ServerName: domain})
			serverDone := make(chan error, 1)
			go func() { serverDone <- server.Handshake() }()
			if err := client.Handshake(); err != nil {
				t.Fatal(err)
			}
			if err := <-serverDone; err != nil {
				t.Fatal(err)
			}
		})
	}
	t.Cleanup(func() {
		if len(config.Certificates) != 0 || len(config.NameToCertificate) != 0 {
			t.Error("issuing a certificate mutated the live TLS config")
		}
	})
}

func TestExpiredCertificate(t *testing.T) {
	caCert, _ := cert.MustGenerate(nil, cert.Authority(true), cert.KeyUsage(x509.KeyUsageCertSign))
	expiredCert, _ := cert.MustGenerate(caCert, cert.NotAfter(time.Now().Add(time.Minute*-2)), cert.CommonName("www.example.com"), cert.DNSNames("www.example.com"))

	certificate := ParseCertificate(caCert)
	certificate.Usage = Certificate_AUTHORITY_ISSUE

	certificate2 := ParseCertificate(expiredCert)

	c := &Config{
		Certificate: []*Certificate{
			certificate,
			certificate2,
		},
	}

	tlsConfig := c.GetTLSConfig()
	xrayCert, err := tlsConfig.GetCertificate(&gotls.ClientHelloInfo{
		ServerName: "www.example.com",
	})
	common.Must(err)

	x509Cert, err := x509.ParseCertificate(xrayCert.Certificate[0])
	common.Must(err)
	if !x509Cert.NotAfter.After(time.Now()) {
		t.Error("NotAfter: ", x509Cert.NotAfter)
	}
}

func TestInsecureCertificates(t *testing.T) {
	c := &Config{}

	tlsConfig := c.GetTLSConfig()
	if len(tlsConfig.CipherSuites) > 0 {
		t.Fatal("Unexpected tls cipher suites list: ", tlsConfig.CipherSuites)
	}
	if tlsConfig.InsecureSkipVerify {
		t.Fatal("Expected InsecureSkipVerify to be false by default")
	}

	insecureCfg := (&Config{AllowInsecure: true}).GetTLSConfig()
	if !insecureCfg.InsecureSkipVerify {
		t.Fatal("Expected InsecureSkipVerify to be true when AllowInsecure is true")
	}
	if err := insecureCfg.VerifyPeerCertificate(nil, nil); err != nil {
		t.Fatalf("Expected VerifyPeerCertificate to return nil early when AllowInsecure is true and no pinning/name check is set: %v", err)
	}

	pinnedCfg := (&Config{
		AllowInsecure:        true,
		VerifyPeerCertByName: []string{"example.com"},
	}).GetTLSConfig()
	if err := pinnedCfg.VerifyPeerCertificate(nil, nil); err == nil {
		t.Fatal("Expected VerifyPeerCertificate to enforce VerifyPeerCertByName even when AllowInsecure is true")
	}
}

func BenchmarkCertificateIssuing(b *testing.B) {
	ct, _ := cert.MustGenerate(nil, cert.Authority(true), cert.KeyUsage(x509.KeyUsageCertSign))
	certificate := ParseCertificate(ct)
	certificate.Usage = Certificate_AUTHORITY_ISSUE

	c := &Config{
		Certificate: []*Certificate{
			certificate,
		},
	}

	tlsConfig := c.GetTLSConfig()
	b.ResetTimer()

	for i := 0; i < b.N; i++ {
		_, _ = tlsConfig.GetCertificate(&gotls.ClientHelloInfo{
			ServerName: fmt.Sprintf("%d.example.com", i),
		})
	}
}
