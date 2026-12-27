package tls

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"runtime"
	"sync/atomic"
	"time"
	"weak"

	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/ocsp"
	"github.com/xtls/xray-core/common/platform/filesystem"
)

func parseKeyPair(certPEM, keyPEM []byte) *tls.Certificate {
	keyPair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err == nil && keyPair.Leaf == nil {
		keyPair.Leaf, err = x509.ParseCertificate(keyPair.Certificate[0])
	}
	if err != nil {
		errors.LogWarningInner(context.Background(), err, "ignoring invalid X509 key pair")
		return nil
	}
	return &keyPair
}

// The refresh callback publishes a new snapshot only after accepting the new key material.
func watchCertificate[T any](entry *Certificate, initial *T, staple bool, refresh func(*T, []byte, []byte, bool, bool) *T) *atomic.Pointer[T] {
	current := new(atomic.Pointer[T])
	current.Store(initial)
	certPath, keyPath := entry.CertificatePath, entry.KeyPath
	reloadFiles := certPath != "" && keyPath != ""
	if entry.OneTimeLoading || !reloadFiles && !staple {
		return current
	}
	interval := time.Hour
	if entry.OcspStapling != 0 {
		interval = time.Duration(entry.OcspStapling) * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	runtime.AddCleanup(current, func(cancel context.CancelFunc) { cancel() }, cancel)
	ref := weak.Make(current)
	certPEM, keyPEM := entry.Certificate, entry.Key
	update := func() bool {
		value := ref.Value()
		if value == nil {
			return false
		}
		newCert, newKey := certPEM, keyPEM
		if reloadFiles {
			var err error
			newCert, err = filesystem.ReadCert(certPath)
			if err == nil {
				newKey, err = filesystem.ReadCert(keyPath)
			}
			if err != nil {
				errors.LogWarningInner(ctx, err, "failed to read certificate or key for reload")
				return true
			}
		}
		changed := !bytes.Equal(certPEM, newCert) || !bytes.Equal(keyPEM, newKey)
		if changed || staple {
			if next := refresh(value.Load(), newCert, newKey, changed, staple); next != nil {
				value.Store(next)
				certPEM, keyPEM = newCert, newKey
			}
		}
		return true
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for update() {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return current
}

func refreshKeyPair(current *tls.Certificate, certPEM, keyPEM []byte, changed, refreshStaple bool) *tls.Certificate {
	pair := current
	if changed {
		pair = parseKeyPair(certPEM, keyPEM)
		if pair == nil {
			return nil
		}
	}
	if refreshStaple && len(pair.Leaf.OCSPServer) > 0 {
		staple, err := ocsp.GetOCSPForCert(pair.Certificate)
		if err != nil {
			errors.LogWarningInner(context.Background(), err, "ignoring invalid OCSP")
		} else if !bytes.Equal(staple, pair.OCSPStaple) {
			updated := *pair
			updated.OCSPStaple = staple
			return &updated
		}
	}
	if changed {
		return pair
	}
	return nil
}

func refreshAuthority(current *Certificate, certPEM, keyPEM []byte, _, _ bool) *Certificate {
	if parseKeyPair(certPEM, keyPEM) == nil {
		return nil
	}
	return &Certificate{Certificate: certPEM, Key: keyPEM, Usage: current.Usage, BuildChain: current.BuildChain}
}
