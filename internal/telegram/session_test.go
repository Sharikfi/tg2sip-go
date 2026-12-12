package telegram

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/gotd/td/session"
)

func TestSessionAtomicReplace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "gateway.json")
	s := &fileSession{path: path}
	if _, err := s.LoadSession(context.Background()); !errors.Is(err, session.ErrNotFound) {
		t.Fatalf("missing session: %v", err)
	}
	for _, value := range []string{"first-session", "second-session"} {
		if err := s.StoreSession(context.Background(), []byte(value)); err != nil {
			t.Fatal(err)
		}
		data, err := s.LoadSession(context.Background())
		if err != nil || string(data) != value {
			t.Fatalf("load %q %v", data, err)
		}
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary session files leaked: %v %v", entries, err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(path)
		if info.Mode().Perm() != 0600 {
			t.Fatalf("session mode %o", info.Mode().Perm())
		}
		info, _ = os.Stat(filepath.Dir(path))
		if info.Mode().Perm() != 0700 {
			t.Fatalf("session directory mode %o", info.Mode().Perm())
		}
	}
}
func TestSessionCancelledWritePreservesPrevious(t *testing.T) {
	s := &fileSession{path: filepath.Join(t.TempDir(), "gateway.json")}
	if err := s.StoreSession(context.Background(), []byte("old")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.StoreSession(ctx, []byte("new")); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write: %v", err)
	}
	data, err := s.LoadSession(context.Background())
	if err != nil || string(data) != "old" {
		t.Fatalf("old session replaced %q %v", data, err)
	}
}
func TestSessionRejectsNonRegularFile(t *testing.T) {
	s := &fileSession{path: t.TempDir()}
	if _, err := s.LoadSession(context.Background()); err == nil {
		t.Fatal("directory accepted as session")
	}
}
