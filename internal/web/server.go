// Package web is the unprivileged half of Slate: the HTTP UI and API. It owns
// the database and sessions, and reaches the host only by calling the agent.
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"slate/internal/agent"
	"slate/internal/auth"
	"slate/internal/config"
	"slate/internal/rpc"
	"slate/internal/store"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

const (
	sessionCookie = "slate_session"
	sessionTTL    = 12 * time.Hour
)

// Server holds the dependencies shared by all handlers.
type Server struct {
	cfg     config.Config
	store   *store.Store
	agent   *agent.Client
	version string
	pages   map[string]*template.Template
}

// New builds the web server and parses templates.
func New(cfg config.Config, st *store.Store, ag *agent.Client, version string) *Server {
	s := &Server{cfg: cfg, store: st, agent: ag, version: version, pages: map[string]*template.Template{}}
	for _, name := range []string{"login", "setup", "dashboard", "sites", "site_new", "databases", "database_new", "files", "files_browse", "files_edit", "dns", "dns_new", "dns_zone", "email", "email_new", "settings"} {
		s.pages[name] = template.Must(template.ParseFS(templateFS,
			"templates/layout.html", "templates/icons.html", "templates/"+name+".html"))
	}
	return s
}

// Run serves HTTP until ctx is cancelled.
func (s *Server) Run(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.Handle("GET /static/", http.FileServerFS(staticFS))
	mux.HandleFunc("GET /setup", s.getSetup)
	mux.HandleFunc("POST /setup", s.postSetup)
	mux.HandleFunc("GET /login", s.getLogin)
	mux.HandleFunc("POST /login", s.postLogin)
	mux.HandleFunc("POST /logout", s.postLogout)
	mux.HandleFunc("GET /{$}", s.requireAuth(s.getDashboard))
	mux.HandleFunc("GET /sites", s.requireAuth(s.getSites))
	mux.HandleFunc("GET /sites/new", s.requireAuth(s.getNewSite))
	mux.HandleFunc("POST /sites", s.requireAuth(s.postCreateSite))
	mux.HandleFunc("POST /sites/php", s.requireAuth(s.postSetPHP))
	mux.HandleFunc("POST /sites/ssl", s.requireAuth(s.postEnableSSL))
	mux.HandleFunc("GET /databases", s.requireAuth(s.getDatabases))
	mux.HandleFunc("GET /databases/new", s.requireAuth(s.getNewDatabase))
	mux.HandleFunc("POST /databases", s.requireAuth(s.postCreateDatabase))
	mux.HandleFunc("POST /databases/delete", s.requireAuth(s.postDeleteDatabase))
	mux.HandleFunc("GET /files", s.requireAuth(s.getFiles))
	mux.HandleFunc("GET /files/browse", s.requireAuth(s.getBrowse))
	mux.HandleFunc("GET /files/edit", s.requireAuth(s.getEdit))
	mux.HandleFunc("POST /files/save", s.requireAuth(s.postSave))
	mux.HandleFunc("POST /files/mkdir", s.requireAuth(s.postMkdir))
	mux.HandleFunc("POST /files/delete", s.requireAuth(s.postFileDelete))
	mux.HandleFunc("POST /files/upload", s.requireAuth(s.postUpload))
	mux.HandleFunc("GET /dns", s.requireAuth(s.getDNS))
	mux.HandleFunc("GET /dns/new", s.requireAuth(s.getNewZone))
	mux.HandleFunc("POST /dns", s.requireAuth(s.postCreateZone))
	mux.HandleFunc("GET /dns/zone", s.requireAuth(s.getZone))
	mux.HandleFunc("POST /dns/record", s.requireAuth(s.postAddRecord))
	mux.HandleFunc("POST /dns/record/delete", s.requireAuth(s.postDeleteRecord))
	mux.HandleFunc("POST /dns/delete", s.requireAuth(s.postDeleteZone))
	mux.HandleFunc("GET /email", s.requireAuth(s.getEmail))
	mux.HandleFunc("GET /email/new", s.requireAuth(s.getNewMailbox))
	mux.HandleFunc("POST /email", s.requireAuth(s.postCreateMailbox))
	mux.HandleFunc("POST /email/delete", s.requireAuth(s.postDeleteMailbox))
	mux.HandleFunc("GET /settings", s.requireAuth(s.getSettings))
	mux.HandleFunc("POST /settings/password", s.requireAuth(s.postPassword))

	srv := &http.Server{
		Addr:              s.cfg.HTTPAddr,
		Handler:           securityHeaders(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
	}()
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// ---- view rendering ----

type pageData struct {
	Title  string
	Active string
	User   *store.User
	Error  string
	Flash  string
	Data   any
}

func (s *Server) render(w http.ResponseWriter, name string, code int, data pageData) {
	if data.Active == "" {
		data.Active = navFor(name)
	}
	t, ok := s.pages[name]
	if !ok {
		http.Error(w, "template not found", http.StatusInternalServerError)
		return
	}
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("render %s: %v", name, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_, _ = buf.WriteTo(w)
}

// ---- auth plumbing ----

func (s *Server) currentUser(r *http.Request) *store.User {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return nil
	}
	u, err := s.store.SessionUser(r.Context(), auth.HashToken(c.Value))
	if err != nil {
		return nil
	}
	return u
}

func (s *Server) requireAuth(h func(http.ResponseWriter, *http.Request, *store.User)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.currentUser(r)
		if u == nil {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		h(w, r, u)
	}
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *store.User) bool {
	token, hash, err := auth.NewSessionToken()
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return false
	}
	if err := s.store.CreateSession(r.Context(), hash, u.ID, u.AccountID, sessionTTL); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   !s.cfg.Dev,
		Expires:  time.Now().Add(sessionTTL),
	})
	return true
}

