package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

const networkACLPath = "/api/v1/vpc/nacls"

// NetworkACL is a firewall for whole subnets. It is checked before the security
// groups of what is in them, and denies what no rule allows.
type NetworkACL struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	VPCID     string `json:"vpc_id"`
	IsDefault bool   `json:"is_default"`
}

// NetworkACLCreate is a new ACL. Only its name can change later.
type NetworkACLCreate struct {
	Name  string `json:"name"`
	VPCID string `json:"vpc_id"`
}

// NetworkACLRule is one numbered rule. The first rule that matches decides, from
// the lowest number up, separately for each direction.
type NetworkACLRule struct {
	ID           string `json:"id"`
	NetworkACLID string `json:"nacl_id"`
	NetworkACLRuleInput
}

// NetworkACLRuleInput is a new rule. It cannot be changed later.
type NetworkACLRuleInput struct {
	Number    int    `json:"rule_number"` // 1 to 32766
	Direction string `json:"direction"`
	Action    string `json:"action"`
	CIDR      string `json:"cidr"`
	Protocol  string `json:"protocol"`  // tcp, udp, icmp or all
	PortFrom  int    `json:"port_from"` // 0 for all ports
	PortTo    int    `json:"port_to"`
}

// NetworkACLs manages network ACLs, their rules and the subnets they guard.
type NetworkACLs struct{ c *Client }

func aclPath(id string) string { return networkACLPath + "/" + url.PathEscape(id) }

// Get reads one ACL.
func (s *NetworkACLs) Get(ctx context.Context, id string) (*NetworkACL, error) {
	return call[*NetworkACL](ctx, s.c, http.MethodGet, aclPath(id), nil)
}

// List reads the account's ACLs.
func (s *NetworkACLs) List(ctx context.Context) ([]NetworkACL, error) {
	return list[NetworkACL](ctx, s.c, networkACLPath, url.Values{})
}

// Create makes an ACL without rules. It does nothing until it is associated
// with a subnet.
func (s *NetworkACLs) Create(ctx context.Context, in NetworkACLCreate) (*NetworkACL, error) {
	return call[*NetworkACL](ctx, s.c, http.MethodPost, networkACLPath, in)
}

// Rename changes an ACL's name.
func (s *NetworkACLs) Rename(ctx context.Context, id, name string) (*NetworkACL, error) {
	return call[*NetworkACL](ctx, s.c, http.MethodPut, aclPath(id), map[string]string{"name": name})
}

// Delete deletes an ACL and its rules. Its subnets are then open to what their
// security groups allow.
func (s *NetworkACLs) Delete(ctx context.Context, id string) error {
	return unlessGone(s.c.remove(ctx, aclPath(id)), func() error { _, err := s.Get(ctx, id); return err })
}

// Rules reads an ACL's rules in the order they are checked.
func (s *NetworkACLs) Rules(ctx context.Context, id string) ([]NetworkACLRule, error) {
	return call[[]NetworkACLRule](ctx, s.c, http.MethodGet, aclPath(id)+"/rules", nil)
}

// GetRule reads one rule. IsNotFound tells whether the rule, or its whole ACL,
// is gone.
func (s *NetworkACLs) GetRule(ctx context.Context, id, ruleID string) (*NetworkACLRule, error) {
	rows, err := s.Rules(ctx, id)
	return pick(rows, err, "network ACL rule", aclPath(id)+"/rules", func(r NetworkACLRule) bool { return r.ID == ruleID })
}

// AddRule adds a rule. A number can be used once for each direction.
func (s *NetworkACLs) AddRule(ctx context.Context, id string, in NetworkACLRuleInput) (*NetworkACLRule, error) {
	return call[*NetworkACLRule](ctx, s.c, http.MethodPost, aclPath(id)+"/rules", in)
}

// DeleteRule deletes a rule.
func (s *NetworkACLs) DeleteRule(ctx context.Context, id, ruleID string) error {
	return unlessGone(s.c.remove(ctx, aclPath(id)+"/rules/"+url.PathEscape(ruleID)),
		func() error { _, err := s.GetRule(ctx, id, ruleID); return err })
}

// Associated reports whether an ACL guards a subnet. IsNotFound tells whether
// the ACL is gone.
func (s *NetworkACLs) Associated(ctx context.Context, id, subnetID string) (bool, error) {
	rows, err := call[[]struct {
		SubnetID string `json:"subnet_id"`
	}](ctx, s.c, http.MethodGet, aclPath(id)+"/associations", nil)
	for _, r := range rows {
		if r.SubnetID == subnetID {
			return true, nil
		}
	}
	return false, err
}

// Associate makes an ACL guard a subnet of its VPC. A subnet has at most one,
// and the VPC must have network ACLs turned on: see VPCs.SetNetworkACLs.
func (s *NetworkACLs) Associate(ctx context.Context, id, subnetID string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPost, aclPath(id)+"/associations", map[string]string{"subnet_id": subnetID})
	return err
}

// Disassociate takes an ACL off a subnet.
func (s *NetworkACLs) Disassociate(ctx context.Context, id, subnetID string) error {
	return unlessGone(s.c.remove(ctx, aclPath(id)+"/associations/"+url.PathEscape(subnetID)), func() error {
		on, err := s.Associated(ctx, id, subnetID)
		if err == nil && !on {
			err = &Error{Status: http.StatusNotFound, Code: "NotFound", Message: "association not found", Method: http.MethodGet, Path: aclPath(id) + "/associations"}
		}
		return err
	})
}

// unlessGone decides about a failed delete. These routes answer 400, not 404, for
// what is already gone, so look answers instead.
func unlessGone(err error, look func() error) error {
	if err != nil && IsNotFound(look()) {
		return nil
	}
	return err
}
