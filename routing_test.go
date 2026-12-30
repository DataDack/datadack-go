package datadack_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func natIn(t *testing.T, c *datadack.Client, vpcID string, in datadack.NATGatewayCreate) *datadack.NATGateway {
	t.Helper()
	if in.SubnetID == "" {
		in.SubnetID = subnetIn(t, c, t.Context(), vpcID, "10.0.1.0/24")
	}
	in.Name = "out"
	v := must[*datadack.NATGateway](t)(c.NATGateways.Create(t.Context(), in))
	return must[*datadack.NATGateway](t)(c.NATGateways.WaitAvailable(t.Context(), v.ID))
}

func TestNATGateway(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	ip := must[*datadack.StaticIP](t)(c.StaticIPs.Create(ctx, datadack.StaticIPCreate{Name: "out", Region: datadacktest.Region, BillingCycle: "hourly"}))
	n := natIn(t, c, v.ID, datadack.NATGatewayCreate{StaticIPID: ip.ID})
	if n.PublicIP != ip.IPAddress || n.VPCID != v.ID || !n.Enabled || n.Connectivity != datadack.NATPublic {
		t.Errorf("%+v", n)
	}
	off := false
	if n = must[*datadack.NATGateway](t)(c.NATGateways.Update(ctx, n.ID, datadack.NATGatewayUpdate{Name: "exit", Enabled: &off})); n.Name != "exit" || n.Enabled {
		t.Errorf("%+v", n)
	}
	if n = must[*datadack.NATGateway](t)(c.NATGateways.Update(ctx, n.ID, datadack.NATGatewayUpdate{Name: "out"})); n.Enabled {
		t.Error("a new name turned the gateway on")
	}
	if err := c.Subnets.Delete(ctx, n.SubnetID); !datadack.IsConflict(err) {
		t.Errorf("deleted the subnet of a gateway: %v", err)
	}
	if err := errors.Join(c.NATGateways.Delete(ctx, n.ID), c.NATGateways.WaitGone(ctx, n.ID), c.NATGateways.Delete(ctx, n.ID)); err != nil {
		t.Error(err)
	}
	if ip = must[*datadack.StaticIP](t)(c.StaticIPs.Get(ctx, ip.ID)); ip.AttachedID != "" {
		t.Errorf("the address is still taken: %+v", ip)
	}

	n = natIn(t, c, v.ID, datadack.NATGatewayCreate{SubnetID: n.SubnetID})
	if n.StaticIPID == "" || n.PublicIP == "" {
		t.Errorf("%+v", n)
	}
	if err := errors.Join(c.NATGateways.Delete(ctx, n.ID), c.NATGateways.WaitGone(ctx, n.ID)); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.StaticIP](t)(c.StaticIPs.List(ctx)); len(rows) != 1 {
		t.Errorf("the gateway's own address stayed: %+v", rows)
	}
}

func TestRouteTable(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	nat := natIn(t, c, v.ID, datadack.NATGatewayCreate{})
	app := subnetIn(t, c, ctx, v.ID, "10.0.2.0/24")
	table := must[*datadack.RouteTable](t)(c.RouteTables.Create(ctx, datadack.RouteTableCreate{Name: "private", VPCID: v.ID}))
	if table.IsMain || len(table.Routes) != 1 || table.Routes[0].Type != datadack.RouteLocal {
		t.Errorf("%+v", table)
	}
	route := must[*datadack.Route](t)(c.RouteTables.AddRoute(ctx, table.ID, datadack.RouteInput{DestinationCIDR: "0.0.0.0/0", RouteTarget: datadack.RouteTarget{Type: datadack.RouteNATGateway, ID: nat.ID}}))
	if _, err := c.RouteTables.AddRoute(ctx, table.ID, route.RouteInput); err == nil {
		t.Error("two routes for one destination")
	}
	other := natIn(t, c, v.ID, datadack.NATGatewayCreate{SubnetID: app})
	if route = must[*datadack.Route](t)(c.RouteTables.SetRouteTarget(ctx, table.ID, route.ID, datadack.RouteTarget{Type: datadack.RouteNATGateway, ID: other.ID})); route.RouteTarget.ID != other.ID || route.DestinationCIDR != "0.0.0.0/0" {
		t.Errorf("%+v", route)
	}
	if got := must[*datadack.Route](t)(c.RouteTables.GetRoute(ctx, table.ID, route.ID)); *got != *route {
		t.Errorf("%+v", got)
	}

	if err := c.RouteTables.SetSubnets(ctx, table.ID, []string{app}); err != nil {
		t.Fatal(err)
	}
	second := must[*datadack.RouteTable](t)(c.RouteTables.Create(ctx, datadack.RouteTableCreate{Name: "second", VPCID: v.ID}))
	if err := c.RouteTables.SetSubnets(ctx, second.ID, []string{app}); err != nil {
		t.Fatal(err)
	}
	table, second = must[*datadack.RouteTable](t)(c.RouteTables.Get(ctx, table.ID)), must[*datadack.RouteTable](t)(c.RouteTables.Get(ctx, second.ID))
	if len(table.SubnetIDs()) != 0 || !slices.Equal(second.SubnetIDs(), []string{app}) {
		t.Errorf("the subnet did not move: %v %v", table.SubnetIDs(), second.SubnetIDs())
	}

	for range 2 { // the API answers 400 the second time
		if err := errors.Join(c.RouteTables.DeleteRoute(ctx, table.ID, route.ID), c.RouteTables.Delete(ctx, second.ID)); err != nil {
			t.Error(err)
		}
	}
	for _, main := range must[[]datadack.RouteTable](t)(c.RouteTables.List(ctx, v.ID)) {
		if err := c.RouteTables.Delete(ctx, main.ID); (err != nil) != main.IsMain {
			t.Errorf("%+v: %v", main, err)
		}
	}
}

