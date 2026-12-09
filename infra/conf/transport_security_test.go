package conf_test

import (
	"encoding/json"
	"testing"

	. "github.com/xtls/xray-core/infra/conf"
	"github.com/xtls/xray-core/transport/internet/tls"
)

func TestTLSAllowInsecure(t *testing.T) {
	var cfg TLSConfig
	if err := json.Unmarshal([]byte(`{"allowInsecure": true, "serverName": "example.com"}`), &cfg); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	msg, err := cfg.Build()
	if err != nil {
		t.Fatalf("Build() failed: %v", err)
	}
	tlsCfg, ok := msg.(*tls.Config)
	if !ok {
		t.Fatalf("unexpected type %T", msg)
	}
	if !tlsCfg.GetAllowInsecure() || !tlsCfg.AllowInsecure {
		t.Fatal("expected AllowInsecure and GetAllowInsecure() to be true")
	}
}
