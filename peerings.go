package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const peeringPath = "/api/v1/vpc/peerings"

// States of a Peering.
const (
	PeeringPending  = "pending_acceptance"
	PeeringActive   = "active"
	PeeringRejected = "rejected"
)

// Peering connects two VPCs of one region privately. Their address ranges must
// not overlap. It carries no traffic until it is accepted, and does not lead on
// to a third VPC.
type Peering struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	RequesterVPCID string `json:"requester_vpc_id"`
	AccepterVPCID  string `json:"accepter_vpc_id"`
	Status         string `json:"status"`
}

// PeeringCreate asks for a peering. It cannot be changed later.
type PeeringCreate struct {
	Name           string `json:"name"`
	RequesterVPCID string `json:"requester_vpc_id"` // one of the account's own
	AccepterVPCID  string `json:"accepter_vpc_id"`
}

// Peerings manages connections between VPCs.
type Peerings struct{ c *Client }

func peering(id string) string { return peeringPath + "/" + url.PathEscape(id) }

// Get reads one peering, from either side. The other account sees it once it has
// accepted.
func (s *Peerings) Get(ctx context.Context, id string) (*Peering, error) {
	return call[*Peering](ctx, s.c, http.MethodGet, peering(id), nil)
}

// List reads the peerings of a VPC, or of the whole account when vpcID is empty.
func (s *Peerings) List(ctx context.Context, vpcID string) ([]Peering, error) {
	return list[Peering](ctx, s.c, peeringPath, inVPC(vpcID))
}

// Create asks for a peering. When the other VPC is not in this account it also
// returns the code that the other account accepts with. The API shows the code
// this once, and it works for 7 days.
func (s *Peerings) Create(ctx context.Context, in PeeringCreate) (*Peering, string, error) {
	out, err := call[struct {
		Peering *Peering `json:"peering"`
		Code    string   `json:"approval_code"`
	}](ctx, s.c, http.MethodPost, peeringPath, in)
	return out.Peering, out.Code, err
}

// Accept turns on a peering between two VPCs of this account.
func (s *Peerings) Accept(ctx context.Context, id string) (*Peering, error) {
	return call[*Peering](ctx, s.c, http.MethodPost, peering(id)+"/accept", nil)
}

// AcceptWithCode turns on a peering that another account asked for.
func (s *Peerings) AcceptWithCode(ctx context.Context, code string) (*Peering, error) {
	return call[*Peering](ctx, s.c, http.MethodPost, peeringPath+"/accept", map[string]string{"code": code})
}

// Delete ends a peering, from either side.
func (s *Peerings) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, peering(id))
}