// ---- first-run setup ----

func (s *Server) getSetup(w http.ResponseWriter, r *http.Request) {
	if n, _ := s.store.CountAccounts(r.Context()); n > 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, "setup", http.StatusOK, pageData{Title: "Set up Slate"})
}

func (s *Server) postSetup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if n, _ := s.store.CountAccounts(ctx); n > 0 {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))
	pw := r.FormValue("password")
	if email == "" || len(pw) < 8 {
		s.render(w, "setup", http.StatusBadRequest, pageData{Title: "Set up Slate",
			Error: "Enter an email and a password of at least 8 characters."})
		return
	}
	acc, err := s.store.CreateAccount(ctx, "admin", "admin")
	if err != nil {
		s.render(w, "setup", http.StatusInternalServerError, pageData{Title: "Set up Slate", Error: err.Error()})
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		s.render(w, "setup", http.StatusInternalServerError, pageData{Title: "Set up Slate", Error: err.Error()})
		return
	}
	u, err := s.store.CreateUser(ctx, acc.ID, email, hash, "admin")
	if err != nil {
		s.render(w, "setup", http.StatusInternalServerError, pageData{Title: "Set up Slate", Error: err.Error()})
		return
	}
	if s.startSession(w, r, u) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

// ---- login / logout ----

func (s *Server) getLogin(w http.ResponseWriter, r *http.Request) {
	if n, _ := s.store.CountAccounts(r.Context()); n == 0 {
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
		return
	}
	if s.currentUser(r) != nil {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, "login", http.StatusOK, pageData{Title: "Sign in"})
}

func (s *Server) postLogin(w http.ResponseWriter, r *http.Request) {
	email := strings.TrimSpace(r.FormValue("email"))
	pw := r.FormValue("password")
	u, err := s.store.UserByEmail(r.Context(), email)
	if err != nil || !auth.CheckPassword(u.PasswordHash, pw) {
		s.render(w, "login", http.StatusUnauthorized, pageData{Title: "Sign in",
			Error: "Invalid email or password."})
		return
	}
	if s.startSession(w, r, u) {
		s.store.Audit(r.Context(), u.AccountID, u.ID, "login", email)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	}
}

