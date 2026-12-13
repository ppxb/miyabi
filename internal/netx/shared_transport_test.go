package netx

import (
	"testing"
	"time"
)

func TestSafeDownloadClientsShareTransportPerProxyManager(t *testing.T) {
	manager, err := NewProxyManager(ProxyConfig{})
	if err != nil {
		t.Fatal(err)
	}
	first := NewSafeDownloadClient(manager, time.Second)
	second := NewSafeDownloadClient(manager, 5*time.Second)
	if first == second || first.Transport != second.Transport {
		t.Fatal("clients for one proxy manager must be distinct but share a transport")
	}
	if first.Timeout == second.Timeout {
		t.Fatal("per-client timeout was lost")
	}
	if direct := NewSafeDownloadClient(nil, time.Second); direct.Transport == first.Transport {
		t.Fatal("direct clients must not share the proxied transport")
	}
}
