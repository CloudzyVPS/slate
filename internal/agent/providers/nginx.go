package providers

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"text/template"

	"slate/internal/config"
	"slate/internal/rpc"
)

// Nginx writes and enables virtual-host config files.
type Nginx struct {
	dev      bool
	availDir string
	enabDir  string
}

// NewNginx builds an Nginx provider. In dev it writes vhosts under the data dir
// and skips `nginx -t` / reload.
func NewNginx(cfg config.Config) *Nginx {
	if cfg.Dev {
		base := filepath.Join(cfg.DataDir, "nginx")
		return &Nginx{dev: true,
			availDir: filepath.Join(base, "sites-available"),
			enabDir:  filepath.Join(base, "sites-enabled")}
	}
	return &Nginx{dev: false,
		availDir: "/etc/nginx/sites-available",
		enabDir:  "/etc/nginx/sites-enabled"}
}

var vhostTmpl = template.Must(template.New("vhost").Parse(`server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}};
    root {{.DocRoot}};
    index index.php index.html index.htm;

    access_log /var/log/nginx/{{.Domain}}.access.log;
    error_log  /var/log/nginx/{{.Domain}}.error.log;

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }

    location ~ \.php$ {
        include snippets/fastcgi-php.conf;
        fastcgi_pass unix:/run/php/php{{.PHPVersion}}-fpm-{{.SystemUser}}.sock;
    }

    location ~ /\.(?!well-known).* { deny all; }
}
`))

var sslVhostTmpl = template.Must(template.New("vhost-ssl").Parse(`server {
    listen 80;
    listen [::]:80;
    server_name {{.Domain}};
    location ^~ /.well-known/acme-challenge/ { root {{.DocRoot}}; }
    location / { return 301 https://$host$request_uri; }
}
server {
    listen 443 ssl http2;
    listen [::]:443 ssl http2;
    server_name {{.Domain}};
    root {{.DocRoot}};
    index index.php index.html index.htm;

    ssl_certificate     /etc/letsencrypt/live/{{.Domain}}/fullchain.pem;
    ssl_certificate_key /etc/letsencrypt/live/{{.Domain}}/privkey.pem;
    ssl_protocols TLSv1.2 TLSv1.3;

    access_log /var/log/nginx/{{.Domain}}.access.log;
    error_log  /var/log/nginx/{{.Domain}}.error.log;

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }
    location ~ \.php$ {
        include snippets/fastcgi-php.conf;
        fastcgi_pass unix:/run/php/php{{.PHPVersion}}-fpm-{{.SystemUser}}.sock;
    }
    location ~ /\.(?!well-known).* { deny all; }
}
`))

// WriteVhost renders the server block (HTTP or HTTPS per req.SSL), enables it,
// and (in prod) tests + reloads nginx.
func (n *Nginx) WriteVhost(req rpc.CreateSiteReq) error {
	tmpl := vhostTmpl
	if req.SSL {
		tmpl = sslVhostTmpl
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, req); err != nil {
		return err
	}
	if err := os.MkdirAll(n.availDir, 0o755); err != nil {
		return err
	}
	confPath := filepath.Join(n.availDir, req.Domain+".conf")
	if err := os.WriteFile(confPath, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(n.enabDir, 0o755); err != nil {
		return err
	}
	link := filepath.Join(n.enabDir, req.Domain+".conf")
	_ = os.Remove(link)
	if err := os.Symlink(confPath, link); err != nil {
		return err
	}
	if n.dev {
		log.Printf("[dev] wrote nginx vhost %s (skipping nginx -t / reload)", confPath)
		return nil
	}
	if out, err := exec.Command("nginx", "-t").CombinedOutput(); err != nil {
		return fmt.Errorf("nginx -t failed: %s", out)
	}
	if out, err := exec.Command("systemctl", "reload", "nginx").CombinedOutput(); err != nil {
		return fmt.Errorf("nginx reload: %s", out)
	}
	return nil
}

// RemoveVhost disables and deletes a vhost.
func (n *Nginx) RemoveVhost(domain string) error {
	_ = os.Remove(filepath.Join(n.enabDir, domain+".conf"))
	_ = os.Remove(filepath.Join(n.availDir, domain+".conf"))
	if n.dev {
		return nil
	}
	_, _ = exec.Command("systemctl", "reload", "nginx").CombinedOutput()
	return nil
}