func (s *Server) postLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		_ = s.store.DeleteSession(r.Context(), auth.HashToken(c.Value))
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// ---- dashboard / sites ----

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request, u *store.User) {
	sites, _ := s.store.ListSites(r.Context(), u.AccountID)
	agentOK := s.agent.Ping(r.Context()) == nil
	s.render(w, "dashboard", http.StatusOK, pageData{
		Title: "Dashboard", User: u,
		Data: map[string]any{"Sites": sites, "AgentOK": agentOK, "Dev": s.cfg.Dev},
	})
}

func (s *Server) getSites(w http.ResponseWriter, r *http.Request, u *store.User) {
	sites, err := s.store.ListSites(r.Context(), u.AccountID)
	if err != nil {
		s.render(w, "sites", http.StatusInternalServerError, pageData{Title: "Sites", User: u, Error: err.Error()})
		return
	}
	s.render(w, "sites", http.StatusOK, pageData{Title: "Sites", User: u,
		Data: map[string]any{"Sites": sites, "PHPVersions": phpVersions}})
}

func (s *Server) getNewSite(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.render(w, "site_new", http.StatusOK, pageData{Title: "New site", User: u})
}

var reDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)

// phpVersions are the versions offered in the UI (installed by deploy/setup-php.sh).
var phpVersions = []string{"8.3", "8.2", "8.1"}

func validPHP(v string) bool {
	for _, x := range phpVersions {
		if x == v {
			return true
		}
	}
	return false
}

func (s *Server) postCreateSite(w http.ResponseWriter, r *http.Request, u *store.User) {
	ctx := r.Context()
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	php := strings.TrimSpace(r.FormValue("php_version"))
	if php == "" {
		php = "8.3"
	}
	if len(domain) > 253 || !reDomain.MatchString(domain) {
		s.render(w, "site_new", http.StatusBadRequest, pageData{Title: "New site", User: u,
			Error: "Enter a valid domain like example.com."})
		return
	}
	user := systemUserFor(domain)
	docRoot := s.docRootFor(domain)

	id, err := s.store.CreateSite(ctx, &store.Site{
		AccountID: u.AccountID, Domain: domain, DocRoot: docRoot,
		SystemUser: user, PHPVersion: php, Status: "provisioning",
	})
	if err != nil {
		msg := "Could not save the site."
		if strings.Contains(err.Error(), "UNIQUE") {
			msg = "That domain already exists."
		}
		s.render(w, "site_new", http.StatusBadRequest, pageData{Title: "New site", User: u, Error: msg})
		return
	}

	if err := s.agent.CreateSite(ctx, rpc.CreateSiteReq{
		Domain: domain, DocRoot: docRoot, SystemUser: user, PHPVersion: php,
	}); err != nil {
		_ = s.store.SetSiteStatus(ctx, id, "error")
		s.store.Audit(ctx, u.AccountID, u.ID, "site.create.failed", domain+": "+err.Error())
		s.render(w, "site_new", http.StatusBadGateway, pageData{Title: "New site", User: u,
			Error: "Saved, but provisioning failed: " + err.Error()})
		return
	}
	_ = s.store.SetSiteStatus(ctx, id, "active")
	s.store.Audit(ctx, u.AccountID, u.ID, "site.create", domain)
	http.Redirect(w, r, "/sites", http.StatusSeeOther)
}

