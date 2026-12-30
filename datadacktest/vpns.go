package datadacktest

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
)

func (s *Server) vpns(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	if len(seg) < 2 || seg[0] != "vpc" || seg[1] != "vpn" {
		return nil
	}
	if len(seg) > 2 {
		switch seg[2] {
		case "gateways":
			return s.vpnGateways(r, seg, is, body)
		case "customer-gateways":
			return s.customerGateways(r, seg, is, body)
		}
	}
	return s.vpnConnections(r, seg, is, body)
}

func (s *Server) vpnGateways(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/vpn/gateways"
	switch {
	case is("GET", all):
		return do(s.list(r, "vpngateway"))
	case is("POST", all):
		return s.createVPNGateway(body)
	}
	o := s.objects["vpngateway"][seg[3]]
	if a := gone(o, "vpn gateway"); a != nil {
		return a
	}
	if len(seg) > 4 && seg[4] == "clients" {
		return s.vpnUsers(o, r, seg, is, body)
	}
	switch {
	case is("GET", all+"/*"):
		a := s.readNetwork("vpngateway", "vpn gateway", seg[3])
		if o["status"] == "available" {
			o["public_ip"] = o["listens_on"]
			a.data = public(o)
		}
		return &a
	case is("PUT", all+"/*"):
		var in struct {
			Name            string `json:"name"`
			InternetRouting *bool  `json:"internet_routing"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.InternetRouting != nil && *in.InternetRouting && o["nat_gateway_id"] == nil {
			return do(conflict("internet routing needs this gateway's NAT gateway, and it has none recorded; create the gateway again with a NAT gateway"))
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		if in.InternetRouting != nil {
			o["internet_routing"] = *in.InternetRouting
		}
		return do(ok(public(o)))
	case is("DELETE", all+"/*"):
		o["status"], o["left"] = "deleting", s.looks
		return do(ok(nil))
	}
	return nil
}

func (s *Server) createVPNGateway(body []byte) *answer {
	do := func(a answer) *answer { return &a }
	var in struct {
		Name            string `json:"name"`
		VPCID           string `json:"vpc_id"`
		Type            string `json:"type"`
		BGPASN          int    `json:"bgp_asn"`
		ClientCIDR      string `json:"client_cidr"`
		ListenPort      int    `json:"listen_port"`
		Protocol        string `json:"protocol"`
		NATGatewayID    string `json:"nat_gateway_id"`
		PublicAccess    string `json:"public_access"`
		InternetRouting bool   `json:"internet_routing"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	vpc := s.objects["vpc"][in.VPCID]
	if a := gone(vpc, "vpc"); a != nil {
		return a
	}
	for _, g := range s.rows("vpngateway", "vpc_id", in.VPCID) {
		if g["type"] == in.Type {
			return do(conflict(fmt.Sprintf("this VPC already has a %s gateway; a VPC has one of each kind", in.Type)))
		}
	}
	devices := in.Type != "site_to_site"
	switch {
	case in.PublicAccess == "router" && in.NATGatewayID != "":
		return do(bad("a gateway on the router's address has no NAT gateway; leave nat_gateway_id empty"))
	case in.PublicAccess == "router" && in.InternetRouting:
		return do(bad("internet routing leaves through a NAT gateway's own public address; choose a NAT gateway instead of the router's address"))
	case in.InternetRouting && !devices:
		return do(bad("internet routing is for client VPN gateways (WireGuard, OpenVPN)"))
	}
	o := Object{"name": in.Name, "vpc_id": in.VPCID, "type": in.Type, "bgp_asn": 64512, "nat_gateway_id": nil, "public_ip": "",
		"internet_routing": in.InternetRouting, "status": "pending", "left": s.looks, "fails": s.fails}
	if in.PublicAccess == "router" {
		o["listens_on"] = s.address()
	} else {
		nat := s.objects["nat"][in.NATGatewayID]
		if nat == nil {
			s.t.Error("a VPN gateway would create a billed NAT gateway")
			return do(missing("nat gateway"))
		}
		if nat["vpc_id"] != in.VPCID {
			return do(bad("the NAT gateway must be in the same VPC as the VPN gateway"))
		}
		o["nat_gateway_id"], o["listens_on"] = in.NATGatewayID, nat["public_ip"]
	}
	if !devices {
		o["bgp_asn"] = cmp.Or(in.BGPASN, 64512)
	} else {
		o["client_cidr"] = cmp.Or(in.ClientCIDR, "100.100.0.0/24")
		if netip.MustParsePrefix(o["client_cidr"].(string)).Overlaps(netip.MustParsePrefix(vpc["cidr"].(string))) {
			return do(bad("client pool overlaps the VPC network; clients would be unreachable"))
		}
		o["listen_port"] = cmp.Or(in.ListenPort, map[string]int{"wireguard": 51820, "openvpn": 1194}[in.Type])
		if in.Type == "openvpn" {
			o["protocol"] = cmp.Or(in.Protocol, "udp")
		}
	}
	s.put("vpngateway", o)
	return do(created(public(o)))
}

func (s *Server) vpnUsers(gateway Object, r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/vpn/gateways/*/clients"
	id := gateway["id"].(string)
	routing := func(o Object, to string) *answer {
		if to == "on" && gateway["nat_gateway_id"] == nil {
			return do(conflict("internet routing needs this gateway's NAT gateway, and it has none recorded; create the gateway again with a NAT gateway"))
		}
		o["internet_routing"] = map[string]any{"on": true, "off": false}[to]
		return nil
	}
	switch {
	case gateway["type"] == "site_to_site":
		return do(bad("users are for client VPN gateways; a site-to-site gateway has connections instead"))
	case is("GET", all):
		return do(ok(s.rows("vpnuser", "gateway_id", id)))
	case is("POST", all):
		var in struct {
			Name            string `json:"name"`
			PublicKey       string `json:"public_key"`
			InternetRouting string `json:"internet_routing"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if gateway["public_ip"] == "" {
			return do(conflict("this gateway is still being set up on the VPC's router; try again when it shows as available"))
		}
		o := Object{"gateway_id": id, "name": in.Name, "status": "active", "address": fmt.Sprintf("100.100.0.%d/32", len(s.rows("vpnuser", "gateway_id", id))+2)}
		if gateway["type"] == "wireguard" {
			o["public_key"], o["has_configuration"] = cmp.Or(in.PublicKey, fmt.Sprintf("%043d=", s.n)), in.PublicKey == ""
		}
		if a := routing(o, in.InternetRouting); a != nil {
			return a
		}
		s.put("vpnuser", o)
		return do(created(Object{"client": maps.Clone(o), "configuration": s.vpnFile(gateway, o)}))
	}
	o := s.objects["vpnuser"][seg[5]]
	if o == nil || o["gateway_id"] != id {
		return do(missing("vpn user"))
	}
	revoked := o["status"] == "revoked"
	switch {
	case is("DELETE", all+"/*"):
		if gateway["type"] == "wireguard" {
			delete(s.objects["vpnuser"], seg[5])
		} else if revoked {
			return do(conflict("this user is already revoked; the record stays until the certificate expires"))
		}
		o["status"] = "revoked"
		return do(ok(nil))
	case revoked:
		return do(conflict("this user's access has been revoked"))
	case is("GET", all+"/*/configuration"):
		return do(ok(s.vpnFile(gateway, o)))
	case is("PUT", all+"/*"):
		var in struct {
			InternetRouting string `json:"internet_routing"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := routing(o, in.InternetRouting); a != nil {
			return a
		}
		return do(ok(maps.Clone(o)))
	}
	return nil
}

func (s *Server) vpnFile(gateway, user Object) Object {
	routes := s.objects["vpc"][gateway["vpc_id"].(string)]["cidr"]
	if own := user["internet_routing"]; own == true || own == nil && gateway["internet_routing"] == true {
		routes = "0.0.0.0/0"
	}
	return Object{"filename": "vpn.conf", "content": fmt.Sprintf("# %s\nEndpoint = %s\nAllowedIPs = %s\n", user["name"], gateway["public_ip"], routes), "secret": true}
}

func (s *Server) customerGateways(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/vpn/customer-gateways"
	switch {
	case is("GET", all):
		return do(s.list(r, "customergateway"))
	case is("POST", all):
		var in struct {
			Name     string `json:"name"`
			PublicIP string `json:"public_ip"`
			BGPASN   int    `json:"bgp_asn"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o := Object{"name": in.Name, "public_ip": in.PublicIP, "bgp_asn": in.BGPASN}
		s.put("customergateway", o)
		return do(created(maps.Clone(o)))
	}
	o := s.objects["customergateway"][seg[3]]
	if a := gone(o, "customer gateway"); a != nil {
		return a
	}
	switch r.Method {
	case "GET":
		return do(ok(maps.Clone(o)))
	case "PUT":
		var in struct {
			Name string `json:"name"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		return do(ok(maps.Clone(o)))
	case "DELETE":
		if n := len(s.rows("vpnconnection", "customer_gateway_id", seg[3])); n > 0 {
			return do(conflict(fmt.Sprintf("this customer gateway is used by %d VPN connection(s); delete them first", n)))
		}
		delete(s.objects["customergateway"], seg[3])
		return do(ok(nil))
	}
	return nil
}

func (s *Server) vpnConnections(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/vpn"
	switch {
	case is("GET", all):
		return do(s.list(r, "vpnconnection"))
	case is("POST", all):
		return s.createVPNConnection(body)
	case len(seg) != 3:
		return nil
	}
	o := s.objects["vpnconnection"][seg[2]]
	if a := gone(o, "vpn connection"); a != nil {
		return a
	}
	switch r.Method {
	case "GET":
		return do(s.readNetwork("vpnconnection", "vpn connection", seg[2]))
	case "PUT":
		var in struct {
			Name         string   `json:"name"`
			SharedSecret string   `json:"shared_secret"`
			RemoteCIDRs  []string `json:"remote_cidrs"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.RemoteCIDRs != nil {
			if o["routing_type"] == "bgp" {
				return do(bad("a BGP connection learns its on-premises networks from the customer gateway"))
			}
			o["remote_cidrs"] = in.RemoteCIDRs
		}
		if in.SharedSecret != "" {
			o["secret"] = in.SharedSecret
		}
		if in.SharedSecret != "" || in.RemoteCIDRs != nil {
			o["status"], o["left"] = "pending", s.looks
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		return do(ok(public(o)))
	case "DELETE":
		o["status"], o["left"] = "deleting", s.looks
		return do(ok(nil))
	}
	return nil
}

func (s *Server) createVPNConnection(body []byte) *answer {
	do := func(a answer) *answer { return &a }
	var in struct {
		Name         string   `json:"name"`
		GatewayID    string   `json:"vpn_gateway_id"`
		CustomerID   string   `json:"customer_gateway_id"`
		RoutingType  string   `json:"routing_type"`
		SharedSecret string   `json:"shared_secret"`
		RemoteCIDRs  []string `json:"remote_cidrs"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	gateway, customer := s.objects["vpngateway"][in.GatewayID], s.objects["customergateway"][in.CustomerID]
	if a := gone(gateway, "vpn gateway"); a != nil {
		return a
	}
	if a := gone(customer, "customer gateway"); a != nil {
		return a
	}
	routing := cmp.Or(in.RoutingType, "static")
	switch {
	case gateway["type"] != "site_to_site":
		return do(bad("connections are for site-to-site gateways; %s gateways have users instead", gateway["type"]))
	case routing == "static" && len(in.RemoteCIDRs) == 0:
		return do(bad("static routing needs at least one on-premises network to route into the tunnel"))
	case routing == "bgp" && customer["bgp_asn"] == 0:
		return do(bad("BGP routing needs the customer gateway's AS number; set it on the customer gateway"))
	}
	if routing == "bgp" {
		in.RemoteCIDRs = nil
	}
	o := Object{"name": in.Name, "vpn_gateway_id": in.GatewayID, "customer_gateway_id": in.CustomerID, "routing_type": routing,
		"remote_cidrs": append([]string{}, in.RemoteCIDRs...), "secret": cmp.Or(in.SharedSecret, fmt.Sprintf("made.by.the.fake.%d", s.n)),
		"tunnel": Object{"inside_cidr": "169.254.100.0/30", "status": "down"}, "status": "pending", "left": s.looks, "fails": s.fails}
	s.put("vpnconnection", o)
	out := public(o)
	if in.SharedSecret == "" {
		out["shared_secret"] = o["secret"]
	}
	return do(created(out))
}
