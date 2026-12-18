package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/Sharikfi/tg2sip-go/internal/speeddial"
)

var account = regexp.MustCompile(`^1[0-9]{2}$`)
var shortcut = regexp.MustCompile(`^7[0-9]{2}$`)

type button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}
type reply struct {
	text string
	rows [][]button
}

func (b *bot) loadLanguage(env, configured string) {
	b.languageFile = cmp.Or(env, configured, ".local/language")
	data, err := os.ReadFile(b.languageFile) // #nosec G304 -- This local path is set by the service operator, not the chat.
	if err == nil && string(data) == "en" {
		b.language = "en"
	} else {
		b.language = "ru"
	}
}
func (b *bot) tr(ru, en string) string {
	if b.language == "en" {
		return en
	}
	return ru
}
func languages() reply {
	return reply{"Выберите язык / Choose a language", [][]button{{{"Русский", "ru"}, {"English", "en"}}}}
}
func (b *bot) menu(text string) reply {
	b.pending = nil
	return reply{text, [][]button{
		{{b.tr("Создать SIP-аккаунт", "Create SIP account"), "new"}, {b.tr("Мои контакты", "Speed dial list"), "list"}},
		{{b.tr("Добавить контакт", "Set shortcut"), "set"}, {b.tr("Удалить контакт", "Delete shortcut"), "delete"}},
		{{b.tr("Входящие звонки", "Incoming calls"), "inbound"}},
		{{b.tr("Язык автоответчика", "DND language"), "dnd"}},
		{{b.tr("Справка", "Help"), "help"}, {"Язык / Language", "language"}},
	}}
}
func (b *bot) help() string {
	return b.tr(`Управление телефонией
/inbound 101 102 - звонить обоим; /inbound reset - сброс
/new 102 - создать SIP-аккаунт (102-199)
/set 101 701 @username - сохранить контакт
/list 101 - показать быстрый набор
/delete 101 701 - убрать контакт
101 - логин телефона, 701 - что набрать (700-799). Вместо @username можно указать Telegram ID или +номер.`, `Phone management
/inbound 101 102 - ring both phones; /inbound reset - restore default
/new 102 - create a SIP account (102-199)
/set 101 701 @username - set a shortcut
/list 101 - list shortcuts
/delete 101 701 - remove a shortcut
101 is the SIP login, 701 is the number to dial (700-799). You can also use a Telegram ID or +phone instead of @username.`)
}

func (b *bot) press(data string) reply {
	switch data {
	case "language":
		b.pending = nil
		return languages()
	case "ru", "en":
		b.language = data
		if err := os.WriteFile(b.languageFile, []byte(data), 0600); err != nil {
			return b.menu(b.tr("Язык выбран, но не сохранён. Проверьте права доступа.", "Language selected but not saved. Check file permissions."))
		}
	case "inbound", "dnd", "new", "list", "set", "delete":
		b.pending = []string{data}
		return b.prompt("")
	case "back":
		if len(b.pending) > 1 {
			b.pending = b.pending[:len(b.pending)-1]
			return b.prompt("")
		}
	case "help":
		return b.menu(b.help())
	case "cancel", "menu":
	default:
		return reply{}
	}
	return b.menu(b.tr("Управление телефонией", "Phone management"))
}

func (b *bot) prompt(prefix string) reply {
	text := b.tr("Введите логин SIP (101-199).", "Enter the SIP login (101-199).")
	switch len(b.pending) {
	case 1:
		if b.pending[0] == "inbound" {
			current, err := speeddial.Inbound(b.dir)
			if err != nil {
				return b.menu(b.tr("Ошибка чтения маршрута.", "Cannot read inbound route."))
			}
			if current == "" {
				current = "config.yaml"
			}
			text = fmt.Sprintf(b.tr("Маршрут *: %s. Введите 102 или два номера через пробел: 101 102. Ответит первый, кто поднимет трубку. Для сброса введите reset.", "Route *: %s. Enter 102 or two extensions separated by a space: 101 102. First answer wins. Enter reset to restore the default."), current)
		}
		if b.pending[0] == "new" {
			text = b.tr("Введите новый номер SIP (102-199).", "Enter a new SIP number (102-199).")
		}
	case 2:
		text = b.tr("Введите короткий номер (700-799).", "Enter the shortcut (700-799).")
	case 3:
		text = b.tr("Введите @username, Telegram ID или номер с +.", "Enter @username, a Telegram ID or a phone number starting with +.")
	}
	return reply{prefix + text, [][]button{{{b.tr("Назад", "Back"), "back"}, {b.tr("Отмена", "Cancel"), "cancel"}}}}
}