func (s *Server) postSetPHP(w http.ResponseWriter, r *http.Request, u *store.User) {
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	ver := strings.TrimSpace(r.FormValue("php_version"))
	site, err := s.store.SiteByDomain(r.Context(), u.AccountID, domain)
	if err != nil || !validPHP(ver) {
		http.Redirect(w, r, "/sites", http.StatusSeeOther)
		return
	}
	if ver != site.PHPVersion {
		if err := s.agent.SetPHP(r.Context(), rpc.SetPHPReq{
			Domain: site.Domain, SystemUser: site.SystemUser, DocRoot: site.DocRoot,
			OldVersion: site.PHPVersion, NewVersion: ver, SSL: site.SSL,
		}); err == nil {
			_ = s.store.UpdateSitePHP(r.Context(), site.ID, ver)
			s.store.Audit(r.Context(), u.AccountID, u.ID, "site.setphp", domain+" -> "+ver)
		}
	}
	http.Redirect(w, r, "/sites", http.StatusSeeOther)
}

func (s *Server) postEnableSSL(w http.ResponseWriter, r *http.Request, u *store.User) {
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	site, err := s.store.SiteByDomain(r.Context(), u.AccountID, domain)
	if err != nil {
		http.Redirect(w, r, "/sites", http.StatusSeeOther)
		return
	}
	sslErr := s.agent.EnableSSL(r.Context(), rpc.EnableSSLReq{
		Domain: site.Domain, DocRoot: site.DocRoot, SystemUser: site.SystemUser,
		PHPVersion: site.PHPVersion, Email: u.Email,
	})
	pd := pageData{Title: "Sites", User: u}
	if sslErr != nil {
		pd.Error = "Could not enable SSL for " + domain + ": " + sslErr.Error()
	} else {
		_ = s.store.SetSiteSSL(r.Context(), site.ID, true)
		s.store.Audit(r.Context(), u.AccountID, u.ID, "site.ssl", domain)
		pd.Flash = "SSL enabled for " + domain + " — it now serves over HTTPS with auto-renewal."
	}
	sites, _ := s.store.ListSites(r.Context(), u.AccountID)
	pd.Data = map[string]any{"Sites": sites, "PHPVersions": phpVersions}
	s.render(w, "sites", http.StatusOK, pd)
}

// systemUserFor derives a safe, deterministic system username from a domain.
func systemUserFor(domain string) string {
	var b strings.Builder
	b.WriteString("s_")
	for _, c := range domain {
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteRune(c)
		}
	}
	u := b.String()
	if len(u) > 30 {
		u = u[:30]
	}
	return u
}

func (s *Server) docRootFor(domain string) string {
	if s.cfg.Dev {
		return filepath.Join(s.cfg.DataDir, "www", domain, "public")
	}
	return filepath.Join("/var/www", domain, "public")
}

// navFor maps a page template to its sidebar nav key.
func navFor(page string) string {
	switch page {
	case "site_new":
		return "sites"
	case "dashboard", "sites", "databases", "files", "dns", "email", "settings":
		return page
	default:
		return ""
	}
}

// ---- sections ----

var reIdent = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)

func validIdent(s string) bool { return reIdent.MatchString(s) }

func (s *Server) getDatabases(w http.ResponseWriter, r *http.Request, u *store.User) {
	dbs, _ := s.store.ListDatabases(r.Context(), u.AccountID)
	s.render(w, "databases", http.StatusOK, pageData{Title: "Databases", User: u, Data: dbs})
}

func (s *Server) getNewDatabase(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.render(w, "database_new", http.StatusOK, pageData{Title: "New database", User: u})
}

