package providers

import (
	"bytes"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/template"
	"time"

	"slate/internal/config"
)

// DNS manages authoritative BIND9 zones. The whole zone file is regenerated from
// the panel's records on every change, so the on-disk state always matches the DB.
type DNS struct {
	dev      bool
	zonesDir string
	confFile string // included from named.conf.local; one zone declaration per line
}

// NewDNS builds the DNS provider.
func NewDNS(cfg config.Config) *DNS {
	if cfg.Dev {
		base := filepath.Join(cfg.DataDir, "bind")
		return &DNS{dev: true, zonesDir: filepath.Join(base, "zones"), confFile: filepath.Join(base, "named.conf.slate")}
	}
	return &DNS{dev: false, zonesDir: "/etc/bind/zones", confFile: "/etc/bind/named.conf.slate"}
}

// ZoneRecord is a record to render into a zone file.
type ZoneRecord struct {
	Name    string
	Type    string
	Content string
	TTL     int
	Prio    int
}

type zoneData struct {
	Domain  string
	Serial  int64
	NSIP    string
	Records []ZoneRecord
}

var zoneTmpl = template.Must(template.New("zone").Parse(`$TTL 3600
@   IN  SOA ns1.{{.Domain}}. admin.{{.Domain}}. (
        {{.Serial}} 7200 3600 1209600 3600 )
@       IN  NS      ns1.{{.Domain}}.
ns1     IN  A       {{.NSIP}}
{{range .Records}}{{.Name}}	{{.TTL}}	IN	{{.Type}}	{{if eq .Type "MX"}}{{.Prio}} {{end}}{{if eq .Type "TXT"}}"{{.Content}}"{{else}}{{.Content}}{{end}}
{{end}}`))

// outboundIP returns the server's primary IP (the source used to reach the
// internet). Used as glue for the zone's own ns1 record.
func outboundIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:53")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	return conn.LocalAddr().(*net.UDPAddr).IP.String()
}

// WriteZone (re)generates a zone file from records, ensures it is declared, and reloads BIND.
func (d *DNS) WriteZone(domain string, records []ZoneRecord) error {
	var buf bytes.Buffer
	if err := zoneTmpl.Execute(&buf, zoneData{Domain: domain, Serial: time.Now().Unix(), NSIP: outboundIP(), Records: records}); err != nil {
		return err
	}
	if err := os.MkdirAll(d.zonesDir, 0o755); err != nil {
		return err
	}
	zoneFile := filepath.Join(d.zonesDir, "db."+domain)
	if err := os.WriteFile(zoneFile, buf.Bytes(), 0o644); err != nil {
		return err
	}
	if d.dev {
		log.Printf("[dev] wrote zone %s (%d records)", zoneFile, len(records))
		return nil
	}
	if err := d.ensureDeclared(domain, zoneFile); err != nil {
		return err
	}
	return d.reload()
}

func (d *DNS) ensureDeclared(domain, zoneFile string) error {
	existing, _ := os.ReadFile(d.confFile)
	if strings.Contains(string(existing), fmt.Sprintf("zone \"%s\"", domain)) {
		return nil
	}
	line := fmt.Sprintf("zone \"%s\" { type master; file \"%s\"; };\n", domain, zoneFile)
	f, err := os.OpenFile(d.confFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(line)
	return err
}

// RemoveZone deletes a zone file and its declaration, then reloads BIND.
func (d *DNS) RemoveZone(domain string) error {
	_ = os.Remove(filepath.Join(d.zonesDir, "db."+domain))
	if d.dev {
		return nil
	}
	if existing, err := os.ReadFile(d.confFile); err == nil {
		var kept []string
		for _, ln := range strings.Split(string(existing), "\n") {
			if strings.TrimSpace(ln) != "" && !strings.Contains(ln, fmt.Sprintf("zone \"%s\"", domain)) {
				kept = append(kept, ln)
			}
		}
		_ = os.WriteFile(d.confFile, []byte(strings.Join(kept, "\n")+"\n"), 0o644)
	}
	return d.reload()
}

func (d *DNS) reload() error {
	if _, err := exec.Command("rndc", "reload").CombinedOutput(); err == nil {
		return nil
	}
	for _, svc := range []string{"named", "bind9"} {
		if out, err := exec.Command("systemctl", "reload", svc).CombinedOutput(); err == nil {
			_ = out
			return nil
		}
	}
	return fmt.Errorf("could not reload BIND")
}
