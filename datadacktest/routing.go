package datadacktest

import (
	"maps"
	"net/http"
	"net/netip"
	"slices"
)

func (s *Server) newTable(vpc Object, name string, main bool) string {
	id := s.put("table", Object{"vpc_id": vpc["id"], "name": name, "is_main": main})
	s.put("route", Object{"route_table_id": id, "destination_cidr": vpc["cidr"], "target_type": "local", "target_id": nil, "status": "active"})
	return id
}

func (s *Server) dropTable(id string) {
	for _, kind := range []string{"route", "routesubnet"} {
		for _, o := range s.rows(kind, "route_table_id", id) {
			delete(s.objects[kind], o["id"].(string))
		}
	}
	delete(s.objects["table"], id)
}

// dropGateway removes what goes with a NAT or VPN gateway.
func (s *Server) dropGateway(kind, id string) {
	switch kind {
	case "nat":
		nat := s.objects[kind][id]
		ip, _ := nat["static_ip_id"].(string)
		if o := s.objects["ip"][ip]; o != nil && nat["own_ip"] == true {
			delete(s.objects["ip"], ip)
		} else if o != nil {
			o["status"], o["association_type"], o["association_id"] = "available", "", nil
		}
	case "vpngateway":
		for _, u := range s.rows("vpnuser", "gateway_id", id) {
			delete(s.objects["vpnuser"], u["id"].(string))
		}
		for _, c := range s.rows("vpnconnection", "vpn_gateway_id", id) {
			delete(s.objects["vpnconnection"], c["id"].(string))
		}
	}
}

func (s *Server) table(id string) Object {
	o := maps.Clone(s.objects["table"][id])
	o["routes"], o["associations"] = s.rows("route", "route_table_id", id), s.rows("routesubnet", "route_table_id", id)
	return o
}

