package providers

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"text/template"
	"time"

	"slate/internal/config"
)

// PHP manages per-site PHP-FPM pools. Each site runs in its own pool as its own
// system user, listening on a dedicated socket that the site's nginx vhost points at.
type PHP struct {
	dev bool
}

// NewPHP builds the PHP provider.
func NewPHP(cfg config.Config) *PHP { return &PHP{dev: cfg.Dev} }

// PHPSocket is the FPM socket path for a (version, user) pair. The nginx vhost
// template builds the identical path, so the two always line up.
func PHPSocket(version, user string) string {
	return fmt.Sprintf("/run/php/php%s-fpm-%s.sock", version, user)
}

var poolTmpl = template.Must(template.New("pool").Parse(`[{{.User}}]
user = {{.User}}
group = {{.User}}
listen = {{.Socket}}
listen.owner = www-data
listen.group = www-data
listen.mode = 0660
pm = ondemand
pm.max_children = 10
pm.process_idle_timeout = 30s
pm.max_requests = 500
chdir = /
`))

type poolData struct{ User, Socket string }

// WritePool creates/updates a site's FPM pool for the given PHP version and reloads FPM.
func (p *PHP) WritePool(user, version string) error {
	socket := PHPSocket(version, user)
	poolDir := filepath.Join("/etc/php", version, "fpm", "pool.d")
	conf := filepath.Join(poolDir, user+".conf")

	if p.dev {
		log.Printf("[dev] would write FPM pool %s (socket %s)", conf, socket)
		return nil
	}
	if _, err := os.Stat(poolDir); err != nil {
		return fmt.Errorf("PHP %s is not installed on this server", version)
	}
	var buf bytes.Buffer
	if err := poolTmpl.Execute(&buf, poolData{User: user, Socket: socket}); err != nil {
		return err
	}
	if err := os.WriteFile(conf, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := p.reload(version); err != nil {
		return err
	}
	// ondemand pools create their socket on reload; wait briefly so the site is
	// actually serving by the time we report success (avoids a create→visit race).
	for i := 0; i < 30; i++ {
		if _, err := os.Stat(socket); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// RemovePool deletes a site's pool for a version and reloads FPM.
func (p *PHP) RemovePool(user, version string) error {
	conf := filepath.Join("/etc/php", version, "fpm", "pool.d", user+".conf")
	if p.dev {
		log.Printf("[dev] would remove FPM pool %s", conf)
		return nil
	}
	if _, err := os.Stat(conf); err != nil {
		return nil
	}
	_ = os.Remove(conf)
	return p.reload(version)
}

func (p *PHP) reload(version string) error {
	svc := "php" + version + "-fpm"
	if out, err := exec.Command("systemctl", "reload", svc).CombinedOutput(); err != nil {
		if out2, err2 := exec.Command("systemctl", "restart", svc).CombinedOutput(); err2 != nil {
			return fmt.Errorf("%s reload failed: %s / restart: %s", svc, out, out2)
		}
	}
	return nil
}
