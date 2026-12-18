package speeddial

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestAccountIsolation(t *testing.T) {
	dir := t.TempDir()
	var out bytes.Buffer
	cmd := func(args ...string) {
		t.Helper()
		if err := Command(dir, args, &out); err != nil {
			t.Fatal(err)
		}
	}
	check := func(account, want string) {
		t.Helper()
		got, err := Lookup(dir, account, "701")
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
	}
	check("101", "")
	cmd("list", "101")
	cmd("set", "101", "701", "123456789")
	cmd("set", "1010", "701", "@example_user")
	check("101", "123456789")
	cmd("set", "101", "701", "+12025550123")
	check("101", "+12025550123")
	cmd("list", "101")
	if out.String() != "701\t+12025550123\n" {
		t.Fatal(out.String())
	}
	cmd("delete", "101", "701")
	check("101", "")
	check("1010", "@example_user")
}

func TestInvalidDial(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{
		nil, {"set"}, {"set", "101", "701"}, {"list", "../101"},
		{"set", "101", "8000", "12345"}, {"delete", "101", "8000"},
		{"set", "101", "../7", "12345"}, {"set", "101", "701", "0"},
		{"set", "101", "701", "@foo\n"}, {"set", "101", "701", "+123"},
	} {
		if err := Command(dir, args, io.Discard); err == nil {
			t.Fatalf("accepted %q", args)
		}
	}
	if _, err := Lookup(dir, "../101", "701"); err == nil {
		t.Fatal("account traversal accepted")
	}
	if _, err := Lookup(dir, "101", "../7"); err == nil {
		t.Fatal("number traversal accepted")
	}
}

func TestRejectCorruptEntry(t *testing.T) {
	dir := t.TempDir()
	if err := Command(dir, []string{"set", "101", "701", "12345"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "speeddial", "101-701"), []byte("bad\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Lookup(dir, "101", "701"); err == nil {
		t.Fatal("corrupt entry accepted")
	}
}