func (s *Server) routing(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/routers/tables"
	switch {
	case len(seg) >= 2 && seg[0] == "vpc" && seg[1] == "natgateway":
		return s.natGateways(r, seg, is, body)
	case len(seg) < 3 || seg[0] != "vpc" || seg[1] != "routers" || seg[2] != "tables":
		return nil
	case is("GET", all): // not in pages
		rows := []Object{}
		for _, id := range slices.Sorted(maps.Keys(s.objects["table"])) {
			if vpc := r.URL.Query().Get("vpc_id"); vpc == "" || s.objects["table"][id]["vpc_id"] == vpc {
				rows = append(rows, s.table(id))
			}
		}
		return do(ok(rows))
	case is("POST", all):
		var in struct {
			Name  string `json:"name"`
			VPCID string `json:"vpc_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		vpc := s.objects["vpc"][in.VPCID]
		if vpc == nil || in.Name == "" {
			return do(bad("VPC not found"))
		}
		return do(created(s.table(s.newTable(vpc, in.Name, false))))
	}
	id := seg[3]
	table := s.objects["table"][id]
	if table == nil {
		if r.Method == "GET" {
			return do(missing("route table"))
		}
		return do(bad("route table not found"))
	}
	switch {
	case is("GET", all+"/*"):
		return do(ok(s.table(id)))
	case is("DELETE", all+"/*"):
		switch {
		case table["is_main"] == true:
			return do(bad("the main route table cannot be deleted"))
		case len(s.rows("routesubnet", "route_table_id", id)) > 0 && r.URL.Query().Get("force") != "true":
			return do(bad("remove subnet associations before deleting this route table"))
		}
		s.dropTable(id)
		return do(ok(nil))
	case is("PUT", all+"/*/associations"):
		return s.setSubnets(table, body)
	case is("GET", all+"/*/routes"):
		return do(ok(s.rows("route", "route_table_id", id)))
	case is("POST", all+"/*/routes"):
		return s.saveRoute(table, nil, body)
	}
	if len(seg) != 6 || seg[4] != "routes" {
		return nil
	}
	route := s.objects["route"][seg[5]]
	switch {
	case route == nil || route["route_table_id"] != id:
		return do(bad("route not found"))
	case route["target_type"] == "local":
		return do(bad("the local route cannot be changed"))
	case r.Method == "PUT":
		return s.saveRoute(table, route, body)
	case r.Method == "DELETE":
		delete(s.objects["route"], seg[5])
		return do(ok(nil))
	}
	return nil
}

func (s *Server) setSubnets(table Object, body []byte) *answer {
	var in struct {
		SubnetIDs []string `json:"subnet_ids"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	for _, id := range in.SubnetIDs {
		if o := s.objects["subnet"][id]; o == nil || o["vpc_id"] != table["vpc_id"] {
			a := bad("all subnets must belong to this VPC")
			return &a
		}
	}
	old := s.rows("routesubnet", "route_table_id", table["id"])
	for _, id := range in.SubnetIDs {
		old = append(old, s.rows("routesubnet", "subnet_id", id)...)
	}
	for _, o := range old {
		delete(s.objects["routesubnet"], o["id"].(string))
	}
	for _, id := range in.SubnetIDs {
		s.put("routesubnet", Object{"route_table_id": table["id"], "subnet_id": id})
	}
	a := ok(nil)
	return &a
}

// saveRoute adds a route, or changes the one given.
func (s *Server) saveRoute(table, route Object, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	var in struct {
		Destination string `json:"destination_cidr"`
		Type        string `json:"target_type"`
		ID          string `json:"target_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	if in.Destination == "" && route != nil {
		in.Destination = route["destination_cidr"].(string)
	}
	p, err := netip.ParsePrefix(in.Destination)
	if err != nil {
		return do(bad("invalid destination CIDR %q", in.Destination))
	}
	dest, everything := p.Masked().String(), p.Bits() == 0
	vpc := s.objects["vpc"][table["vpc_id"].(string)]
	overlaps := p.Overlaps(netip.MustParsePrefix(vpc["cidr"].(string)))
	inVPC := func(kind string) bool {
		o := s.objects[kind][in.ID]
		return o != nil && slices.Contains([]any{o["vpc_id"], o["requester_vpc_id"], o["accepter_vpc_id"]}, vpc["id"])
	}
	switch in.Type {
	case "nat_gateway":
		if !everything {
			return do(bad("a route to a NAT gateway must be the default route 0.0.0.0/0: gateways carry a subnet's internet traffic as a whole"))
		}
		if !inVPC("nat") {
			return do(bad("nat gateway %s not found in this VPC", in.ID))
		}
	case "vpc_peering", "instance":
		if overlaps {
			return do(bad("destination %s overlaps the VPC CIDR %s, which is served by the local route", dest, vpc["cidr"]))
		}
		if kind := map[string]string{"vpc_peering": "peering", "instance": "vm"}[in.Type]; !inVPC(kind) {
			return do(bad("%s %s not found in this VPC", kind, in.ID))
		}
	default:
		return do(bad("unsupported target type %q", in.Type))
	}
	for _, o := range s.rows("route", "route_table_id", table["id"]) {
		if o["destination_cidr"] == dest && (route == nil || o["id"] != route["id"]) {
			return do(bad("a route for %s already exists in this table", dest))
		}
	}
	fields := Object{"route_table_id": table["id"], "destination_cidr": dest, "target_type": in.Type, "target_id": in.ID, "status": "pending"}
	if route == nil {
		s.put("route", fields)
		return do(created(maps.Clone(fields)))
	}
	maps.Copy(route, fields)
	return do(ok(maps.Clone(route)))
}

func (s *Server) natGateways(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/natgateway"
	switch {
	case is("GET", all):
		return do(s.list(r, "nat"))
	case is("POST", all):
		return s.createNAT(body)
	case len(seg) != 3:
		return nil
	}
	o := s.objects["nat"][seg[2]]
	if a := gone(o, "nat gateway"); a != nil {
		return a
	}
	switch r.Method {
	case "GET":
		return do(s.readNetwork("nat", "nat gateway", seg[2]))
	case "PUT":
		var in struct {
			Name    string `json:"name"`
			Enabled *bool  `json:"enabled"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.Name != "" {
			o["name"] = in.Name
		}
		if in.Enabled != nil {
			o["enabled"] = *in.Enabled
		}
		return do(ok(public(o)))
	case "DELETE":
		for _, g := range s.rows("vpngateway", "nat_gateway_id", seg[2]) {
			if g["status"] != "deleting" {
				return do(bad("VPN gateway %s is reached through this NAT gateway; delete the VPN gateway first", g["name"]))
			}
		}
		o["status"], o["left"] = "deleting", s.looks
		return do(ok(nil))
	}
	return nil
}

func (s *Server) createNAT(body []byte) *answer {
	do := func(a answer) *answer { return &a }
	var in struct {
		Name         string `json:"name"`
		SubnetID     string `json:"subnet_id"`
		Connectivity string `json:"connectivity"`
		StaticIPID   string `json:"static_ip_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	subnet, ip := s.objects["subnet"][in.SubnetID], s.objects["ip"][in.StaticIPID]
	private := in.Connectivity == "private"
	switch {
	case len(in.Name) < 2:
		return do(bad("validation failed"))
	case subnet == nil, private && in.StaticIPID != "", in.StaticIPID != "" && (ip == nil || ip["status"] != "available"):
		return do(broken())
	}
	o := Object{"name": in.Name, "vpc_id": subnet["vpc_id"], "subnet_id": in.SubnetID, "connectivity": "public", "static_ip_id": nil,
		"public_ip": "", "enabled": true, "status": "pending", "left": s.looks, "fails": s.fails}
	id := s.put("nat", o)
	if private {
		o["connectivity"] = "private"
		return do(created(public(o)))
	}
	if ip == nil {
		ip = Object{"name": in.Name + "-ip", "region": subnet["region"], "ip_address": s.address(), "billing_cycle": "hourly"}
		s.put("ip", ip)
		o["own_ip"] = true
	}
	ip["status"], ip["association_type"], ip["association_id"] = "associated", "nat_gateway", id
	o["static_ip_id"], o["public_ip"] = ip["id"], ip["ip_address"]
	return do(created(public(o)))
}