func vpnGateway(t *testing.T, c *datadack.Client, in datadack.VPNGatewayCreate) *datadack.VPNGateway {
	t.Helper()
	in.Name = "vpn"
	g := must[*datadack.VPNGateway](t)(c.VPNs.CreateGateway(t.Context(), in))
	return must[*datadack.VPNGateway](t)(c.VPNs.WaitGateway(t.Context(), g.ID))
}

func TestVPNForDevices(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	nat := natIn(t, c, v.ID, datadack.NATGatewayCreate{})
	g := vpnGateway(t, c, datadack.VPNGatewayCreate{VPCID: v.ID, Type: datadack.VPNOpenVPN, NATGatewayID: nat.ID})
	if g.PublicIP != nat.PublicIP || g.ListenPort != 1194 || g.Protocol != "udp" || g.ClientCIDR == "" {
		t.Errorf("%+v", g)
	}
	if err := c.NATGateways.Delete(ctx, nat.ID); err == nil {
		t.Error("deleted the NAT gateway of a VPN")
	}
	u := must[*datadack.VPNUser](t)(c.VPNs.CreateUser(ctx, g.ID, datadack.VPNUserCreate{Name: "laptop"}))
	if u.InternetRouting() != datadack.InternetInherit || u.Address == "" {
		t.Errorf("%+v", u)
	}
	for _, to := range []string{datadack.InternetOn, datadack.InternetOff, datadack.InternetInherit} {
		if u = must[*datadack.VPNUser](t)(c.VPNs.SetUserInternetRouting(ctx, g.ID, u.ID, to)); u.InternetRouting() != to {
			t.Errorf("%s: %+v", to, u)
		}
		if file := must[string](t)(c.VPNs.UserConfiguration(ctx, g.ID, u.ID)); strings.Contains(file, "0.0.0.0/0") != (to == datadack.InternetOn) {
			t.Errorf("%s: %s", to, file)
		}
	}
	// A removed OpenVPN user stays in the list as revoked.
	if err := errors.Join(c.VPNs.DeleteUser(ctx, g.ID, u.ID), c.VPNs.DeleteUser(ctx, g.ID, u.ID)); err != nil {
		t.Error(err)
	}
	if _, err := c.VPNs.GetUser(ctx, g.ID, u.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
	if err := errors.Join(c.VPNs.DeleteGateway(ctx, g.ID), c.VPNs.WaitGatewayGone(ctx, g.ID), c.VPNs.DeleteUser(ctx, g.ID, u.ID), c.NATGateways.Delete(ctx, nat.ID)); err != nil {
		t.Error(err)
	}
}

func TestVPNConnection(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	// The fake fails the test if this would create a NAT gateway.
	g := vpnGateway(t, c, datadack.VPNGatewayCreate{VPCID: v.ID, Type: datadack.VPNSiteToSite})
	if g.NATGatewayID != "" || g.PublicIP == "" || g.BGPASN != 64512 {
		t.Errorf("%+v", g)
	}
	office := must[*datadack.CustomerGateway](t)(c.VPNs.CreateCustomerGateway(ctx, datadack.CustomerGatewayCreate{Name: "office", PublicIP: "198.51.100.7"}))
	if office = must[*datadack.CustomerGateway](t)(c.VPNs.RenameCustomerGateway(ctx, office.ID, "Pune")); office.Name != "Pune" {
		t.Errorf("%+v", office)
	}
	in := datadack.VPNConnectionCreate{Name: "office", VPNGatewayID: g.ID, CustomerGatewayID: office.ID, RemoteCIDRs: []string{"192.168.0.0/24"}}
	conn := must[*datadack.VPNConnection](t)(c.VPNs.CreateConnection(ctx, in))
	if conn.SharedSecret == "" {
		t.Error("the made secret was not returned")
	}
	conn = must[*datadack.VPNConnection](t)(c.VPNs.WaitConnection(ctx, conn.ID))
	if conn.SharedSecret != "" || conn.RoutingType != datadack.RoutingStatic || conn.Tunnel.InsideCIDR == "" {
		t.Errorf("%+v", conn)
	}
	conn = must[*datadack.VPNConnection](t)(c.VPNs.UpdateConnection(ctx, conn.ID, datadack.VPNConnectionUpdate{SharedSecret: "another.secret", RemoteCIDRs: []string{"192.168.1.0/24"}}))
	if conn.Status != datadack.StatusPending || !slices.Equal(conn.RemoteCIDRs, []string{"192.168.1.0/24"}) || s.All("vpnconnection")[0]["secret"] != "another.secret" {
		t.Errorf("%+v", conn)
	}
	if err := c.VPNs.DeleteCustomerGateway(ctx, office.ID); !datadack.IsConflict(err) {
		t.Errorf("%v", err)
	}
	if err := errors.Join(c.VPNs.DeleteConnection(ctx, conn.ID), c.VPNs.WaitConnectionGone(ctx, conn.ID), c.VPNs.DeleteCustomerGateway(ctx, office.ID)); err != nil {
		t.Error(err)
	}
}
