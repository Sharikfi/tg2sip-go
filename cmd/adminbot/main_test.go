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
	create := func() string {
		r := b.handle(t.Context(), "/new 102")
		if !strings.Contains(r.text, "DND") || strings.Contains(r.text, "Пароль:") {
			t.Fatal("expected language choice before creation")
		}
		return b.chooseVoice(t.Context(), r.rows[0][1].Data).text
	}
	if strings.Contains(create(), "Пароль:") {
		t.Fatal("failed provision returned credentials")
	}
	if files, err := os.ReadDir(b.managed); err != nil || len(files) > 0 {
		t.Fatal("rollback failed")
	}
	ok = true
	if !strings.Contains(create(), "Пароль:") || strings.Contains(create(), "Пароль:") {
		t.Fatal("creation or duplicate guard failed")
	}
	if !strings.Contains(call("/dnd 102"), "English") {
		t.Fatal("missing saved voice")
	}
	b.press("dnd")
	call("101")
	b.chooseVoice(t.Context(), "voice:dnd:102:both")
	b.chooseVoice(t.Context(), "voice:dnd:101:ru")
	if !strings.Contains(call("/dnd 101"), "Сейчас: Русский") || !strings.Contains(call("/dnd 102"), "Сейчас: English") {
		t.Fatal("voice settings not isolated")
	}
	b.press("cancel")
	b.chooseVoice(t.Context(), "voice:dnd:102:ru")
	if !strings.Contains(call("/dnd 102"), "Сейчас: English") {
		t.Fatal("cancelled voice change applied")
	}
	conf, err := os.ReadFile(filepath.Join(b.managed, "102.conf"))
	if err != nil || !strings.Contains(string(conf), "context=atcom\nrtp_timeout=8\n") {
		t.Fatal("missing phone RTP timeout", err)
	}
}
