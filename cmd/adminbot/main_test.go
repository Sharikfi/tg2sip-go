package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInboundMenu(t *testing.T) {
	b := bot{dir: t.TempDir(), pbx: func(_ context.Context, cmd string) (string, error) {
		if cmd == "pjsip show endpoint 102" {
			return "Endpoint: 102 managed-102", nil
		}
		return "", nil
	}}
	call := func(text string) string { return b.handle(t.Context(), text).text }
	if !strings.Contains(b.press("inbound").text, "config.yaml") {
		t.Fatal("missing default")
	}
	if !strings.Contains(call("102"), "102") {
		t.Fatal("failed to set inbound")
	}
	call("/inbound 103")
	if !strings.Contains(call("/inbound"), "102") {
		t.Fatal("unknown endpoint replaced route")
	}
	if !strings.Contains(call("/inbound 101 102"), "101 102") {
		t.Fatal("pair command failed")
	}
	b.press("inbound")
	if !strings.Contains(call("102 101"), "102 101") {
		t.Fatal("pair menu failed")
	}
	for _, invalid := range []string{"101 101", "102 103", "101 102 103", "101 8000", "101&102", "reset 101"} {
		call("/inbound " + invalid)
		if !strings.Contains(call("/inbound"), "102 101") {
			t.Fatal("invalid pair changed route", invalid)
		}
	}
	call("/inbound reset")
	if !strings.Contains(call("/inbound"), "config.yaml") {
		t.Fatal("reset failed")
	}
}

func TestAdmin(t *testing.T) {
	b := bot{owner: 42, dir: t.TempDir(), managed: t.TempDir(), host: "127.0.0.1"}
	call := func(text string) string { return b.handle(t.Context(), text).text }
	call("/set 101 701 @example_user")
	if !strings.Contains(call("/list 101"), "@example_user") {
		t.Fatal("missing contact")
	}
	call("/delete 101 701")
	if strings.Contains(call("/list 101"), "@example_user") {
		t.Fatal("not deleted")
	}
	for _, s := range []string{"/new 101", "/new ../102", "/new 102;", "/set 101 8000 @example_user"} {
		if call(s) != b.help() {
			t.Fatal(s)
		}
	}
	loaded, ok := false, false
	b.pbx = func(_ context.Context, cmd string) (string, error) {
		if cmd == "pjsip reload" {
			loaded = ok
			return "", nil
		}
		if loaded {
			return "Endpoint: 102 managed-102", nil
		}
		return "Unable to find object 102.", nil
	}
	if strings.Contains(call("/new 102"), "Пароль:") {
		t.Fatal("failed provision returned credentials")
	}
	if files, err := os.ReadDir(b.managed); err != nil || len(files) > 0 {
		t.Fatal("rollback failed")
	}
	ok = true
	if !strings.Contains(call("/new 102"), "Пароль:") || strings.Contains(call("/new 102"), "Пароль:") {
		t.Fatal("creation or duplicate guard failed")
	}
	conf, err := os.ReadFile(filepath.Join(b.managed, "102.conf"))
	if err != nil || !strings.Contains(string(conf), "context=atcom\nrtp_timeout=8\n") {
		t.Fatal("missing phone RTP timeout", err)
	}
}
