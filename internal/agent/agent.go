// Package agent is the privileged half of Slate. It runs as root, listens only
// on a root-owned Unix socket, and exposes a fixed set of typed operations.
// There is no "run arbitrary command" path; every request is re-validated here
// because this process is the security boundary.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"slate/internal/agent/providers"
	"slate/internal/config"
	"slate/internal/rpc"
)

// Agent dispatches RPC operations to the host providers.
type Agent struct {
	cfg    config.Config
	nginx  *providers.Nginx
	system *providers.System
	php    *providers.PHP
	mysql  *providers.MySQL
	files  *providers.Files
	ssl    *providers.SSL
	dns    *providers.DNS
	mail   *providers.Mail
}

// New constructs an Agent with its providers.
func New(cfg config.Config) *Agent {
	return &Agent{
		cfg:    cfg,
		nginx:  providers.NewNginx(cfg),
		system: providers.NewSystem(cfg),
		php:    providers.NewPHP(cfg),
		mysql:  providers.NewMySQL(cfg),
		files:  providers.NewFiles(cfg),
		ssl:    providers.NewSSL(cfg),
		dns:    providers.NewDNS(cfg),
		mail:   providers.NewMail(cfg),
	}
}

// Run binds the Unix socket and serves RPC until ctx is cancelled.
func (a *Agent) Run(ctx context.Context) error {
	socket := a.cfg.AgentSocket
	if err := os.MkdirAll(filepath.Dir(socket), 0o750); err != nil {
		return err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ln, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	defer ln.Close()
	// Restrict the socket to owner+group; the web user joins the slate group in prod.
	if err := os.Chmod(socket, 0o660); err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("POST /rpc", a.handleRPC)
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}

	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (a *Agent) handleRPC(w http.ResponseWriter, r *http.Request) {
	var req rpc.Request
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad request"})
		return
	}
	switch req.Op {
	case rpc.OpPing:
		writeResp(w, rpc.Response{OK: true})
	case rpc.OpCreateSite:
		a.handleCreateSite(w, req.Data)
	case rpc.OpDeleteSite:
		a.handleDeleteSite(w, req.Data)
	case rpc.OpSetPHP:
		a.handleSetPHP(w, req.Data)
	case rpc.OpCreateDB:
		a.handleCreateDB(w, req.Data)
	case rpc.OpDropDB:
		a.handleDropDB(w, req.Data)
	case rpc.OpFileList:
		a.handleFileList(w, req.Data)
	case rpc.OpFileRead:
		a.handleFileRead(w, req.Data)
	case rpc.OpFileWrite:
		a.handleFileWrite(w, req.Data)
	case rpc.OpFileMkdir:
		a.handleFileMkdir(w, req.Data)
	case rpc.OpFileDelete:
		a.handleFileDelete(w, req.Data)
	case rpc.OpFileUpload:
		a.handleFileUpload(w, req.Data)
	case rpc.OpEnableSSL:
		a.handleEnableSSL(w, req.Data)
	case rpc.OpDNSApply:
		a.handleDNSApply(w, req.Data)
	case rpc.OpDNSRemove:
		a.handleDNSRemove(w, req.Data)
	case rpc.OpCreateMbox:
		a.handleCreateMbox(w, req.Data)
	case rpc.OpDropMbox:
		a.handleDropMbox(w, req.Data)
	default:
		writeResp(w, rpc.Response{OK: false, Error: fmt.Sprintf("unknown op %q", req.Op)})
	}
}