func (b *bot) handle(ctx context.Context, text string) reply {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return reply{}
	}
	if fields[0] == "/inbound" && len(fields) > 1 {
		fields = []string{"/inbound", strings.Join(fields[1:], " ")}
	} else if len(b.pending) == 1 && b.pending[0] == "inbound" && !strings.HasPrefix(fields[0], "/") {
		fields = []string{strings.Join(fields, " ")}
	}
	if strings.HasPrefix(fields[0], "/") {
		b.pending = nil
		op := strings.TrimPrefix(fields[0], "/")
		if op == "start" {
			r := languages()
			r.text += b.tr("\nИли выберите, куда направлять входящие звонки: на один телефон или на два одновременно.", "\nOr choose whether incoming calls ring one phone or two at once.")
			r.rows = append(r.rows, []button{{b.tr("Входящие звонки", "Incoming calls"), "inbound"}})
			return r
		}
		if op == "language" {
			return languages()
		}
		if op == "menu" || op == "cancel" {
			return b.press(op)
		}
		if len(fields) == 1 && arguments(op) > 0 {
			return b.press(op)
		}
		fields[0] = op
		if len(fields) != arguments(op)+1 || arguments(op) == 0 {
			return b.menu(b.help())
		}
		for i := 1; i < len(fields); i++ {
			if !validInput(op, i, fields[i]) {
				return b.menu(b.help())
			}
		}
		return b.submit(ctx, fields)
	}
	if len(b.pending) == 0 {
		return b.menu(b.help())
	}
	op := b.pending[0]
	if len(b.pending) == 2 && (op == "new" || op == "dnd") {
		return b.submit(ctx, b.pending)
	}
	if len(fields) != 1 || !validInput(op, len(b.pending), fields[0]) {
		return b.prompt(b.tr("Проверьте значение. ", "Invalid input. "))
	}
	b.pending = append(b.pending, fields[0])
	if len(b.pending) <= arguments(op) {
		return b.prompt("")
	}
	return b.submit(ctx, b.pending)
}

func arguments(op string) int {
	switch op {
	case "inbound", "dnd", "new", "list":
		return 1
	case "delete":
		return 2
	case "set":
		return 3
	}
	return 0
}
func validInput(op string, index int, value string) bool {
	switch index {
	case 1:
		if op == "inbound" {
			return value == "reset" || speeddial.ValidInbound(value)
		}
		return account.MatchString(value) && value != "100" && (op != "new" || value != "101")
	case 2:
		return shortcut.MatchString(value)
	case 3:
		return speeddial.ValidateTarget(value)
	}
	return false
}

func (b *bot) execute(ctx context.Context, a []string) string {
	if a[0] == "inbound" {
		for _, number := range strings.Fields(a[1]) {
			if number != "reset" && number != "101" && !b.exists(ctx, number) {
				return b.tr("Абонент не найден или АТС недоступна.", "Account not found or PBX unavailable.")
			}
		}
		if err := speeddial.SetInbound(b.dir, a[1]); err != nil {
			return b.tr("Не удалось сохранить маршрут.", "Could not save route.")
		}
		if a[1] == "reset" {
			return b.tr("Восстановлен маршрут из config.yaml.", "Restored the route from config.yaml.")
		}
		return fmt.Sprintf(b.tr("Сохранено: * → %s. Действует только для общего аккаунта при включённом правиле * в config.yaml.", "Saved: * → %s. Only applies to the shared account with * enabled in config.yaml."), a[1])
	}
	if a[1] != "101" && !b.exists(ctx, a[1]) {
		return b.tr("Абонент не найден или АТС недоступна.", "Account not found or PBX unavailable.")
	}
	var out strings.Builder
	if err := speeddial.Command(b.dir, a, &out); err != nil {
		return b.tr("Не удалось выполнить команду. Проверьте данные.", "Command failed. Check your input.")
	}
	if a[0] == "list" {
		if out.Len() == 0 {
			return b.tr("Справочник пуст.", "No shortcuts saved.")
		}
		return out.String()
	}
	if a[0] == "delete" {
		return b.tr("Запись удалена.", "Shortcut deleted.")
	}
	return fmt.Sprintf(b.tr("Сохранено. На телефоне %s наберите %s.", "Saved. On phone %s dial %s."), a[1], a[2])
}
