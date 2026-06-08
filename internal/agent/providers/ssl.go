package providers

import (
	"fmt"
	"log"
	"os/exec"

	"slate/internal/config"
)

// SSL issues Let's Encrypt certificates via certbot's webroot method. The site's
// nginx vhost already serves /.well-known/, so no nginx downtime is needed; the
// --deploy-hook reloads nginx on issuance and on every future auto-renewal.
type SSL struct{ dev bool }

// NewSSL builds the SSL provider.
func NewSSL(cfg config.Config) *SSL { return &SSL{dev: cfg.Dev} }

// Issue obtains/renews a certificate for domain, serving the ACME challenge from webroot.
func (s *SSL) Issue(domain, webroot, email string) error {
	if s.dev {
		log.Printf("[dev] would issue Let's Encrypt cert for %s (webroot %s)", domain, webroot)
		return nil
	}
	out, err := exec.Command("certbot", "certonly", "--webroot", "-w", webroot,
		"-d", domain, "--non-interactive", "--agree-tos", "-m", email,
		"--no-eff-email", "--keep-until-expiring",
		"--deploy-hook", "systemctl reload nginx").CombinedOutput()
	if err != nil {
		return fmt.Errorf("certbot: %s", out)
	}
	return nil
}
