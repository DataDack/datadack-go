package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const sshKeyPath = "/api/v1/compute/sshkeys"

// SSHKey is a public key that Linux VMs can be created with. It cannot be
// changed.
type SSHKey struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	PublicKey   string `json:"public_key"`
	Fingerprint string `json:"fingerprint"`
}

// SSHKeyCreate is a new key.
//
// An account cannot save the same key twice, not even after deleting the first
// one: the API then answers 500.
type SSHKeyCreate struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// SSHKeys manages the public keys that VMs are created with.
type SSHKeys struct{ c *Client }

// Get reads one key.
func (s *SSHKeys) Get(ctx context.Context, id string) (*SSHKey, error) {
	return call[*SSHKey](ctx, s.c, http.MethodGet, sshKeyPath+"/"+url.PathEscape(id), nil)
}

// List reads the account's keys.
func (s *SSHKeys) List(ctx context.Context) ([]SSHKey, error) {
	return list[SSHKey](ctx, s.c, sshKeyPath, url.Values{})
}

// Create saves a key.
func (s *SSHKeys) Create(ctx context.Context, in SSHKeyCreate) (*SSHKey, error) {
	return call[*SSHKey](ctx, s.c, http.MethodPost, sshKeyPath, in)
}

// Delete deletes a key. VMs that were created with it keep it.
func (s *SSHKeys) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, sshKeyPath+"/"+url.PathEscape(id))
}
