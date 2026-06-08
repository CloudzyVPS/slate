package store

import "time"

// Account is a tenant. v1 runs with a single admin account, but account_id is
// carried on every row so multi-tenant / reseller can be switched on later with
// no schema rewrite.
type Account struct {
	ID        int64
	Name      string
	Type      string // "admin", "reseller", "customer"
	ParentID  *int64 // reseller parent; nil for top-level
	CreatedAt time.Time
}

// User is a login identity belonging to an account.
type User struct {
	ID           int64
	AccountID    int64
	Email        string
	PasswordHash string
	Role         string // "owner", "admin"
	CreatedAt    time.Time
}

// Mailbox is a virtual email account (user@domain).
type Mailbox struct {
	ID        int64
	AccountID int64
	Address   string
	CreatedAt time.Time
}

// Zone is an authoritative DNS zone.
type Zone struct {
	ID        int64
	AccountID int64
	Name      string
	CreatedAt time.Time
}

// Record is a single DNS resource record within a zone.
type Record struct {
	ID      int64
	ZoneID  int64
	Name    string // "@", "www", ...
	Type    string // A, AAAA, CNAME, MX, TXT
	Content string
	TTL     int
	Prio    int
}

// Database is a MySQL/MariaDB database + its dedicated user.
type Database struct {
	ID        int64
	AccountID int64
	Name      string
	Username  string
	CreatedAt time.Time
}

// Site is a hosted domain: an nginx vhost + docroot + dedicated system user.
type Site struct {
	ID         int64
	AccountID  int64
	Domain     string
	DocRoot    string
	SystemUser string
	PHPVersion string
	SSL        bool
	Status     string // "provisioning", "active", "error"
	CreatedAt  time.Time
}
