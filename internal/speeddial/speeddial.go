package speeddial

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"
)

var accountRE = regexp.MustCompile(`^[0-9]{1,32}$`)
var numberRE = regexp.MustCompile(`^[0-9]{1,4}$`)
var targetRE = regexp.MustCompile(`^([1-9][0-9]{0,14}|\+[1-9][0-9]{4,14}|@[a-zA-Z][a-zA-Z0-9_]{0,31})$`)

func ValidateTarget(target string) bool { return targetRE.MatchString(target) }

func validNumber(number string) bool { return number != "8000" && numberRE.MatchString(number) }

func openBook(dir, account string, create bool) (*os.Root, error) {
	if !accountRE.MatchString(account) {
		return nil, errors.New("SIP account must contain 1-32 digits")
	}
	return openDirectory(dir, create)
}

func openDirectory(dir string, create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if create {
		if err := root.Mkdir("speeddial", 0700); err != nil && !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
	}
	info, err := root.Lstat("speeddial")
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("invalid speed dial directory")
	}
	return root.OpenRoot("speeddial")
}

const inboundFile = ".inbound"

var inboundNumber = regexp.MustCompile(`^1(0[1-9]|[1-9][0-9])$`)

func ValidInbound(v string) bool {
	first, second, pair := strings.Cut(v, " ")
	return inboundNumber.MatchString(first) && (!pair || (first != second && inboundNumber.MatchString(second)))
}

func Inbound(dir string) (string, error) {
	book, err := openDirectory(dir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = book.Close() }()
	v, err := readEntry(book, inboundFile)
	if err == nil && v != "" && !ValidInbound(v) {
		return "", errors.New("invalid inbound extension")
	}
	return v, err
}

func SetInbound(dir, number string) error {
	if number != "reset" && !ValidInbound(number) {
		return errors.New("invalid inbound extension")
	}
	book, err := openDirectory(dir, true)
	if err != nil {
		return err
	}
	defer func() { _ = book.Close() }()
	if number == "reset" {
		err = book.Remove(inboundFile)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	return save(book, inboundFile, number)
}

func Lookup(dir, account, number string) (string, error) {
	if !validNumber(number) {
		return "", errors.New("expected 1-4 digits; 8000 is reserved")
	}
	book, err := openBook(dir, account, false)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = book.Close() }()
	return readEntry(book, account+"-"+number)
}

func readEntry(book *os.Root, name string) (string, error) {
	info, err := book.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > 33 {
		return "", errors.New("invalid speed dial entry")
	}
	data, err := book.ReadFile(name)
	if err != nil {
		return "", err
	}
	if name != inboundFile && !ValidateTarget(string(data)) {
		return "", errors.New("invalid speed dial target")
	}
	return string(data), nil
}

func save(book *os.Root, name, target string) error {
	tmp := ".tmp-" + rand.Text()
	f, err := book.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = book.Remove(tmp) }()
	if _, err = f.WriteString(target); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return book.Rename(tmp, name)
}

func list(book *os.Root, account string, out io.Writer) error {
	entries, err := fs.ReadDir(book.FS(), ".")
	if err != nil {
		return err
	}
	for _, entry := range entries {
		number, ok := strings.CutPrefix(entry.Name(), account+"-")
		if !ok || !validNumber(number) {
			continue
		}
		target, err := readEntry(book, entry.Name())
		if err != nil {
			return err
		}
		if target != "" {
			if _, err := fmt.Fprintf(out, "%s\t%s\n", number, target); err != nil {
				return err
			}
		}
	}
	return nil
}

func Command(dir string, args []string, out io.Writer) error {
	const usage = "usage: tg2sip dial set ACCOUNT NUMBER TARGET | list ACCOUNT | delete ACCOUNT NUMBER"
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		_, err := fmt.Fprintln(out, usage)
		return err
	}
	if len(args) < 2 || len(args) != map[string]int{"set": 4, "list": 2, "delete": 3}[args[0]] {
		return errors.New(usage)
	}
	op, account := args[0], args[1]
	if op != "list" && !validNumber(args[2]) {
		return errors.New("expected 1-4 digits; 8000 is reserved")
	}
	if op == "set" && !ValidateTarget(args[3]) {
		return errors.New("expected Telegram user ID, @username or +phone")
	}
	book, err := openBook(dir, account, op == "set")
	if op == "list" && errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = book.Close() }()
	if op == "list" {
		return list(book, account, out)
	}
	name := account + "-" + args[2]
	if op == "delete" {
		return book.Remove(name)
	}
	return save(book, name, args[3])
}
