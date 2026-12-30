package datadack

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

const domainPath = "/api/v1/domains/registrar"

// StatusVerified is the state of a Domain whose ownership is proved. Before, it
// is StatusPending or StatusFailed.
const StatusVerified = "verified"

// Domain is a domain name that an account says it owns. Once a DNS record has
// proved it, the account can use the domain and all names below it. DataDack
// neither sells domains nor hosts their DNS.
type Domain struct {
	ID     string `json:"id"`
	Name   string `json:"domain"`
	Status string `json:"status"`
	// LastError is what the last look at the DNS found instead of the record.
	LastError string `json:"last_error"`
	// Verification is the record that proves the ownership.
	Verification struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Value string `json:"value"`
	} `json:"verification"`
	// Routing is where names of the domain must point to be served by DataDack:
	// a CNAME to CNAMETarget or, for the domain itself, an A record.
	Routing struct {
		CNAMETarget string `json:"cname_target"`
		Address     string `json:"a_value"`
	} `json:"routing"`
	Hostnames []struct {
		Hostname string `json:"hostname"`
	} `json:"hostnames"`
}

// Domains manages the domains of an account.
type Domains struct{ c *Client }

func domain(name string) string { return domainPath + "/" + url.PathEscape(name) }

// Get reads one domain by its name.
func (s *Domains) Get(ctx context.Context, name string) (*Domain, error) {
	return call[*Domain](ctx, s.c, http.MethodGet, domain(name), nil)
}

// List reads all domains of the account.
func (s *Domains) List(ctx context.Context) ([]Domain, error) {
	return call[[]Domain](ctx, s.c, http.MethodGet, domainPath, nil)
}

// Create adds a domain. When the account has it already, that one is returned.
func (s *Domains) Create(ctx context.Context, name string) (*Domain, error) {
	return call[*Domain](ctx, s.c, http.MethodPost, domainPath, map[string]string{"domain": name})
}

// Delete removes a domain that no hostname uses.
func (s *Domains) Delete(ctx context.Context, name string) error {
	return s.c.remove(ctx, domain(name))
}

// Verify looks for the DNS record now. A record that is not there is not an
// error: Status and LastError say so. The API takes one look in 10 seconds.
func (s *Domains) Verify(ctx context.Context, name string) (*Domain, error) {
	return call[*Domain](ctx, s.c, http.MethodPost, domain(name)+"/verify", nil)
}

// WaitVerified looks for the DNS record until it is there, or ctx ends.
func (s *Domains) WaitVerified(ctx context.Context, name string) (*Domain, error) {
	last := &Domain{Status: StatusPending}
	for {
		v, err := s.Verify(ctx, name)
		var e *Error
		switch {
		case err == nil && v.Status == StatusVerified:
			return v, nil
		case err == nil:
			last = v
		case !errors.As(err, &e) || e.Status != http.StatusTooManyRequests:
			if ctx.Err() == nil {
				return nil, err
			}
		}
		if s.c.sleep(ctx, 4*s.c.cfg.PollInterval) != nil {
			return last, &StateError{Resource: "domain", ID: name, Status: last.Status, Reason: last.LastError}
		}
	}
}
