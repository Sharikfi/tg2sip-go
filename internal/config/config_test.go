package config

import (
	"os"
	"path/filepath"
	"testing"
)

func valid() Config {
	c := Defaults()
	c.SIP.Username = "gateway"
	c.SIP.Password = "password"
	c.SIP.Domain = "localhost"
	c.SIP.BindAddress = "127.0.0.1"
	c.Telegram.APIID = 1
	c.Telegram.APIHash = "hash"
	return c
}
func TestSpeedDial(t *testing.T) {
	c := valid()
	if _, short := c.Telegram.SpeedDial("701"); short {
		t.Fatal("legacy fallback disabled")
	}
	c.Telegram.OutboundRoutes = map[string]string{"701": "123456789", "702": "@example_user", "703": "+12025550123"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for ext, want := range c.Telegram.OutboundRoutes {
		if got, short := c.Telegram.SpeedDial(ext); !short || got != want {
			t.Fatal(ext)
		}
	}
	if got, short := c.Telegram.SpeedDial("704"); !short || got != "" {
		t.Fatal("unknown extension must not fall back")
	}
	if _, short := c.Telegram.SpeedDial("1234567"); short {
		t.Fatal("direct ID shadowed")
	}
	for ext, target := range map[string]string{"7xx": "12345", "12345": "12345", "701": "@", "702": "0", "703": "+12"} {
		c.Telegram.OutboundRoutes = map[string]string{ext: target}
		if c.Validate() == nil {
			t.Fatal(ext)
		}
	}
}
func TestValidation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{{"small jitter", func(c *Config) { c.Bridge.JitterMS = 10 }}, {"transport", func(c *Config) { c.SIP.Transport = "tls" }}, {"odd RTP", func(c *Config) { c.SIP.RTPPortRange = []int{4001, 4100} }}, {"rate", func(c *Config) { c.Bridge.TGSampleRate = 44100 }}, {"video", func(c *Config) { c.Video.Width = 641 }}, {"session path", func(c *Config) { c.Telegram.SessionName = "../secret" }}, {"headers", func(c *Config) { c.Telegram.InboundRoutes = map[string]string{"*": "1\r\nX: bad"} }}} {
		t.Run(tc.name, func(t *testing.T) {
			c := valid()
			tc.change(&c)
			if c.Validate() == nil {
				t.Fatal("accepted invalid config")
			}
		})
	}
}
func TestLoadExample(t *testing.T) {
	vars := map[string]string{"SIP_USERNAME": "gateway", "SIP_PASSWORD": "test", "SIP_DOMAIN": "localhost", "TG_API_ID": "123", "TG_API_HASH": "test"}
	c, err := LoadWithEnv("../../config.example.yaml", func(k string) (string, bool) { v, ok := vars[k]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	if c.SIP.BindAddress != "127.0.0.1" || filepath.Ext(c.Telegram.SessionPath()) != ".json" {
		t.Fatal(c.Telegram.SessionPath())
	}
}
func TestRejectUnknownField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("typo: true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWithEnv(path, func(string) (string, bool) { return "", false }); err == nil {
		t.Fatal("unknown field accepted")
	}
}
