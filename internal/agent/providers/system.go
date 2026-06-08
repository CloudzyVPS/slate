// Package providers implements the actual host mutations the root agent performs.
// Each provider shells out with explicit argument vectors (never `sh -c`), so no
// caller-supplied string is ever interpreted by a shell.
package providers

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"

	"slate/internal/config"
)

// System manages Unix users and document roots.
type System struct {
	dev bool
}

// NewSystem builds a System provider. In dev mode it simulates host changes.
func NewSystem(cfg config.Config) *System { return &System{dev: cfg.Dev} }

// CreateUser creates a locked system user with the given home directory.
// It is idempotent: an already-existing user is treated as success.
func (s *System) CreateUser(name, home string) error {
	if s.dev {
		log.Printf("[dev] would run: useradd -m -d %s -s /usr/sbin/nologin %s", home, name)
		return nil
	}
	out, err := exec.Command("useradd", "-m", "-d", home, "-s", "/usr/sbin/nologin", name).CombinedOutput()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 9 {
			return nil // exit 9 = user already exists
		}
		return fmt.Errorf("useradd: %v: %s", err, out)
	}
	return nil
}

// MakeDocRoot ensures the document root exists, contains a default landing page,
// and is owned by the site user.
func (s *System) MakeDocRoot(docRoot, owner string) error {
	if err := os.MkdirAll(docRoot, 0o755); err != nil {
		return err
	}
	if err := writeDefaultIndex(docRoot); err != nil {
		return err
	}
	// `useradd -m` creates the site home as 0750 on Ubuntu, which blocks the web
	// server (www-data) from traversing into the docroot. Make the home
	// traversable-but-not-listable (0711) and the public docroot readable (0755).
	home := filepath.Dir(docRoot)
	if err := os.Chmod(home, 0o711); err != nil {
		return err
	}
	if err := os.Chmod(docRoot, 0o755); err != nil {
		return err
	}
	if s.dev {
		log.Printf("[dev] created docroot %s with default index (would chown to %s)", docRoot, owner)
		return nil
	}
	if out, err := exec.Command("chown", "-R", owner+":"+owner, docRoot).CombinedOutput(); err != nil {
		return fmt.Errorf("chown: %v: %s", err, out)
	}
	return nil
}

// writeDefaultIndex drops a placeholder landing page if the docroot has no index yet.
func writeDefaultIndex(docRoot string) error {
	idx := filepath.Join(docRoot, "index.html")
	if _, err := os.Stat(idx); err == nil {
		return nil // never clobber an existing site
	}
	return os.WriteFile(idx, []byte(defaultIndexHTML), 0o644)
}

const defaultIndexHTML = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Site ready</title>
<style>
  body{margin:0;height:100vh;display:grid;place-items:center;background:#f6f7f9;
    font:16px/1.5 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,sans-serif;color:#1c2230}
  .card{background:#fff;border:1px solid #e6e9ef;border-radius:12px;padding:40px 48px;text-align:center;max-width:440px}
  h1{margin:0 0 8px;font-size:22px}
  p{margin:0;color:#6b7686}
  .dot{color:#1f9d57}
</style>
</head>
<body>
  <div class="card">
    <h1>Your site is ready <span class="dot">&#9679;</span></h1>
    <p>Provisioned by Slate. Upload your files to this document root to get started.</p>
  </div>
</body>
</html>
`

// DeleteUser removes a system user and its home directory.
func (s *System) DeleteUser(name string) error {
	if s.dev {
		log.Printf("[dev] would run: userdel -r %s", name)
		return nil
	}
	if out, err := exec.Command("userdel", "-r", name).CombinedOutput(); err != nil {
		return fmt.Errorf("userdel: %v: %s", err, out)
	}
	return nil
}
