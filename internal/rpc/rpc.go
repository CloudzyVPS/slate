// Package rpc defines the typed, fixed operation set spoken between the
// unprivileged web process and the root agent over a local Unix socket.
//
// Security note: there is deliberately NO "run arbitrary command" operation.
// The agent only ever acts on an Op listed here, and validates every field
// before touching the host. This is the structural defense against the class
// of unauthenticated-RCE bugs that have mass-compromised other panels.
package rpc

import "encoding/json"

// Operation names. The agent rejects anything not in this set.
const (
	OpPing       = "ping"
	OpCreateSite = "site.create"
	OpDeleteSite = "site.delete"
	OpSetPHP     = "site.setphp"
	OpCreateDB   = "db.create"
	OpDropDB     = "db.drop"
	OpFileList   = "file.list"
	OpFileRead   = "file.read"
	OpFileWrite  = "file.write"
	OpFileMkdir  = "file.mkdir"
	OpFileDelete = "file.delete"
	OpFileUpload = "file.upload"
	OpEnableSSL  = "site.ssl"
	OpDNSApply   = "dns.apply"
	OpDNSRemove  = "dns.remove"
	OpCreateMbox = "mail.create"
	OpDropMbox   = "mail.drop"
)

// Request is the envelope sent to the agent.
type Request struct {
	Op   string          `json:"op"`
	Data json.RawMessage `json:"data,omitempty"`
}

// Response is the envelope returned by the agent.
type Response struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// CreateSiteReq is the payload for OpCreateSite. SSL selects the TLS vhost variant.
type CreateSiteReq struct {
	Domain     string `json:"domain"`
	DocRoot    string `json:"docRoot"`
	SystemUser string `json:"systemUser"`
	PHPVersion string `json:"phpVersion"`
	SSL        bool   `json:"ssl"`
}

// DeleteSiteReq is the payload for OpDeleteSite.
type DeleteSiteReq struct {
	Domain     string `json:"domain"`
	SystemUser string `json:"systemUser"`
}

// SetPHPReq is the payload for OpSetPHP (change a site's PHP version).
type SetPHPReq struct {
	Domain     string `json:"domain"`
	SystemUser string `json:"systemUser"`
	DocRoot    string `json:"docRoot"`
	OldVersion string `json:"oldVersion"`
	NewVersion string `json:"newVersion"`
	SSL        bool   `json:"ssl"`
}

// EnableSSLReq is the payload for OpEnableSSL (issue a Let's Encrypt cert).
type EnableSSLReq struct {
	Domain     string `json:"domain"`
	DocRoot    string `json:"docRoot"`
	SystemUser string `json:"systemUser"`
	PHPVersion string `json:"phpVersion"`
	Email      string `json:"email"`
}

// DNSRecordDTO is one record carried to the agent.
type DNSRecordDTO struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Content string `json:"content"`
	TTL     int    `json:"ttl"`
	Prio    int    `json:"prio"`
}

// DNSApplyReq regenerates a zone from its full record set.
type DNSApplyReq struct {
	Domain  string         `json:"domain"`
	Records []DNSRecordDTO `json:"records"`
}

// DNSRemoveReq deletes a zone.
type DNSRemoveReq struct {
	Domain string `json:"domain"`
}

// CreateMboxReq is the payload for OpCreateMbox.
type CreateMboxReq struct {
	Address  string `json:"address"`
	Password string `json:"password"`
}

// DropMboxReq is the payload for OpDropMbox.
type DropMboxReq struct {
	Address string `json:"address"`
}

// CreateDBReq is the payload for OpCreateDB.
type CreateDBReq struct {
	Name     string `json:"name"`
	User     string `json:"user"`
	Password string `json:"password"`
}

// DropDBReq is the payload for OpDropDB.
type DropDBReq struct {
	Name string `json:"name"`
	User string `json:"user"`
}

// ---- file manager ----

// FilePathReq addresses a path within a site's docroot (list / read / delete).
type FilePathReq struct {
	DocRoot string `json:"docRoot"`
	Path    string `json:"path"`
}

// FileWriteReq saves text content to a file.
type FileWriteReq struct {
	DocRoot string `json:"docRoot"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Owner   string `json:"owner"`
}

// FileMkdirReq creates a directory.
type FileMkdirReq struct {
	DocRoot string `json:"docRoot"`
	Path    string `json:"path"`
	Owner   string `json:"owner"`
}

// FileUploadReq writes base64-encoded bytes to a file.
type FileUploadReq struct {
	DocRoot    string `json:"docRoot"`
	Path       string `json:"path"`
	ContentB64 string `json:"contentB64"`
	Owner      string `json:"owner"`
}

// FileEntryDTO is one directory entry returned by OpFileList.
type FileEntryDTO struct {
	Name  string `json:"name"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

// FileListResp is the OpFileList response.
type FileListResp struct {
	Entries []FileEntryDTO `json:"entries"`
}

// FileReadResp is the OpFileRead response.
type FileReadResp struct {
	Content string `json:"content"`
}
