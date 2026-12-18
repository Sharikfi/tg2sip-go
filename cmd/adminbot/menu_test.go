package main

import (
	"encoding/json"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestMenu(t *testing.T) {
	b := bot{owner: 42, dir: t.TempDir(), languageFile: filepath.Join(t.TempDir(), "language")}
	send := func(text string) reply { return b.handle(t.Context(), text) }
	r := send("/start")
	if len(r.rows) != 2 || r.rows[0][1].Data != "en" || r.rows[1][0] != (button{"Входящие звонки", "inbound"}) {
		t.Fatal(r)
	}
	if b.press("en").text != "Phone management" {
		t.Fatal("language selection")
	}
	b.loadLanguage(b.languageFile, "")
	if b.language != "en" {
		t.Fatal("language not saved")
	}
	r = send("/start")
	if r.rows[1][0].Text != "Incoming calls" || !strings.Contains(b.press(r.rows[1][0].Data).text, "101 102") {
		t.Fatal(r)
	}
	if len(send("/language").rows) != 1 || len(b.pending) != 0 {
		t.Fatal("language picker did not cancel routing")
	}
	b.press("set")
	send("101")
	send("799")
	b.press("back")
	if !strings.Contains(send("8000").text, "Invalid input") {
		t.Fatal("reserved shortcut accepted")
	}
	send("701")
	if !strings.Contains(send("@alice").text, "Saved") {
		t.Fatal("set failed")
	}
	b.press("list")
	if !strings.Contains(send("101").text, "@alice") {
		t.Fatal("missing entry")
	}
	b.press("delete")
	send("101")
	b.press("cancel")
	send("701")
	if !strings.Contains(send("/list 101").text, "@alice") {
		t.Fatal("cancel ignored")
	}
	b.press("delete")
	send("101")
	send("701")
	if send("/list 101").text != "No shortcuts saved." {
		t.Fatal("delete failed")
	}
	b.press("new")
	if !strings.Contains(send("101").text, "Invalid input") {
		t.Fatal("accepted 101")
	}
	b.press("ru")
	if send("/list 101").text != "Справочник пуст." {
		t.Fatal("language not switched")
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func TestCallbackAccess(t *testing.T) {
	b := bot{owner: 42, dir: t.TempDir()}
	var calls []string
	b.client = &http.Client{Transport: transport(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.Path)
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(req.URL.Path, "sendMessage") && (payload["reply_markup"] == nil || payload["protect_content"] != true) {
			t.Fatal(payload)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":true}`))}, nil
	})}
	var u update
	if err := json.Unmarshal([]byte(`{"callback_query":{"id":"1","data":"set","from":{"id":42},"message":{"chat":{"id":42,"type":"private"}}}}`), &u); err != nil {
		t.Fatal(err)
	}
	q := u.Callback
	q.From.ID = 41
	b.process(t.Context(), u)
	q.From.ID = 42
	q.Message.Chat.Type = "group"
	b.process(t.Context(), u)
	q.Message.Chat.Type = "private"
	q.Message.Chat.ID = 41
	b.process(t.Context(), u)
	q.Message.Chat.ID = 42
	q.Message.Forward = json.RawMessage(`{}`)
	b.process(t.Context(), u)
	b.process(t.Context(), update{Message: q.Message})
	if len(calls) != 0 || len(b.pending) != 0 {
		t.Fatal("unauthorized action")
	}
	q.Message.Forward = nil
	b.process(t.Context(), u)
	if len(calls) != 2 || !strings.HasSuffix(calls[0], "answerCallbackQuery") || !strings.HasSuffix(calls[1], "sendMessage") {
		t.Fatal(calls)
	}
}
