package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"slate/internal/rpc"
)

// Client is used by the unprivileged web process to call the agent over its
// Unix socket. It speaks HTTP/JSON so framing and timeouts come for free.
type Client struct {
	socket string
	http   *http.Client
}

// NewClient returns a client that dials the agent's Unix socket.
func NewClient(socket string) *Client {
	return &Client{
		socket: socket,
		http: &http.Client{
			Timeout: 90 * time.Second,
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					var d net.Dialer
					return d.DialContext(ctx, "unix", socket)
				},
			},
		},
	}
}

func (c *Client) call(ctx context.Context, op string, payload any) (json.RawMessage, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(rpc.Request{Op: op, Data: data})
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://agent/rpc", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("agent unreachable: %w", err)
	}
	defer resp.Body.Close()
	var r rpc.Response
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("agent response: %w", err)
	}
	if !r.OK {
		return nil, errors.New(r.Error)
	}
	return r.Data, nil
}

// Ping checks that the agent is reachable.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.call(ctx, rpc.OpPing, struct{}{})
	return err
}

// CreateSite asks the agent to provision a site.
func (c *Client) CreateSite(ctx context.Context, req rpc.CreateSiteReq) error {
	_, err := c.call(ctx, rpc.OpCreateSite, req)
	return err
}

// DeleteSite asks the agent to remove a site.
func (c *Client) DeleteSite(ctx context.Context, req rpc.DeleteSiteReq) error {
	_, err := c.call(ctx, rpc.OpDeleteSite, req)
	return err
}

// SetPHP asks the agent to switch a site's PHP version.
func (c *Client) SetPHP(ctx context.Context, req rpc.SetPHPReq) error {
	_, err := c.call(ctx, rpc.OpSetPHP, req)
	return err
}

// CreateDB asks the agent to create a database + user.
func (c *Client) CreateDB(ctx context.Context, req rpc.CreateDBReq) error {
	_, err := c.call(ctx, rpc.OpCreateDB, req)
	return err
}

// DropDB asks the agent to drop a database + user.
func (c *Client) DropDB(ctx context.Context, req rpc.DropDBReq) error {
	_, err := c.call(ctx, rpc.OpDropDB, req)
	return err
}

// FileList lists a directory within a site's docroot.
func (c *Client) FileList(ctx context.Context, docRoot, path string) ([]rpc.FileEntryDTO, error) {
	raw, err := c.call(ctx, rpc.OpFileList, rpc.FilePathReq{DocRoot: docRoot, Path: path})
	if err != nil {
		return nil, err
	}
	var resp rpc.FileListResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	return resp.Entries, nil
}

// FileRead returns a text file's contents.
func (c *Client) FileRead(ctx context.Context, docRoot, path string) (string, error) {
	raw, err := c.call(ctx, rpc.OpFileRead, rpc.FilePathReq{DocRoot: docRoot, Path: path})
	if err != nil {
		return "", err
	}
	var resp rpc.FileReadResp
	if err := json.Unmarshal(raw, &resp); err != nil {
		return "", err
	}
	return resp.Content, nil
}

// FileWrite saves text content to a file.
func (c *Client) FileWrite(ctx context.Context, req rpc.FileWriteReq) error {
	_, err := c.call(ctx, rpc.OpFileWrite, req)
	return err
}

// FileMkdir creates a directory.
func (c *Client) FileMkdir(ctx context.Context, req rpc.FileMkdirReq) error {
	_, err := c.call(ctx, rpc.OpFileMkdir, req)
	return err
}

// FileDelete removes a file or directory.
func (c *Client) FileDelete(ctx context.Context, docRoot, path string) error {
	_, err := c.call(ctx, rpc.OpFileDelete, rpc.FilePathReq{DocRoot: docRoot, Path: path})
	return err
}

// FileUpload writes base64-encoded bytes to a file.
func (c *Client) FileUpload(ctx context.Context, req rpc.FileUploadReq) error {
	_, err := c.call(ctx, rpc.OpFileUpload, req)
	return err
}

// EnableSSL asks the agent to issue a Let's Encrypt cert and switch the site to HTTPS.
func (c *Client) EnableSSL(ctx context.Context, req rpc.EnableSSLReq) error {
	_, err := c.call(ctx, rpc.OpEnableSSL, req)
	return err
}

// DNSApply regenerates a zone from its full record set.
func (c *Client) DNSApply(ctx context.Context, req rpc.DNSApplyReq) error {
	_, err := c.call(ctx, rpc.OpDNSApply, req)
	return err
}

// DNSRemove deletes a zone.
func (c *Client) DNSRemove(ctx context.Context, domain string) error {
	_, err := c.call(ctx, rpc.OpDNSRemove, rpc.DNSRemoveReq{Domain: domain})
	return err
}

// CreateMailbox asks the agent to provision a virtual mailbox.
func (c *Client) CreateMailbox(ctx context.Context, req rpc.CreateMboxReq) error {
	_, err := c.call(ctx, rpc.OpCreateMbox, req)
	return err
}

// DropMailbox asks the agent to remove a virtual mailbox.
func (c *Client) DropMailbox(ctx context.Context, address string) error {
	_, err := c.call(ctx, rpc.OpDropMbox, rpc.DropMboxReq{Address: address})
	return err
}
