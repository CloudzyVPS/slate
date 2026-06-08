// Package store is the SQLite-backed persistence layer for the web process.
// It owns no privileged operations — only data.
package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite" // pure-Go driver: no cgo, single static binary, easy cross-compile
)

//go:embed schema.sql
var schemaFS embed.FS

// ErrNotFound is returned when a lookup matches no row.
var ErrNotFound = errors.New("not found")

// Store wraps the database handle and exposes typed queries.
type Store struct {
	db *sql.DB
}

// Open opens (creating if needed) the SQLite database at path and applies the schema.
func Open(path string) (*Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// SQLite serializes writes; a single connection keeps things simple and
	// race-free for a single-server panel.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database handle.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	schema, err := schemaFS.ReadFile("schema.sql")
	if err != nil {
		return err
	}
	_, err = s.db.Exec(string(schema))
	return err
}

// ---- Accounts ----

// CreateAccount inserts a new tenant.
func (s *Store) CreateAccount(ctx context.Context, name, typ string) (*Account, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO accounts (name, type) VALUES (?, ?)`, name, typ)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Account{ID: id, Name: name, Type: typ, CreatedAt: time.Now()}, nil
}

// CountAccounts returns the number of accounts (used to detect first-run setup).
func (s *Store) CountAccounts(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts`).Scan(&n)
	return n, err
}

// ---- Users ----

// CreateUser inserts a login identity for an account.
func (s *Store) CreateUser(ctx context.Context, accountID int64, email, passwordHash, role string) (*User, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO users (account_id, email, password_hash, role) VALUES (?, ?, ?, ?)`,
		accountID, email, passwordHash, role)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &User{ID: id, AccountID: accountID, Email: email, PasswordHash: passwordHash, Role: role, CreatedAt: time.Now()}, nil
}

// UpdatePassword sets a user's password hash.
func (s *Store) UpdatePassword(ctx context.Context, userID int64, passwordHash string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE users SET password_hash = ? WHERE id = ?`, passwordHash, userID)
	return err
}

// UserByEmail looks up a user by email. Returns ErrNotFound if absent.
func (s *Store) UserByEmail(ctx context.Context, email string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, account_id, email, password_hash, role, created_at FROM users WHERE email = ?`, email).
		Scan(&u.ID, &u.AccountID, &u.Email, &u.PasswordHash, &u.Role, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

// ---- Sessions ----

// CreateSession stores a session by the SHA-256 hash of its token.
func (s *Store) CreateSession(ctx context.Context, tokenHash string, userID, accountID int64, ttl time.Duration) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO sessions (token_hash, user_id, account_id, expires_at) VALUES (?, ?, ?, ?)`,
		tokenHash, userID, accountID, time.Now().Add(ttl))
	return err
}

// SessionUser returns the user for a valid (unexpired) session token hash.
func (s *Store) SessionUser(ctx context.Context, tokenHash string) (*User, error) {
	u := &User{}
	err := s.db.QueryRowContext(ctx, `
		SELECT u.id, u.account_id, u.email, u.password_hash, u.role, u.created_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = ? AND s.expires_at > ?`,
		tokenHash, time.Now()).
		Scan(&u.ID, &u.AccountID, &u.Email, &u.PasswordHash, &u.Role, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return u, nil
}

// DeleteSession revokes a session (logout).
func (s *Store) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// ---- Sites ----

// CreateSite inserts a site row and returns its new id.
func (s *Store) CreateSite(ctx context.Context, st *Site) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO sites (account_id, domain, doc_root, system_user, php_version, ssl, status)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		st.AccountID, st.Domain, st.DocRoot, st.SystemUser, st.PHPVersion, boolToInt(st.SSL), st.Status)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// SetSiteStatus updates a site's provisioning status.
func (s *Store) SetSiteStatus(ctx context.Context, id int64, status string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sites SET status = ? WHERE id = ?`, status, id)
	return err
}

// SiteByDomain returns an account's site by domain.
func (s *Store) SiteByDomain(ctx context.Context, accountID int64, domain string) (*Site, error) {
	st := &Site{}
	var ssl int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, account_id, domain, doc_root, system_user, php_version, ssl, status, created_at
		FROM sites WHERE account_id = ? AND domain = ?`, accountID, domain).
		Scan(&st.ID, &st.AccountID, &st.Domain, &st.DocRoot, &st.SystemUser, &st.PHPVersion, &ssl, &st.Status, &st.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	st.SSL = ssl != 0
	return st, nil
}

// UpdateSitePHP records a site's new PHP version.
func (s *Store) UpdateSitePHP(ctx context.Context, id int64, version string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sites SET php_version = ? WHERE id = ?`, version, id)
	return err
}

// SetSiteSSL records whether a site has SSL enabled.
func (s *Store) SetSiteSSL(ctx context.Context, id int64, on bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE sites SET ssl = ? WHERE id = ?`, boolToInt(on), id)
	return err
}

// ---- Databases ----

