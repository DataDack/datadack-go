package datadack

import (
	"context"
	"net/http"
	"net/url"
)

const securityGroupPath = "/api/v1/vpc/securitygroups"

// SecurityGroup is a set of firewall rules for the resources it is attached to.
type SecurityGroup struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	VPCID       string `json:"vpc_id"` // empty for a group outside any VPC
	// IsDefault marks the group each VPC is made with. It lives and goes with
	// the VPC.
	IsDefault bool                `json:"is_default"`
	Rules     []SecurityGroupRule `json:"rules"`
}

// SecurityGroupCreate is a new group. The API gives it one rule, which allows
// all outbound traffic.
type SecurityGroupCreate struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	VPCID       string `json:"vpc_id,omitempty"`
}

// SecurityGroupUpdate changes the fields that are set. A description can be
// replaced but not emptied.
type SecurityGroupUpdate struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// Values of a rule's fields.
const (
	Inbound  = "inbound"
	Outbound = "outbound"

	ActionAllow = "allow"
	ActionDeny  = "deny"

	PeerCIDR          = "cidr"
	PeerSecurityGroup = "security_group"
	PeerIPSet         = "ip_set"
)

// PortRange is empty for all ports.
type PortRange struct {
	From *int `json:"from"`
	To   *int `json:"to"`
}

// Peer is the other side of the traffic: where it comes from for an inbound
// rule, where it goes for an outbound one. Exactly one field after Type is set.
type Peer struct {
	Type            string `json:"type"`
	CIDR            string `json:"cidr,omitempty"`
	SecurityGroupID string `json:"security_group_id,omitempty"`
	IPSetID         string `json:"ip_set_id,omitempty"`
}

// SecurityGroupRule is one rule of a group.
type SecurityGroupRule struct {
	ID              string     `json:"id"`
	SecurityGroupID string     `json:"security_group_id"`
	Direction       string     `json:"direction"`
	Protocol        string     `json:"protocol"` // tcp, udp, icmp, icmpv6 or all
	Ports           *PortRange `json:"ports"`    // tcp and udp only
	ICMPType        *int       `json:"icmp_type"`
	Peer            Peer       `json:"peer"`
	Action          string     `json:"action"`
	Description     string     `json:"description"`
}

// SecurityGroupRuleInput is the whole of a new or changed rule.
type SecurityGroupRuleInput struct {
	Direction   string     `json:"direction"`
	Protocol    string     `json:"protocol"`
	Ports       *PortRange `json:"ports,omitempty"`     // nil for all ports
	ICMPType    *int       `json:"icmp_type,omitempty"` // nil for all types
	Peer        Peer       `json:"peer"`
	Action      string     `json:"action"`
	Description string     `json:"description"`
}

// SecurityGroups manages firewall groups and their rules.
type SecurityGroups struct{ c *Client }

// Get reads one group with its rules.
func (s *SecurityGroups) Get(ctx context.Context, id string) (*SecurityGroup, error) {
	return call[*SecurityGroup](ctx, s.c, http.MethodGet, groupPath(id), nil)
}

// List reads the groups of a VPC, or of the whole account when vpcID is empty.
func (s *SecurityGroups) List(ctx context.Context, vpcID string) ([]SecurityGroup, error) {
	return list[SecurityGroup](ctx, s.c, securityGroupPath, inVPC(vpcID))
}

// Create makes a group. It is ready at once.
func (s *SecurityGroups) Create(ctx context.Context, in SecurityGroupCreate) (*SecurityGroup, error) {
	return call[*SecurityGroup](ctx, s.c, http.MethodPost, securityGroupPath, in)
}

// Update changes a group's name or description.
func (s *SecurityGroups) Update(ctx context.Context, id string, in SecurityGroupUpdate) (*SecurityGroup, error) {
	return call[*SecurityGroup](ctx, s.c, http.MethodPut, groupPath(id), in)
}

// Delete deletes a group and its rules. It is refused while something uses the
// group, and for a VPC's default group.
func (s *SecurityGroups) Delete(ctx context.Context, id string) error {
	return s.c.remove(ctx, groupPath(id))
}

// GetRule reads one rule. IsNotFound tells whether the rule, or its whole
// group, is gone.
func (s *SecurityGroups) GetRule(ctx context.Context, groupID, ruleID string) (*SecurityGroupRule, error) {
	out, err := call[struct {
		Rules []SecurityGroupRule `json:"rules"`
	}](ctx, s.c, http.MethodGet, groupPath(groupID)+"/rules", nil)
	if err != nil {
		return nil, err
	}
	for _, r := range out.Rules {
		if r.ID == ruleID {
			return &r, nil
		}
	}
	return nil, &Error{Status: http.StatusNotFound, Code: "NotFound", Message: "rule not found",
		Method: http.MethodGet, Path: groupPath(groupID) + "/rules"}
}

// AddRule adds a rule. One that already exists is refused, and the error's
// ExistingRuleID names it.
func (s *SecurityGroups) AddRule(ctx context.Context, groupID string, in SecurityGroupRuleInput) (*SecurityGroupRule, error) {
	return call[*SecurityGroupRule](ctx, s.c, http.MethodPost, groupPath(groupID)+"/rules", in)
}

// UpdateRule replaces a rule and keeps its id.
func (s *SecurityGroups) UpdateRule(ctx context.Context, groupID, ruleID string, in SecurityGroupRuleInput) (*SecurityGroupRule, error) {
	return call[*SecurityGroupRule](ctx, s.c, http.MethodPut, groupPath(groupID)+"/rules/"+url.PathEscape(ruleID), in)
}

// DeleteRule deletes a rule.
func (s *SecurityGroups) DeleteRule(ctx context.Context, groupID, ruleID string) error {
	return s.c.remove(ctx, groupPath(groupID)+"/rules/"+url.PathEscape(ruleID))
}

func groupPath(id string) string { return securityGroupPath + "/" + url.PathEscape(id) }
