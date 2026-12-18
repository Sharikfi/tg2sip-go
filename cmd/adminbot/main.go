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

	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
	"github.com/joho/godotenv"
)

const help = `Управление телефонией
/new 102 — создать SIP-аккаунт (102–199)
/set 101 701 @username — сохранить контакт
/list 101 — показать быстрый набор
/delete 101 701 — убрать контакт
101 — логин телефона, 701 — что набрать (666 или 700–799). Вместо @username можно указать Telegram ID или +номер.`

type update struct {
	ID      int64 `json:"update_id"`
	Message struct {
		From struct{ ID int64 }
		Chat struct {
			ID   int64
			Type string
		}
		Text    string
		Forward json.RawMessage `json:"forward_origin"`
	}
}

type bot struct {
	owner                     int64
	token, host, dir, managed string
	client                    *http.Client
	pbx                       func(context.Context, string) (string, error)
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var offset int64
	for ctx.Err() == nil {
		updates, err := b.api(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 25, "allowed_updates": []string{"message"}, "limit": 10})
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
			reply := b.handle(ctx, u)
			if reply == "" {
				continue
			}
			for len(reply) > 0 {
				n := min(len(reply), 3900)
				if n < len(reply) {
					n = strings.LastIndexByte(reply[:n], '\n') + 1
					if n == 0 {
						n = 3900
					}
				}
				if _, err = b.api(ctx, "sendMessage", map[string]any{"chat_id": owner, "text": reply[:n], "protect_content": true, "disable_notification": true}); err != nil {
					log.Print("Bot reply not delivered; check managed accounts before retrying")
					break
				}
				reply = reply[n:]
			}
		}
	}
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

var account = regexp.MustCompile(`^1[0-9]{2}$`)
var shortcut = regexp.MustCompile(`^(666|7[0-9]{2})$`)

func (b *bot) handle(ctx context.Context, u update) string {
	m := u.Message
	if b.owner <= 0 || m.From.ID != b.owner || m.Chat.Type != "private" || m.Chat.ID != b.owner || len(m.Forward) > 0 {
		return ""
	}
	a := strings.Fields(m.Text)
	if len(a) < 2 || !account.MatchString(a[1]) || a[1] == "100" {
		return help
	}
	if a[0] == "/new" && len(a) == 2 && a[1] != "101" {
		return b.create(ctx, a[1])
	}
	switch a[0] {
	case "/set", "/delete":
		if len(a) < 3 || !shortcut.MatchString(a[2]) {
			return help
		}
	case "/list":
	default:
		return help
	}
	if a[1] != "101" && !b.exists(ctx, a[1]) {
		return "Абонент не найден или АТС недоступна."
	}
	a[0] = strings.TrimPrefix(a[0], "/")
	var out strings.Builder
	if err := speeddial.Command(b.dir, a, &out); err != nil {
		return "Не удалось выполнить команду. Проверьте данные.\n" + help
	}
	if a[0] == "list" {
		if out.Len() == 0 {
			return "Справочник пуст."
		}
		return out.String()
	}
	if a[0] == "delete" {
		return "Запись удалена."
	}
	return "Сохранено. На телефоне " + a[1] + " наберите " + a[2] + "."
}
