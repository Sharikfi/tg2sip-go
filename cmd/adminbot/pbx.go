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
	out, err := exec.CommandContext(ctx, "/usr/sbin/asterisk", "-rx", command).Output() // #nosec G204 -- Only fixed PJSIP commands with validated three-digit endpoint names.
	return string(out), err
}

func (b *bot) exists(ctx context.Context, id string) bool {
	out, err := b.pbx(ctx, "pjsip show endpoint "+id)
	return err == nil && strings.Contains(out, "Endpoint:") && strings.Contains(out, "managed-"+id)
}

const endpoint = `[%[1]s]
type=endpoint
context=atcom
rtp_timeout=8
mailboxes=%[1]s@tgvm
voicemail_extension=8001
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

func (b *bot) create(ctx context.Context, id, lang string) string {
	failed := b.tr("Не удалось создать абонента. Проверьте АТС и каталог managed.", "Could not create the account. Check the PBX and managed directory.")
	out, err := b.pbx(ctx, "pjsip show endpoint "+id)
	if err != nil {
		return failed
	}
	if strings.TrimSpace(out) != "Unable to find object "+id+"." {
		return b.tr("Номер занят или АТС не подтвердила его доступность.", "Number in use or PBX could not verify availability.")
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
	if _, err = b.pbx(ctx, "pjsip reload"); err != nil || !b.exists(ctx, id) || saveVoice(root, id, lang) != nil {
		if root.Remove(name) != nil {
			return b.tr("Проверьте файл абонента вручную: откат не выполнен.", "Check the account file manually: rollback failed.")
		}
		_, _ = b.pbx(ctx, "pjsip reload")
		return failed
	}
	return fmt.Sprintf(b.tr("SIP-аккаунт %s создан.\nСервер: %s\nПорт: 5060, UDP\nЛогин и ID авторизации: %s\nПароль: %s\nРегистрация: включить\nКодек: PCMA или PCMU\nПосле настройки удалите это сообщение.\nБыстрый набор: /set %s 701 @username", "SIP account %s created.\nServer: %s\nPort: 5060, UDP\nLogin and authentication ID: %s\nPassword: %s\nRegistration: enabled\nCodec: PCMA or PCMU\nDelete this message after setup.\nSpeed dial: /set %s 701 @username"), id, b.host, id, password, id)
}
