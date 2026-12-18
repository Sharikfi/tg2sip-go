package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

func asterisk(ctx context.Context, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "exec", "tg2sip-local-pbx-1", "asterisk", "-rx", command).Output() // #nosec G204 -- Only fixed PJSIP commands with validated three-digit endpoint names.
	return string(out), err
}

func (b *bot) exists(ctx context.Context, id string) bool {
	out, err := b.pbx(ctx, "pjsip show endpoint "+id)
	return err == nil && strings.Contains(out, "Endpoint:") && strings.Contains(out, "managed-"+id)
}

const endpoint = `[%[1]s]
type=endpoint
context=atcom
media_address=%[2]s
disallow=all
allow=alaw,ulaw
auth=managed-%[1]s
aors=%[1]s
direct_media=no
rtp_symmetric=yes
force_rport=yes
rewrite_contact=yes

[managed-%[1]s]
type=auth
auth_type=userpass
username=%[1]s
password=%[3]s

[%[1]s]
type=aor
max_contacts=1
remove_existing=yes
`

func (b *bot) create(ctx context.Context, id string) string {
	const failed = "Не удалось создать абонента. Проверьте Docker и подключение каталога managed."
	out, err := b.pbx(ctx, "pjsip show endpoint "+id)
	if err != nil {
		return failed
	}
	if strings.TrimSpace(out) != "Unable to find object "+id+"." {
		return "Номер занят или АТС не подтвердила его доступность."
	}
	root, err := os.OpenRoot(b.managed)
	if err != nil {
		return failed
	}
	defer func() { _ = root.Close() }()
	name := id + ".conf"
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return failed
	}
	password := rand.Text()
	_, err = fmt.Fprintf(file, endpoint, id, b.host, password)
	if errors.Join(err, file.Close()) != nil {
		_ = root.Remove(name)
		return failed
	}
	if _, err = b.pbx(ctx, "pjsip reload"); err != nil || !b.exists(ctx, id) {
		if root.Remove(name) != nil {
			return "Проверьте файл абонента вручную: откат не выполнен."
		}
		_, _ = b.pbx(ctx, "pjsip reload")
		return failed
	}
	return fmt.Sprintf("SIP-аккаунт %s создан.\nСервер: %s\nПорт: 5060, UDP\nЛогин и ID авторизации: %s\nПароль: %s\nРегистрация: включить\nКодек: PCMA или PCMU\nПосле настройки удалите это сообщение.\nБыстрый набор: /set %s 701 @username", id, b.host, id, password, id)
}
