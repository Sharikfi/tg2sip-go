package main

import (
	"context"
	"os"
	"strings"
	"testing"
)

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
}