func (s *Server) postCreateDatabase(w http.ResponseWriter, r *http.Request, u *store.User) {
	name := strings.TrimSpace(r.FormValue("name"))
	user := strings.TrimSpace(r.FormValue("username"))
	if user == "" {
		user = name
	}
	if !validIdent(name) || !validIdent(user) {
		s.render(w, "database_new", http.StatusBadRequest, pageData{Title: "New database", User: u,
			Error: "Name and user must be 1–32 letters, numbers, or underscores."})
		return
	}
	pass := auth.RandomPassword(20)
	if err := s.agent.CreateDB(r.Context(), rpc.CreateDBReq{Name: name, User: user, Password: pass}); err != nil {
		s.render(w, "database_new", http.StatusBadGateway, pageData{Title: "New database", User: u,
			Error: "Could not create database: " + err.Error()})
		return
	}
	_, _ = s.store.CreateDatabase(r.Context(), u.AccountID, name, user)
	s.store.Audit(r.Context(), u.AccountID, u.ID, "db.create", name)
	dbs, _ := s.store.ListDatabases(r.Context(), u.AccountID)
	s.render(w, "databases", http.StatusOK, pageData{Title: "Databases", User: u, Data: dbs,
		Flash: "Database created — save these now, the password is shown only once.   " +
			"Database: " + name + "    User: " + user + "    Password: " + pass + "    Host: localhost"})
}

func (s *Server) postDeleteDatabase(w http.ResponseWriter, r *http.Request, u *store.User) {
	name := strings.TrimSpace(r.FormValue("name"))
	d, err := s.store.DatabaseByName(r.Context(), u.AccountID, name)
	if err != nil {
		http.Redirect(w, r, "/databases", http.StatusSeeOther)
		return
	}
	if err := s.agent.DropDB(r.Context(), rpc.DropDBReq{Name: d.Name, User: d.Username}); err == nil {
		_ = s.store.DeleteDatabase(r.Context(), d.ID)
		s.store.Audit(r.Context(), u.AccountID, u.ID, "db.drop", name)
	}
	http.Redirect(w, r, "/databases", http.StatusSeeOther)
}

func (s *Server) getDNS(w http.ResponseWriter, r *http.Request, u *store.User) {
	zones, _ := s.store.ListZones(r.Context(), u.AccountID)
	rows := make([]map[string]any, len(zones))
	for i, z := range zones {
		recs, _ := s.store.ListRecords(r.Context(), z.ID)
		rows[i] = map[string]any{"Name": z.Name, "Records": len(recs)}
	}
	s.render(w, "dns", http.StatusOK, pageData{Title: "DNS", User: u, Data: rows})
}

func (s *Server) getNewZone(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.render(w, "dns_new", http.StatusOK, pageData{Title: "New zone", User: u})
}

func (s *Server) applyZone(ctx context.Context, zone *store.Zone) error {
	recs, _ := s.store.ListRecords(ctx, zone.ID)
	dto := make([]rpc.DNSRecordDTO, len(recs))
	for i, rec := range recs {
		dto[i] = rpc.DNSRecordDTO{Name: rec.Name, Type: rec.Type, Content: rec.Content, TTL: rec.TTL, Prio: rec.Prio}
	}
	return s.agent.DNSApply(ctx, rpc.DNSApplyReq{Domain: zone.Name, Records: dto})
}

func (s *Server) postCreateZone(w http.ResponseWriter, r *http.Request, u *store.User) {
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("domain")))
	if len(domain) > 253 || !reDomain.MatchString(domain) {
		s.render(w, "dns_new", http.StatusBadRequest, pageData{Title: "New zone", User: u, Error: "Enter a valid domain like example.com."})
		return
	}
	id, err := s.store.CreateZone(r.Context(), u.AccountID, domain)
	if err != nil {
		msg := "Could not create zone."
		if strings.Contains(err.Error(), "UNIQUE") {
			msg = "That zone already exists."
		}
		s.render(w, "dns_new", http.StatusBadRequest, pageData{Title: "New zone", User: u, Error: msg})
		return
	}
	_ = s.applyZone(r.Context(), &store.Zone{ID: id, AccountID: u.AccountID, Name: domain})
	s.store.Audit(r.Context(), u.AccountID, u.ID, "dns.zone.create", domain)
	http.Redirect(w, r, "/dns/zone?name="+url.QueryEscape(domain), http.StatusSeeOther)
}

