package datadack

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

const ipSetPath = "/api/v1/vpc/ipsets"

// Address families of an IPSet.
const (
	IPv4 = "ipv4"
	IPv6 = "ipv6"
)

// IPSet is a named list of networks for security group rules. It belongs to the
// account, not to a VPC.
type IPSet struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	IPVersion   string       `json:"ip_version"`
	Entries     []IPSetEntry `json:"entries"`
}

// IPSetEntry is one network of a set.
type IPSetEntry struct {
	ID string `json:"id,omitempty"`
	// CIDR is a network's first address and length. A single address ends in
	// /32 or /128.
	CIDR    string `json:"cidr"`
	Comment string `json:"comment"`
}

// IPSetCreate is a new, empty set.
type IPSetCreate struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	IPVersion   string `json:"ip_version"`
}

// IPSetUpdate changes the fields that are set. A description can be replaced but
// not emptied.
type IPSetUpdate struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// ManagedIPSet is a list that DataDack keeps up to date, such as the addresses
// of a CDN. Its ID works in rules as an IPSet's does.
type ManagedIPSet struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	Provider    string `json:"provider"`
	Name        string `json:"name"`
	Description string `json:"description"`
	IPVersion   string `json:"ip_version"`
	EntryCount  int    `json:"entry_count"`
}

// IPSets manages lists of networks.
type IPSets struct{ c *Client }

func ipSet(id string) string { return ipSetPath + "/" + url.PathEscape(id) }

// Get reads one set with its entries.
func (s *IPSets) Get(ctx context.Context, id string) (*IPSet, error) {
	return call[*IPSet](ctx, s.c, http.MethodGet, ipSet(id), nil)
}

// List reads the account's sets with their entries.
func (s *IPSets) List(ctx context.Context) ([]IPSet, error) {
	return list[IPSet](ctx, s.c, ipSetPath, url.Values{})
}

// Managed reads the sets that DataDack keeps up to date.
func (s *IPSets) Managed(ctx context.Context) ([]ManagedIPSet, error) {
	return call[[]ManagedIPSet](ctx, s.c, http.MethodGet, ipSetPath+"/managed", nil)
}

// Create makes an empty set.
func (s *IPSets) Create(ctx context.Context, in IPSetCreate) (*IPSet, error) {
	return call[*IPSet](ctx, s.c, http.MethodPost, ipSetPath, in)
}

// Update changes a set's name or description.
func (s *IPSets) Update(ctx context.Context, id string, in IPSetUpdate) (*IPSet, error) {
	return call[*IPSet](ctx, s.c, http.MethodPut, ipSet(id), in)
}

// AddEntries adds networks. Those that are in the set already keep their
// comment. The API takes the valid ones even when others are not, and the error
// then names the others.
func (s *IPSets) AddEntries(ctx context.Context, id string, entries []IPSetEntry) error {
	out, err := call[struct {
		Invalid []string `json:"invalid"`
	}](ctx, s.c, http.MethodPost, ipSet(id)+"/entries", map[string]any{"entries": entries})
	if err == nil && len(out.Invalid) > 0 {
		err = fmt.Errorf("not added to the IP set: %s", strings.Join(out.Invalid, "; "))
	}
	return err
}

// DeleteEntry takes one network out of a set.
func (s *IPSets) DeleteEntry(ctx context.Context, id, entryID string) error {
	return s.c.remove(ctx, ipSet(id)+"/entries/"+url.PathEscape(entryID))
}

// Delete deletes a set. It is refused while a security group rule uses it.
func (s *IPSets) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, ipSet(id))
}
