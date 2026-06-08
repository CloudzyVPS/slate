package providers

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"slate/internal/config"
)

const (
	dovecotUsers = "/etc/dovecot/slate-users"
	postfixVmap  = "/etc/postfix/slate-vmailbox"
	postfixVdoms = "/etc/postfix/slate-vdomains"
	vmailBase    = "/var/vmail"
)

// Mail manages virtual mailboxes: a Dovecot passwd-file for auth/IMAP, a Postfix
// virtual map for delivery, and the on-disk Maildir.
type Mail struct{ dev bool }

// NewMail builds the Mail provider.
func NewMail(cfg config.Config) *Mail { return &Mail{dev: cfg.Dev} }

// CreateMailbox provisions (or updates) a virtual mailbox. address is user@domain.
func (m *Mail) CreateMailbox(address, password string) error {
	user, domain, ok := splitAddr(address)
	if !ok {
		return fmt.Errorf("invalid address")
	}
	if m.dev {
		log.Printf("[dev] would create mailbox %s", address)
		return nil
	}
	hashOut, err := exec.Command("doveadm", "pw", "-s", "SHA512-CRYPT", "-p", password).Output()
	if err != nil {
		return fmt.Errorf("doveadm pw: %v", err)
	}
	hash := strings.TrimSpace(string(hashOut))

	if err := upsertLine(dovecotUsers, address, address+":"+hash, 0o640); err != nil {
		return err
	}
	if err := upsertLine(postfixVmap, address, address+"\t"+domain+"/"+user+"/Maildir/", 0o644); err != nil {
		return err
	}
	if err := ensureLine(postfixVdoms, domain); err != nil {
		return err
	}
	if out, err := exec.Command("postmap", postfixVmap).CombinedOutput(); err != nil {
		return fmt.Errorf("postmap: %s", out)
	}
	maildir := filepath.Join(vmailBase, domain, user, "Maildir")
	for _, d := range []string{"cur", "new", "tmp"} {
		if err := os.MkdirAll(filepath.Join(maildir, d), 0o700); err != nil {
			return err
		}
	}
	_ = exec.Command("chown", "-R", "vmail:vmail", filepath.Join(vmailBase, domain)).Run()
	_ = exec.Command("systemctl", "reload", "postfix").Run()
	_ = exec.Command("systemctl", "reload", "dovecot").Run()
	return nil
}

// DeleteMailbox removes a virtual mailbox and its maildir.
func (m *Mail) DeleteMailbox(address string) error {
	user, domain, ok := splitAddr(address)
	if !ok {
		return fmt.Errorf("invalid address")
	}
	if m.dev {
		log.Printf("[dev] would delete mailbox %s", address)
		return nil
	}
	_ = removeLine(dovecotUsers, address)
	_ = removeLine(postfixVmap, address)
	_ = exec.Command("postmap", postfixVmap).Run()
	_ = os.RemoveAll(filepath.Join(vmailBase, domain, user))
	_ = exec.Command("systemctl", "reload", "postfix").Run()
	_ = exec.Command("systemctl", "reload", "dovecot").Run()
	return nil
}

func splitAddr(a string) (user, domain string, ok bool) {
	i := strings.LastIndex(a, "@")
	if i <= 0 || i == len(a)-1 {
		return "", "", false
	}
	return a[:i], a[i+1:], true
}

func firstField(s string) string {
	f := strings.FieldsFunc(strings.TrimSpace(s), func(r rune) bool { return r == ':' || r == ' ' || r == '\t' })
	if len(f) == 0 {
		return ""
	}
	return f[0]
}

// upsertLine replaces any line whose first field equals key with fullLine,
// creating the file with mode perm if absent. Owner/group of an existing file
// are preserved (truncate, not recreate).
func upsertLine(file, key, fullLine string, perm os.FileMode) error {
	existing, _ := os.ReadFile(file)
	var kept []string
	for _, ln := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(ln) == "" || firstField(ln) == key {
			continue
		}
		kept = append(kept, ln)
	}
	kept = append(kept, fullLine)
	return os.WriteFile(file, []byte(strings.Join(kept, "\n")+"\n"), perm)
}

func removeLine(file, key string) error {
	existing, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var kept []string
	for _, ln := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(ln) == "" || firstField(ln) == key {
			continue
		}
		kept = append(kept, ln)
	}
	return os.WriteFile(file, []byte(strings.Join(kept, "\n")+"\n"), 0o640)
}

func ensureLine(file, line string) error {
	existing, _ := os.ReadFile(file)
	for _, ln := range strings.Split(string(existing), "\n") {
		if strings.TrimSpace(ln) == line {
			return nil
		}
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line + "\n")
	return err
}