func (s *Server) getZone(w http.ResponseWriter, r *http.Request, u *store.User) {
	zone, err := s.store.ZoneByName(r.Context(), u.AccountID, strings.ToLower(strings.TrimSpace(r.FormValue("name"))))
	if err != nil {
		http.Redirect(w, r, "/dns", http.StatusSeeOther)
		return
	}
	recs, _ := s.store.ListRecords(r.Context(), zone.ID)
	s.render(w, "dns_zone", http.StatusOK, pageData{Title: "Zone · " + zone.Name, User: u, Active: "dns",
		Data: map[string]any{"Zone": zone.Name, "Records": recs}})
}

func (s *Server) zoneParam(r *http.Request, u *store.User) (*store.Zone, bool) {
	zone, err := s.store.ZoneByName(r.Context(), u.AccountID, strings.ToLower(strings.TrimSpace(r.FormValue("zone"))))
	return zone, err == nil
}

func (s *Server) postAddRecord(w http.ResponseWriter, r *http.Request, u *store.User) {
	zone, ok := s.zoneParam(r, u)
	if !ok {
		http.Redirect(w, r, "/dns", http.StatusSeeOther)
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		name = "@"
	}
	typ := strings.ToUpper(strings.TrimSpace(r.FormValue("type")))
	content := strings.TrimSpace(r.FormValue("content"))
	ttl, _ := strconv.Atoi(r.FormValue("ttl"))
	if ttl <= 0 {
		ttl = 3600
	}
	prio, _ := strconv.Atoi(r.FormValue("prio"))
	if content != "" {
		_ = s.store.CreateRecord(r.Context(), zone.ID, name, typ, content, ttl, prio)
		_ = s.applyZone(r.Context(), zone)
		s.store.Audit(r.Context(), u.AccountID, u.ID, "dns.record.add", zone.Name+" "+name+" "+typ)
	}
	http.Redirect(w, r, "/dns/zone?name="+url.QueryEscape(zone.Name), http.StatusSeeOther)
}