func (a *Agent) handleCreateSite(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.CreateSiteReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if err := validateSite(req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	if err := a.system.CreateUser(req.SystemUser, filepath.Dir(req.DocRoot)); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "create user: " + err.Error()})
		return
	}
	if err := a.system.MakeDocRoot(req.DocRoot, req.SystemUser); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "docroot: " + err.Error()})
		return
	}
	if err := a.php.WritePool(req.SystemUser, req.PHPVersion); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "php pool: " + err.Error()})
		return
	}
	if err := a.nginx.WriteVhost(req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "nginx: " + err.Error()})
		return
	}
	log.Printf("created site %s (user=%s root=%s php=%s)", req.Domain, req.SystemUser, req.DocRoot, req.PHPVersion)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleDeleteSite(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.DeleteSiteReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if !validDomain(req.Domain) || !validUser(req.SystemUser) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid domain or user"})
		return
	}
	_ = a.nginx.RemoveVhost(req.Domain)
	_ = a.system.DeleteUser(req.SystemUser)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleSetPHP(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.SetPHPReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if !validDomain(req.Domain) || !validUser(req.SystemUser) || !allowedPHP[req.NewVersion] {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if !strings.HasPrefix(req.DocRoot, "/") || strings.Contains(req.DocRoot, "..") {
		writeResp(w, rpc.Response{OK: false, Error: "invalid docroot"})
		return
	}
	if err := a.php.WritePool(req.SystemUser, req.NewVersion); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "php pool: " + err.Error()})
		return
	}
	if err := a.nginx.WriteVhost(rpc.CreateSiteReq{
		Domain: req.Domain, DocRoot: req.DocRoot, SystemUser: req.SystemUser, PHPVersion: req.NewVersion, SSL: req.SSL,
	}); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "nginx: " + err.Error()})
		return
	}
	if req.OldVersion != "" && req.OldVersion != req.NewVersion {
		_ = a.php.RemovePool(req.SystemUser, req.OldVersion)
	}
	log.Printf("set php for %s -> %s", req.Domain, req.NewVersion)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleEnableSSL(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.EnableSSLReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if !validDomain(req.Domain) || !validUser(req.SystemUser) || !allowedPHP[req.PHPVersion] || !strings.Contains(req.Email, "@") {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if !strings.HasPrefix(req.DocRoot, "/") || strings.Contains(req.DocRoot, "..") {
		writeResp(w, rpc.Response{OK: false, Error: "invalid docroot"})
		return
	}
	if err := a.ssl.Issue(req.Domain, req.DocRoot, req.Email); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	if err := a.nginx.WriteVhost(rpc.CreateSiteReq{
		Domain: req.Domain, DocRoot: req.DocRoot, SystemUser: req.SystemUser, PHPVersion: req.PHPVersion, SSL: true,
	}); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "nginx: " + err.Error()})
		return
	}
	log.Printf("enabled SSL for %s", req.Domain)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleCreateDB(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.CreateDBReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if !validDBName(req.Name) || !validDBName(req.User) || !validDBPass(req.Password) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid database name or user"})
		return
	}
	if err := a.mysql.CreateDatabase(req.Name, req.User, req.Password); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	log.Printf("created database %s (user %s)", req.Name, req.User)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleDropDB(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.DropDBReq
	if err := json.Unmarshal(data, &req); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: "bad payload"})
		return
	}
	if !validDBName(req.Name) || !validDBName(req.User) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid database name or user"})
		return
	}
	if err := a.mysql.DropDatabase(req.Name, req.User); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func writeResp(w http.ResponseWriter, r rpc.Response) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(r)
}

var reRecordName = regexp.MustCompile(`^[@*]$|^[a-zA-Z0-9_]([a-zA-Z0-9_-]*[a-zA-Z0-9_])?(\.[a-zA-Z0-9_]([a-zA-Z0-9_-]*[a-zA-Z0-9_])?)*$`)

func validRecordType(t string) bool {
	switch t {
	case "A", "AAAA", "CNAME", "MX", "TXT", "NS":
		return true
	}
	return false
}

func validRecordContent(c string) bool {
	return c != "" && len(c) <= 512 && !strings.ContainsAny(c, "\n\r;\"")
}

func (a *Agent) handleDNSApply(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.DNSApplyReq
	if err := json.Unmarshal(data, &req); err != nil || !validDomain(req.Domain) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	recs := make([]providers.ZoneRecord, 0, len(req.Records))
	for _, r := range req.Records {
		if !reRecordName.MatchString(r.Name) || !validRecordType(r.Type) || !validRecordContent(r.Content) {
			writeResp(w, rpc.Response{OK: false, Error: "invalid record: " + r.Name + " " + r.Type})
			return
		}
		ttl := r.TTL
		if ttl <= 0 {
			ttl = 3600
		}
		recs = append(recs, providers.ZoneRecord{Name: r.Name, Type: r.Type, Content: r.Content, TTL: ttl, Prio: r.Prio})
	}
	if err := a.dns.WriteZone(req.Domain, recs); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	log.Printf("applied DNS zone %s (%d records)", req.Domain, len(recs))
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleDNSRemove(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.DNSRemoveReq
	if err := json.Unmarshal(data, &req); err != nil || !validDomain(req.Domain) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if err := a.dns.RemoveZone(req.Domain); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func validEmail(a string) bool {
	i := strings.LastIndex(a, "@")
	if i <= 0 {
		return false
	}
	local, domain := a[:i], a[i+1:]
	if len(local) == 0 || len(local) > 64 {
		return false
	}
	for _, c := range local {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '.' || c == '_' || c == '-' || c == '+') {
			return false
		}
	}
	return validDomain(domain)
}

func (a *Agent) handleCreateMbox(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.CreateMboxReq
	if err := json.Unmarshal(data, &req); err != nil || !validEmail(req.Address) || len(req.Password) < 8 {
		writeResp(w, rpc.Response{OK: false, Error: "invalid address or password"})
		return
	}
	if err := a.mail.CreateMailbox(req.Address, req.Password); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	log.Printf("created mailbox %s", req.Address)
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleDropMbox(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.DropMboxReq
	if err := json.Unmarshal(data, &req); err != nil || !validEmail(req.Address) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid address"})
		return
	}
	if err := a.mail.DeleteMailbox(req.Address); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func writeData(w http.ResponseWriter, v any) {
	raw, err := json.Marshal(v)
	if err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true, Data: raw})
}

