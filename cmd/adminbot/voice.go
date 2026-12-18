package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"strings"
)

func (b *bot) submit(ctx context.Context, a []string) reply {
	if a[0] != "new" && a[0] != "dnd" {
		return b.menu(b.execute(ctx, a))
	}
	id := a[1]
	text := fmt.Sprintf(b.tr("Язык автоответчика DND для %s?", "DND announcement language for %s?"), id)
	if a[0] == "dnd" {
		if id != "101" && !b.exists(ctx, id) {
			return b.menu(b.tr("Абонент не найден или АТС недоступна.", "Account not found or PBX unavailable."))
		}
		root, err := os.OpenRoot(b.managed)
		if err != nil {
			return b.menu(b.tr("Ошибка чтения настроек.", "Cannot read settings."))
		}
		defer func() { _ = root.Close() }()
		v, err := root.ReadFile(id + ".dnd")
		if errors.Is(err, os.ErrNotExist) {
			v = []byte("both")
		} else if err != nil {
			return b.menu(b.tr("Ошибка чтения настроек.", "Cannot read settings."))
		}
		text += b.tr(" Сейчас: ", " Current: ") + voiceLabel(string(v))
	}
	b.pending = []string{a[0], id}
	prefix := "voice:" + a[0] + ":" + id + ":"
	return reply{text, [][]button{
		{{"Русский", prefix + "ru"}, {"English", prefix + "en"}},
		{{"Русский + English", prefix + "both"}},
		{{b.tr("Назад", "Back"), "back"}, {b.tr("Отмена", "Cancel"), "cancel"}},
	}}
}

func voiceLabel(lang string) string {
	return map[string]string{"ru": "Русский", "en": "English", "both": "Русский + English"}[lang]
}

func (b *bot) chooseVoice(ctx context.Context, data string) reply {
	parts := strings.Split(data, ":")
	if len(parts) != 4 || len(b.pending) != 2 || parts[1] != b.pending[0] || parts[2] != b.pending[1] ||
		(parts[1] != "new" && parts[1] != "dnd") || !validInput(parts[1], 1, parts[2]) || voiceLabel(parts[3]) == "" {
		return reply{text: b.tr("Кнопка устарела. Откройте /menu.", "Button expired. Open /menu.")}
	}
	id, lang := parts[2], parts[3]
	if parts[1] == "new" {
		return b.menu(b.create(ctx, id, lang))
	}
	root, err := os.OpenRoot(b.managed)
	if err == nil {
		defer func() { _ = root.Close() }()
		err = saveVoice(root, id, lang)
	}
	if err != nil {
		return b.menu(b.tr("Не удалось сохранить язык.", "Could not save language."))
	}
	return b.menu(fmt.Sprintf("DND %s: %s", id, voiceLabel(lang)))
}

func saveVoice(root *os.Root, id, lang string) error {
	name := ".voice-" + rand.Text()
	if err := root.WriteFile(name, []byte(lang), 0600); err != nil {
		return err
	}
	defer func() { _ = root.Remove(name) }()
	return root.Rename(name, id+".dnd")
}