func (s *Server) postDeleteRecord(w http.ResponseWriter, r *http.Request, u *store.User) {
	zone, ok := s.zoneParam(r, u)
	if !ok {
		http.Redirect(w, r, "/dns", http.StatusSeeOther)
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	_ = s.store.DeleteRecord(r.Context(), id, zone.ID)
	_ = s.applyZone(r.Context(), zone)
	http.Redirect(w, r, "/dns/zone?name="+url.QueryEscape(zone.Name), http.StatusSeeOther)
}

func (s *Server) postDeleteZone(w http.ResponseWriter, r *http.Request, u *store.User) {
	zone, err := s.store.ZoneByName(r.Context(), u.AccountID, strings.ToLower(strings.TrimSpace(r.FormValue("name"))))
	if err == nil {
		_ = s.agent.DNSRemove(r.Context(), zone.Name)
		_ = s.store.DeleteZone(r.Context(), zone.ID)
		s.store.Audit(r.Context(), u.AccountID, u.ID, "dns.zone.delete", zone.Name)
	}
	http.Redirect(w, r, "/dns", http.StatusSeeOther)
}

func (s *Server) getEmail(w http.ResponseWriter, r *http.Request, u *store.User) {
	boxes, _ := s.store.ListMailboxes(r.Context(), u.AccountID)
	s.render(w, "email", http.StatusOK, pageData{Title: "Email", User: u, Data: boxes})
}

func (s *Server) getNewMailbox(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.render(w, "email_new", http.StatusOK, pageData{Title: "New mailbox", User: u})
}

func (s *Server) postCreateMailbox(w http.ResponseWriter, r *http.Request, u *store.User) {
	addr := strings.ToLower(strings.TrimSpace(r.FormValue("address")))
	pw := r.FormValue("password")
	if !strings.Contains(addr, "@") || len(pw) < 8 {
		s.render(w, "email_new", http.StatusBadRequest, pageData{Title: "New mailbox", User: u,
			Error: "Enter a full address (user@domain) and a password of at least 8 characters."})
		return
	}
	if err := s.agent.CreateMailbox(r.Context(), rpc.CreateMboxReq{Address: addr, Password: pw}); err != nil {
		s.render(w, "email_new", http.StatusBadGateway, pageData{Title: "New mailbox", User: u,
			Error: "Could not create mailbox: " + err.Error()})
		return
	}
	_, _ = s.store.CreateMailbox(r.Context(), u.AccountID, addr)
	s.store.Audit(r.Context(), u.AccountID, u.ID, "mail.create", addr)
	http.Redirect(w, r, "/email", http.StatusSeeOther)
}

func (s *Server) postDeleteMailbox(w http.ResponseWriter, r *http.Request, u *store.User) {
	addr := strings.ToLower(strings.TrimSpace(r.FormValue("address")))
	if m, err := s.store.MailboxByAddress(r.Context(), u.AccountID, addr); err == nil {
		if err := s.agent.DropMailbox(r.Context(), m.Address); err == nil {
			_ = s.store.DeleteMailbox(r.Context(), m.ID)
			s.store.Audit(r.Context(), u.AccountID, u.ID, "mail.drop", addr)
		}
	}
	http.Redirect(w, r, "/email", http.StatusSeeOther)
}

func (s *Server) getFiles(w http.ResponseWriter, r *http.Request, u *store.User) {
	sites, _ := s.store.ListSites(r.Context(), u.AccountID)
	s.render(w, "files", http.StatusOK, pageData{Title: "Files", User: u, Data: sites})
}

func (s *Server) fileSite(r *http.Request, u *store.User) (*store.Site, bool) {
	domain := strings.ToLower(strings.TrimSpace(r.FormValue("site")))
	site, err := s.store.SiteByDomain(r.Context(), u.AccountID, domain)
	return site, err == nil
}

func cleanRel(p string) string {
	p = strings.TrimPrefix(strings.TrimSpace(p), "/")
	if strings.Contains(p, "..") {
		return ""
	}
	return p
}

func cleanName(n string) string {
	n = strings.TrimSpace(n)
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) {
		return ""
	}
	return n
}

func parentOf(p string) string {
	p = strings.Trim(p, "/")
	if i := strings.LastIndex(p, "/"); i >= 0 {
		return p[:i]
	}
	return ""
}

func joinRel(dir, name string) string {
	if dir == "" {
		return name
	}
	return dir + "/" + name
}

func browseURL(site, path string) string {
	return "/files/browse?site=" + url.QueryEscape(site) + "&path=" + url.QueryEscape(path)
}

type fileRow struct {
	Name  string
	IsDir bool
	Size  int64
	Rel   string
}

func (s *Server) getBrowse(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	entries, err := s.agent.FileList(r.Context(), site.DocRoot, path)
	data := map[string]any{"Site": site.Domain, "Path": path, "Parent": parentOf(path), "AtRoot": path == ""}
	if err != nil {
		s.render(w, "files_browse", http.StatusOK, pageData{Title: "Files", User: u, Active: "files", Error: err.Error(), Data: data})
		return
	}
	rows := make([]fileRow, len(entries))
	for i, e := range entries {
		rows[i] = fileRow{Name: e.Name, IsDir: e.IsDir, Size: e.Size, Rel: joinRel(path, e.Name)}
	}
	data["Entries"] = rows
	s.render(w, "files_browse", http.StatusOK, pageData{Title: "Files · " + site.Domain, User: u, Active: "files", Data: data})
}

func (s *Server) getEdit(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	content, err := s.agent.FileRead(r.Context(), site.DocRoot, path)
	if err != nil {
		http.Redirect(w, r, browseURL(site.Domain, parentOf(path)), http.StatusSeeOther)
		return
	}
	s.render(w, "files_edit", http.StatusOK, pageData{Title: "Edit · " + path, User: u, Active: "files",
		Data: map[string]any{"Site": site.Domain, "Path": path, "Content": content, "Parent": parentOf(path)}})
}

