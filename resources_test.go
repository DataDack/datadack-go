package datadack_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func connect(t *testing.T) (*datadacktest.Server, *datadack.Client, context.Context) {
	t.Helper()
	s := datadacktest.New(t)
	key, err := datadack.NewAccessKey(datadacktest.AccessKey)
	if err != nil {
		t.Fatal(err)
	}
	c, err := datadack.New(datadack.Config{Credential: key, Endpoint: s.URL, PollInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	return s, c, t.Context()
}

func must[T any](t *testing.T) func(T, error) T {
	return func(v T, err error) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func network(t *testing.T, c *datadack.Client, ctx context.Context) *datadack.VPC {
	t.Helper()
	v := must[*datadack.VPC](t)(c.VPCs.Create(ctx, datadack.VPCCreate{Name: "shop", CIDR: "10.0.0.0/16", Region: datadacktest.Region}))
	return must[*datadack.VPC](t)(c.VPCs.WaitAvailable(ctx, v.ID))
}

func TestVPCLifecycle(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	if v.Status != datadack.StatusAvailable || v.Name != "shop" || !v.EnableDNS {
		t.Errorf("%+v", v)
	}
	off, group := false, "0d000000-0000-7000-8000-000000000001"
	v = must[*datadack.VPC](t)(c.VPCs.Update(ctx, v.ID, datadack.VPCUpdate{Name: "store", EnableDNS: &off, ResourceGroupID: &group}))
	if v.Name != "store" || v.EnableDNS || v.ResourceGroupID != group {
		t.Errorf("%+v", v)
	}
	none := ""
	if v = must[*datadack.VPC](t)(c.VPCs.Update(ctx, v.ID, datadack.VPCUpdate{ResourceGroupID: &none})); v.ResourceGroupID != "" || v.Name != "store" {
		t.Errorf("%+v", v)
	}
	if err := errors.Join(c.VPCs.Delete(ctx, v.ID), c.VPCs.WaitGone(ctx, v.ID), c.VPCs.Delete(ctx, v.ID)); err != nil {
		t.Error("deleting twice is a success:", err)
	}
	for _, kind := range []string{"vpc", "group", "rule", "table", "router"} {
		if left := s.All(kind); len(left) > 0 {
			t.Errorf("the VPC left behind: %s %v", kind, left)
		}
	}
}

func TestContentsLeavesOutWhatEveryVPCHas(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	if got := must[[]datadack.Content](t)(c.VPCs.Contents(ctx, v.ID)); len(got) != 0 {
		t.Errorf("a new VPC holds %v", got)
	}
	s.Put("group", datadacktest.Object{"vpc_id": v.ID, "name": "manual"})
	s.Put("table", datadacktest.Object{"vpc_id": v.ID, "name": "extra", "is_main": false})
	s.Put("vm", datadacktest.Object{"vpc_id": v.ID, "name": "web-1", "status": "running"})
	var kinds []string
	for _, it := range must[[]datadack.Content](t)(c.VPCs.Contents(ctx, v.ID)) {
		kinds = append(kinds, it.Kind+" "+it.Name)
	}
	if want := []string{"route_tables extra", "security_groups manual", "vms web-1"}; !slices.Equal(kinds, want) {
		t.Errorf("got %v, want %v", kinds, want)
	}
	if err := c.VPCs.Delete(ctx, v.ID); err == nil {
		t.Error("a VPC with a VM was deleted")
	}
}

func TestLostAnswerCreatesOneVPC(t *testing.T) {
	s, c, ctx := connect(t)
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/api/v1/vpc/networks", Lose: true})
	network(t, c, ctx)
	if n := len(s.All("vpc")); n != 1 {
		t.Errorf("%d VPCs were created", n)
	}
}

func TestWaiting(t *testing.T) {
	s, c, ctx := connect(t)
	s.FailProvisioning("no capacity")
	in := datadack.VPCCreate{CIDR: "10.0.0.0/16", Region: datadacktest.Region}
	v := must[*datadack.VPC](t)(c.VPCs.Create(ctx, in))
	_, err := c.VPCs.WaitAvailable(ctx, v.ID)
	var se *datadack.StateError
	if !errors.As(err, &se) || se.Status != "failed" || !strings.Contains(err.Error(), "no capacity") {
		t.Errorf("%v", err)
	}
	s.FailProvisioning("")
	s.Looks(1 << 30)
	v = must[*datadack.VPC](t)(c.VPCs.Create(ctx, in))
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := c.VPCs.WaitAvailable(short, v.ID); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), v.ID) {
		t.Errorf("%v", err)
	}
	// A read that fails with a 404 is not a finished deletion.
	s.Looks(0)
	s.Inject(datadacktest.Fault{Method: "GET", Path: "/api/v1/vpc/networks/", Status: 404, Message: "could not complete (ref 1)"})
	if err := c.VPCs.WaitGone(ctx, v.ID); err == nil {
		t.Error("a failed read counted as gone")
	}
}

func TestSubnetLifecycle(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	zone := must[*datadack.Zone](t)(c.Zones.ByCode(ctx, datadacktest.ZoneB))
	sub := must[*datadack.Subnet](t)(c.Subnets.Create(ctx, datadack.SubnetCreate{VPCID: v.ID, CIDR: "10.0.1.0/24", Region: v.Region, AvailabilityZoneID: zone.ID, IsPublic: true}))
	sub = must[*datadack.Subnet](t)(c.Subnets.WaitAvailable(ctx, sub.ID))
	if !sub.IsPublic || sub.GatewayIP == "" || sub.Name == "" {
		t.Errorf("%+v", sub)
	}
	if sub = must[*datadack.Subnet](t)(c.Subnets.Update(ctx, sub.ID, datadack.SubnetUpdate{Name: "front"})); sub.Name != "front" {
		t.Errorf("%+v", sub)
	}
	if err := errors.Join(c.Subnets.Delete(ctx, sub.ID), c.Subnets.WaitGone(ctx, sub.ID)); err != nil {
		t.Error(err)
	}
	if _, err := c.Zones.ByCode(ctx, "mars-1"); err == nil || !strings.Contains(err.Error(), datadacktest.ZoneA) {
		t.Errorf("the error should list the zones: %v", err)
	}
}

func TestSecurityGroupRules(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	g := must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: "web", VPCID: v.ID}))
	if len(g.Rules) != 1 || g.Rules[0].Direction != datadack.Outbound {
		t.Errorf("a new group has one outbound rule: %+v", g.Rules)
	}
	port := 443
	in := datadack.SecurityGroupRuleInput{Direction: datadack.Inbound, Protocol: "tcp", Ports: &datadack.PortRange{From: &port, To: &port},
		Peer: datadack.Peer{Type: datadack.PeerCIDR, CIDR: "0.0.0.0/0"}, Action: datadack.ActionAllow}
	r := must[*datadack.SecurityGroupRule](t)(c.SecurityGroups.AddRule(ctx, g.ID, in))
	_, err := c.SecurityGroups.AddRule(ctx, g.ID, in)
	var ae *datadack.Error
	if !errors.As(err, &ae) || ae.ExistingRuleID != r.ID {
		t.Errorf("%v", err)
	}
	in.Action = datadack.ActionDeny
	if up := must[*datadack.SecurityGroupRule](t)(c.SecurityGroups.UpdateRule(ctx, g.ID, r.ID, in)); up.ID != r.ID || up.Action != "deny" {
		t.Errorf("%+v", up)
	}
	if err := c.SecurityGroups.DeleteRule(ctx, g.ID, r.ID); err != nil {
		t.Error(err)
	}
	if _, err := c.SecurityGroups.GetRule(ctx, g.ID, r.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
	if err := c.SecurityGroups.Delete(ctx, g.ID); err != nil {
		t.Error(err)
	}
	if _, err := c.SecurityGroups.GetRule(ctx, g.ID, r.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
}

func TestAccountChoice(t *testing.T) {
	s, c, ctx := connect(t)
	s.SetAccounts(datadacktest.Object{"id": "a1", "name": "One"}, datadacktest.Object{"id": "a2", "name": "Two"})
	if _, err := c.Account(ctx); err == nil || !strings.Contains(err.Error(), "a2  Two") {
		t.Errorf("the error should list the accounts: %v", err)
	}
	s.SetAccounts(datadacktest.Object{"id": "a1", "name": "One"})
	if got, err := c.Account(ctx); got != "a1" || err != nil {
		t.Errorf("%q %v", got, err)
	}
}

func TestListsReadEveryPage(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	for i := range 230 {
		s.Put("subnet", datadacktest.Object{"vpc_id": v.ID, "name": fmt.Sprint("s", i)})
	}
	s.Put("subnet", datadacktest.Object{"vpc_id": "another", "name": "other"})
	if n := len(must[[]datadack.Subnet](t)(c.Subnets.List(ctx, v.ID))); n != 230 {
		t.Errorf("%d subnets of the VPC, want 230", n)
	}
	if n := len(must[[]datadack.Subnet](t)(c.Subnets.List(ctx, ""))); n != 231 {
		t.Errorf("%d subnets in all, want 231", n)
	}
	if n := len(must[[]datadack.VPC](t)(c.VPCs.List(ctx))); n != 1 {
		t.Errorf("%d VPCs", n)
	}
	if g := must[[]datadack.SecurityGroup](t)(c.SecurityGroups.List(ctx, v.ID)); len(g) != 1 || !g[0].IsDefault {
		t.Errorf("%+v", g)
	}
}
