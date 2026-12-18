package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/joho/godotenv"
)

type message struct {
	From struct{ ID int64 }
	Chat struct {
		ID   int64
		Type string
	}
	Text    string
	Forward json.RawMessage `json:"forward_origin"`
}

type callback struct {
	ID, Data string
	From     struct{ ID int64 }
	Message  message
}

type update struct {
	ID       int64 `json:"update_id"`
	Message  message
	Callback *callback `json:"callback_query"`
}

type bot struct {
	owner                     int64
	token, host, dir, managed string
	client                    *http.Client
	pbx                       func(context.Context, string) (string, error)
	language, languageFile    string
	pending                   []string
}

func main() {
	cfg, err := godotenv.Read(".local/bot.env")
	if err != nil {
		log.Fatal("Cannot load .local/bot.env")
	}
	owner, err := strconv.ParseInt(cfg["BOT_ADMIN_ID"], 10, 64)
	if err != nil || owner <= 0 || !regexp.MustCompile(`^[0-9]+:[A-Za-z0-9_-]+$`).MatchString(cfg["BOT_TOKEN"]) || net.ParseIP(cfg["SIP_HOST"]).To4() == nil {
		log.Fatal("Set BOT_ADMIN_ID, BOT_TOKEN and SIP_HOST (IPv4) in .local/bot.env")
	}
	b := bot{owner: owner, token: cfg["BOT_TOKEN"], host: cfg["SIP_HOST"], dir: "sessions", managed: ".local/pbx/managed", pbx: asterisk, client: &http.Client{Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	b.loadLanguage(os.Getenv("BOT_LANGUAGE_FILE"), cfg["BOT_LANGUAGE_FILE"])
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var offset int64
	for ctx.Err() == nil {
		updates, err := b.api(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 25, "allowed_updates": []string{"message", "callback_query"}, "limit": 10})
		if err != nil {
			log.Print("Bot API polling failed; check token and webhook settings")
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		for _, u := range updates {
			offset = u.ID + 1
			b.process(ctx, u)
		}
	}
}

func (b *bot) process(ctx context.Context, u update) {
	if b.owner <= 0 {
		return
	}
	var r reply
	if q := u.Callback; q != nil {
		if q.ID == "" || q.From.ID != b.owner || !b.private(q.Message) {
			return
		}
		if _, err := b.api(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": q.ID}); err != nil {
			log.Print("Could not acknowledge button")
		}
		if strings.HasPrefix(q.Data, "voice:") {
			r = b.chooseVoice(ctx, q.Data)
		} else {
			r = b.press(q.Data)
		}
	} else {
		m := u.Message
		if m.From.ID != b.owner || !b.private(m) || m.Text == "" {
			return
		}
		r = b.handle(ctx, m.Text)
	}
	for len(r.text) > 0 {
		n := min(len(r.text), 3900)
		if n < len(r.text) {
			if end := strings.LastIndexByte(r.text[:n], '\n'); end >= 0 {
				n = end + 1
			} else {
				for !utf8.RuneStart(r.text[n]) {
					n--
				}
			}
		}
		payload := map[string]any{"chat_id": b.owner, "text": r.text[:n], "protect_content": true, "disable_notification": true}
		if n == len(r.text) && len(r.rows) > 0 {
			payload["reply_markup"] = map[string]any{"inline_keyboard": r.rows}
		}
		if _, err := b.api(ctx, "sendMessage", payload); err != nil {
			log.Print("Bot reply not delivered; check managed accounts before retrying")
			break
		}
		r.text = r.text[n:]
	}
}
func (b *bot) private(m message) bool {
	return m.Chat.Type == "private" && m.Chat.ID == b.owner && len(m.Forward) == 0
}

func (b *bot) api(ctx context.Context, method string, payload any) ([]update, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	failed := errors.New("telegram bot API request failed")
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://api.telegram.org/bot"+b.token+"/"+method, bytes.NewReader(data))
	if err != nil {
		return nil, failed
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := b.client.Do(req)
	if err != nil {
		return nil, failed
	}
	defer func() { _ = resp.Body.Close() }()
	var envelope struct {
		OK     bool
		Result json.RawMessage
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&envelope) != nil || !envelope.OK {
		return nil, failed
	}
	var updates []update
	if method == "getUpdates" {
		err = json.Unmarshal(envelope.Result, &updates)
	}
	return updates, err
}