func (s *Server) postSave(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	_ = s.agent.FileWrite(r.Context(), rpc.FileWriteReq{DocRoot: site.DocRoot, Path: path,
		Content: r.FormValue("content"), Owner: site.SystemUser})
	s.store.Audit(r.Context(), u.AccountID, u.ID, "file.save", site.Domain+":"+path)
	http.Redirect(w, r, browseURL(site.Domain, parentOf(path)), http.StatusSeeOther)
}

func (s *Server) postMkdir(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	if name := cleanName(r.FormValue("name")); name != "" {
		_ = s.agent.FileMkdir(r.Context(), rpc.FileMkdirReq{DocRoot: site.DocRoot, Path: joinRel(path, name), Owner: site.SystemUser})
	}
	http.Redirect(w, r, browseURL(site.Domain, path), http.StatusSeeOther)
}

func (s *Server) postFileDelete(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	if path != "" {
		_ = s.agent.FileDelete(r.Context(), site.DocRoot, path)
	}
	http.Redirect(w, r, browseURL(site.Domain, parentOf(path)), http.StatusSeeOther)
}

func (s *Server) postUpload(w http.ResponseWriter, r *http.Request, u *store.User) {
	site, ok := s.fileSite(r, u)
	if !ok {
		http.Redirect(w, r, "/files", http.StatusSeeOther)
		return
	}
	path := cleanRel(r.FormValue("path"))
	if file, hdr, err := r.FormFile("file"); err == nil {
		defer file.Close()
		data, _ := io.ReadAll(io.LimitReader(file, 20<<20))
		if name := cleanName(hdr.Filename); name != "" {
			_ = s.agent.FileUpload(r.Context(), rpc.FileUploadReq{DocRoot: site.DocRoot,
				Path: joinRel(path, name), ContentB64: base64.StdEncoding.EncodeToString(data), Owner: site.SystemUser})
			s.store.Audit(r.Context(), u.AccountID, u.ID, "file.upload", site.Domain+":"+joinRel(path, name))
		}
	}
	http.Redirect(w, r, browseURL(site.Domain, path), http.StatusSeeOther)
}

func (s *Server) getSettings(w http.ResponseWriter, r *http.Request, u *store.User) {
	s.renderSettings(w, r, u, pageData{})
}

func (s *Server) renderSettings(w http.ResponseWriter, r *http.Request, u *store.User, pd pageData) {
	host, _ := os.Hostname()
	sites, _ := s.store.ListSites(r.Context(), u.AccountID)
	pd.Title = "Settings"
	pd.User = u
	pd.Data = map[string]any{"Version": s.version, "Hostname": host, "Sites": len(sites)}
	s.render(w, "settings", http.StatusOK, pd)
}

func (s *Server) postPassword(w http.ResponseWriter, r *http.Request, u *store.User) {
	current := r.FormValue("current")
	newpw := r.FormValue("new")
	switch {
	case !auth.CheckPassword(u.PasswordHash, current):
		s.renderSettings(w, r, u, pageData{Error: "Current password is incorrect."})
	case len(newpw) < 8:
		s.renderSettings(w, r, u, pageData{Error: "New password must be at least 8 characters."})
	default:
		hash, err := auth.HashPassword(newpw)
		if err != nil {
			s.renderSettings(w, r, u, pageData{Error: "Could not update password."})
			return
		}
		if err := s.store.UpdatePassword(r.Context(), u.ID, hash); err != nil {
			s.renderSettings(w, r, u, pageData{Error: err.Error()})
			return
		}
		s.store.Audit(r.Context(), u.AccountID, u.ID, "password.change", u.Email)
		s.renderSettings(w, r, u, pageData{Flash: "Password updated."})
	}
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}