// CreateDatabase records a database + user.
func (s *Store) CreateDatabase(ctx context.Context, accountID int64, name, username string) (int64, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO databases (account_id, name, username) VALUES (?, ?, ?)`, accountID, name, username)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListDatabases returns an account's databases, newest first.
func (s *Store) ListDatabases(ctx context.Context, accountID int64) ([]Database, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, account_id, name, username, created_at FROM databases WHERE account_id = ? ORDER BY created_at DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Database
	for rows.Next() {
		var d Database
		if err := rows.Scan(&d.ID, &d.AccountID, &d.Name, &d.Username, &d.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// DatabaseByName looks up a database by name within an account.
func (s *Store) DatabaseByName(ctx context.Context, accountID int64, name string) (*Database, error) {
	d := &Database{}
	err := s.db.QueryRowContext(ctx,
		`SELECT id, account_id, name, username, created_at FROM databases WHERE account_id = ? AND name = ?`, accountID, name).
		Scan(&d.ID, &d.AccountID, &d.Name, &d.Username, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return d, nil
}

// DeleteDatabase removes a database record.
func (s *Store) DeleteDatabase(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM databases WHERE id = ?`, id)
	return err
}

// ---- DNS ----

// CreateZone records a new DNS zone.
func (s *Store) CreateZone(ctx context.Context, accountID int64, name string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO dns_zones (account_id, name) VALUES (?, ?)`, accountID, name)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListZones returns an account's zones.
func (s *Store) ListZones(ctx context.Context, accountID int64) ([]Zone, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, account_id, name, created_at FROM dns_zones WHERE account_id = ? ORDER BY name`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Zone
	for rows.Next() {
		var z Zone
		if err := rows.Scan(&z.ID, &z.AccountID, &z.Name, &z.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, z)
	}
	return out, rows.Err()
}

// ZoneByName looks up a zone by name within an account.
func (s *Store) ZoneByName(ctx context.Context, accountID int64, name string) (*Zone, error) {
	z := &Zone{}
	err := s.db.QueryRowContext(ctx, `SELECT id, account_id, name, created_at FROM dns_zones WHERE account_id = ? AND name = ?`, accountID, name).
		Scan(&z.ID, &z.AccountID, &z.Name, &z.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return z, nil
}

// DeleteZone removes a zone and its records.
func (s *Store) DeleteZone(ctx context.Context, id int64) error {
	_, _ = s.db.ExecContext(ctx, `DELETE FROM dns_records WHERE zone_id = ?`, id)
	_, err := s.db.ExecContext(ctx, `DELETE FROM dns_zones WHERE id = ?`, id)
	return err
}

// CreateRecord adds a record to a zone.
func (s *Store) CreateRecord(ctx context.Context, zoneID int64, name, typ, content string, ttl, prio int) error {
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO dns_records (zone_id, name, type, content, ttl, prio) VALUES (?, ?, ?, ?, ?, ?)`,
		zoneID, name, typ, content, ttl, prio)
	return err
}

// ListRecords returns a zone's records.
func (s *Store) ListRecords(ctx context.Context, zoneID int64) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, zone_id, name, type, content, ttl, prio FROM dns_records WHERE zone_id = ? ORDER BY type, name`, zoneID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.ZoneID, &r.Name, &r.Type, &r.Content, &r.TTL, &r.Prio); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// DeleteRecord removes a record from a zone.
func (s *Store) DeleteRecord(ctx context.Context, id, zoneID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM dns_records WHERE id = ? AND zone_id = ?`, id, zoneID)
	return err
}

// ---- Mailboxes ----

// CreateMailbox records a new mailbox.
func (s *Store) CreateMailbox(ctx context.Context, accountID int64, address string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO mailboxes (account_id, address) VALUES (?, ?)`, accountID, address)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ListMailboxes returns an account's mailboxes.
func (s *Store) ListMailboxes(ctx context.Context, accountID int64) ([]Mailbox, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, account_id, address, created_at FROM mailboxes WHERE account_id = ? ORDER BY address`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Mailbox
	for rows.Next() {
		var m Mailbox
		if err := rows.Scan(&m.ID, &m.AccountID, &m.Address, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MailboxByAddress looks up a mailbox within an account.
func (s *Store) MailboxByAddress(ctx context.Context, accountID int64, address string) (*Mailbox, error) {
	m := &Mailbox{}
	err := s.db.QueryRowContext(ctx, `SELECT id, account_id, address, created_at FROM mailboxes WHERE account_id = ? AND address = ?`, accountID, address).
		Scan(&m.ID, &m.AccountID, &m.Address, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return m, nil
}

// DeleteMailbox removes a mailbox record.
func (s *Store) DeleteMailbox(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM mailboxes WHERE id = ?`, id)
	return err
}

// ListSites returns an account's sites, newest first.
func (s *Store) ListSites(ctx context.Context, accountID int64) ([]Site, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, account_id, domain, doc_root, system_user, php_version, ssl, status, created_at
		FROM sites WHERE account_id = ? ORDER BY created_at DESC`, accountID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Site
	for rows.Next() {
		var st Site
		var ssl int
		if err := rows.Scan(&st.ID, &st.AccountID, &st.Domain, &st.DocRoot, &st.SystemUser,
			&st.PHPVersion, &ssl, &st.Status, &st.CreatedAt); err != nil {
			return nil, err
		}
		st.SSL = ssl != 0
		out = append(out, st)
	}
	return out, rows.Err()
}

// ---- Audit ----

// Audit appends an entry to the audit log. Best-effort: errors are swallowed.
func (s *Store) Audit(ctx context.Context, accountID, userID int64, action, detail string) {
	_, _ = s.db.ExecContext(ctx,
		`INSERT INTO audit_log (account_id, user_id, action, detail) VALUES (?, ?, ?, ?)`,
		accountID, userID, action, detail)
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