// ---- file manager handlers ----

func (a *Agent) wwwBase() string {
	if a.cfg.Dev {
		return filepath.Join(a.cfg.DataDir, "www")
	}
	return "/var/www"
}

// validDocRoot ensures the web only ever addresses real site docroots, never
// arbitrary host paths, even if the web process were compromised.
func (a *Agent) validDocRoot(docRoot string) bool {
	if strings.Contains(docRoot, "..") {
		return false
	}
	base := a.wwwBase()
	clean := filepath.Clean(docRoot)
	return clean == base || strings.HasPrefix(clean, base+string(os.PathSeparator))
}

func (a *Agent) handleFileList(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FilePathReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	entries, err := a.files.List(req.DocRoot, req.Path)
	if err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	dto := make([]rpc.FileEntryDTO, len(entries))
	for i, e := range entries {
		dto[i] = rpc.FileEntryDTO{Name: e.Name, IsDir: e.IsDir, Size: e.Size}
	}
	writeData(w, rpc.FileListResp{Entries: dto})
}

func (a *Agent) handleFileRead(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FilePathReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	content, err := a.files.Read(req.DocRoot, req.Path)
	if err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeData(w, rpc.FileReadResp{Content: content})
}

func (a *Agent) handleFileWrite(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FileWriteReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) || !validUser(req.Owner) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if err := a.files.Write(req.DocRoot, req.Path, req.Content, req.Owner); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleFileMkdir(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FileMkdirReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) || !validUser(req.Owner) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if err := a.files.Mkdir(req.DocRoot, req.Path, req.Owner); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleFileDelete(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FilePathReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if err := a.files.Delete(req.DocRoot, req.Path); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

func (a *Agent) handleFileUpload(w http.ResponseWriter, data json.RawMessage) {
	var req rpc.FileUploadReq
	if err := json.Unmarshal(data, &req); err != nil || !a.validDocRoot(req.DocRoot) || !validUser(req.Owner) {
		writeResp(w, rpc.Response{OK: false, Error: "invalid request"})
		return
	}
	if err := a.files.Upload(req.DocRoot, req.Path, req.ContentB64, req.Owner); err != nil {
		writeResp(w, rpc.Response{OK: false, Error: err.Error()})
		return
	}
	writeResp(w, rpc.Response{OK: true})
}

// ---- validation (the security boundary) ----

var (
	reDomain   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	reUser     = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,30}$`)
	allowedPHP = map[string]bool{"8.4": true, "8.3": true, "8.2": true, "8.1": true, "7.4": true}
)

func validDomain(d string) bool { return len(d) <= 253 && reDomain.MatchString(d) }
func validUser(u string) bool   { return reUser.MatchString(u) }

var reDBName = regexp.MustCompile(`^[a-zA-Z0-9_]{1,32}$`)

func validDBName(s string) bool { return reDBName.MatchString(s) }

func validDBPass(s string) bool {
	if len(s) < 8 || len(s) > 64 {
		return false
	}
	for _, c := range s {
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func validateSite(req rpc.CreateSiteReq) error {
	if !validDomain(req.Domain) {
		return errors.New("invalid domain")
	}
	if !validUser(req.SystemUser) {
		return errors.New("invalid system user")
	}
	if !allowedPHP[req.PHPVersion] {
		return errors.New("unsupported php version")
	}
	if !strings.HasPrefix(req.DocRoot, "/") || strings.Contains(req.DocRoot, "..") {
		return errors.New("invalid docroot")
	}
	return nil
}
