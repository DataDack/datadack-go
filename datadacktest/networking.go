package datadacktest

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

const (
	// ManagedIPSetID is the one list of addresses that DataDack keeps up to date.
	ManagedIPSetID = "0e000000-0000-7000-8000-000000000001"
	// ManagedIPSetSlug is its short name.
	ManagedIPSetSlug = "test-cdn-ipv4"
)

func gone(o Object, name string) *answer {
	if o != nil {
		return nil
	}
	a := missing(name)
	return &a
}

func (s *Server) networking(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	if len(seg) < 2 || seg[0] != "vpc" {
		return nil
	}
	if is("PUT", "vpc/networks/*/two-chain") {
		return s.twoChain(s.objects["vpc"][seg[2]], body)
	}
	switch seg[1] {
	case "nacls":
		return s.acls(r, seg, is, body)
	case "ipsets":
		return s.ipSets(r, seg, is, body)
	case "networkinterfaces":
		return s.interfaces(r, seg, is, body)
	case "peerings":
		return s.peerings(r, seg, is, body)
	}
	return nil
}

func (s *Server) twoChain(vpc Object, body []byte) *answer {
	var in struct {
		Enabled     bool `json:"enabled"`
		Acknowledge bool `json:"acknowledge"`
	}
	if a := gone(vpc, "vpc network"); a != nil {
		return a
	}
	if a := s.decode(body, &in); a != nil {
		return a
	}
	if in.Enabled && vpc["firewall_two_chain"] != true && !in.Acknowledge {
		for _, vm := range s.rows("vm", "vpc_id", vpc["id"]) {
			if groups, _ := vm["groups"].([]string); len(groups) == 0 {
				a := bad("enabling two-chain enforcement would leave some guests unfiltered; review the impact report and retry with acknowledge=true")
				return &a
			}
		}
	}
	vpc["firewall_two_chain"] = in.Enabled
	a := ok(Object{"enabled": in.Enabled, "eligible": true, "impact": []any{}, "unfiltered": 0})
	return &a
}

func (s *Server) dropACL(id string) {
	for _, kind := range []string{"aclrule", "aclsubnet"} {
		for _, o := range s.rows(kind, "nacl_id", id) {
			delete(s.objects[kind], o["id"].(string))
		}
	}
	delete(s.objects["acl"], id)
}

// acls answers 400 for most errors, also for what is not there, as the API does.
func (s *Server) acls(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/nacls"
	switch {
	case is("GET", all):
		return do(s.list(r, "acl"))
	case is("POST", all):
		var in struct {
			VPCID string `json:"vpc_id"`
			Name  string `json:"name"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if s.objects["vpc"][in.VPCID] == nil {
			return do(bad("vpc not found"))
		}
		o := Object{"vpc_id": in.VPCID, "name": in.Name, "is_default": false}
		s.put("acl", o)
		return do(created(maps.Clone(o)))
	}
	acl := s.objects["acl"][seg[2]]
	if acl == nil {
		if r.Method == "GET" {
			return do(missing("network ACL"))
		}
		return do(bad("network ACL not found"))
	}
	id := seg[2]
	switch {
	case is("GET", all+"/*"):
		return do(ok(maps.Clone(acl)))
	case is("PUT", all+"/*"):
		var in struct {
			Name string `json:"name"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		acl["name"] = cmp.Or(in.Name, acl["name"].(string))
		return do(ok(maps.Clone(acl)))
	case is("DELETE", all+"/*"):
		s.dropACL(id)
		return do(ok(nil))
	case is("GET", all+"/*/rules"):
		return do(ok(s.rows("aclrule", "nacl_id", id)))
	case is("POST", all+"/*/rules"):
		var in struct {
			Number    int    `json:"rule_number"`
			Direction string `json:"direction"`
			Action    string `json:"action"`
			CIDR      string `json:"cidr"`
			Protocol  string `json:"protocol"`
			From      int    `json:"port_from"`
			To        int    `json:"port_to"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		_, err := netip.ParsePrefix(in.CIDR)
		switch {
		case in.Number < 1 || in.Number > 32766:
			return do(bad("rule number must be between 1 and 32766"))
		case in.Direction != "inbound" && in.Direction != "outbound":
			return do(bad("direction must be inbound or outbound"))
		case in.Action != "allow" && in.Action != "deny":
			return do(bad("action must be allow or deny"))
		case err != nil:
			return do(bad("cidr is not a valid IPv4 network"))
		case in.From < 0 || in.To < 0 || in.To > 0 && in.To < in.From:
			return do(bad("port range is invalid"))
		case len(s.rows("aclrule", "nacl_id", id)) >= 40:
			return do(bad("this network ACL is at its rule limit"))
		}
		for _, o := range s.rows("aclrule", "nacl_id", id) {
			if o["rule_number"] == in.Number && o["direction"] == in.Direction {
				return do(bad("a rule with that number already exists in this direction"))
			}
		}
		o := Object{"nacl_id": id, "rule_number": in.Number, "direction": in.Direction, "action": in.Action, "cidr": in.CIDR,
			"protocol": cmp.Or(in.Protocol, "all"), "port_from": in.From, "port_to": in.To}
		s.put("aclrule", o)
		return do(ok(maps.Clone(o)))
	case is("DELETE", all+"/*/rules/*"):
		if o := s.objects["aclrule"][seg[4]]; o == nil || o["nacl_id"] != id {
			return do(bad("network ACL rule not found"))
		}
		delete(s.objects["aclrule"], seg[4])
		return do(ok(nil))
	case is("GET", all+"/*/associations"):
		return do(ok(s.rows("aclsubnet", "nacl_id", id)))
	case is("POST", all+"/*/associations"):
		var in struct {
			SubnetID string `json:"subnet_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		subnet := s.objects["subnet"][in.SubnetID]
		switch {
		case s.objects["vpc"][acl["vpc_id"].(string)]["firewall_two_chain"] != true:
			return do(bad("network ACLs require two-chain firewall enforcement on this VPC; enable it first (PUT /vpc/networks/{id}/two-chain)"))
		case subnet == nil || subnet["vpc_id"] != acl["vpc_id"]:
			return do(bad("subnet not found in this vpc"))
		case len(s.rows("aclsubnet", "subnet_id", in.SubnetID)) > 0:
			return do(bad("that subnet is already associated with a network ACL"))
		}
		s.put("aclsubnet", Object{"nacl_id": id, "subnet_id": in.SubnetID})
		return do(ok(nil))
	case is("DELETE", all+"/*/associations/*"):
		for _, o := range s.rows("aclsubnet", "nacl_id", id) {
			if o["subnet_id"] == seg[4] {
				delete(s.objects["aclsubnet"], o["id"].(string))
				return do(ok(nil))
			}
		}
		return do(bad("subnet not found in this vpc"))
	}
	return nil
}

func (s *Server) ipSet(id string) Object {
	o := maps.Clone(s.objects["ipset"][id])
	if rows := s.rows("ipentry", "ip_set_id", id); len(rows) > 0 {
		o["entries"] = rows
	}
	return o
}

func (s *Server) ipSets(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/ipsets"
	switch {
	case is("GET", all+"/managed"):
		return do(ok([]Object{{"id": ManagedIPSetID, "slug": ManagedIPSetSlug, "provider": "Test CDN", "provider_slug": "test-cdn", "name": "Test CDN IPv4",
			"description": "", "ip_version": "ipv4", "entry_count": 2, "managed": true}}))
	case is("GET", all):
		a := s.list(r, "ipset")
		if rows, listed := a.data.([]Object); listed {
			for i := range rows {
				rows[i] = s.ipSet(rows[i]["id"].(string))
			}
		}
		return &a
	case is("POST", all):
		var in struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			IPVersion   string `json:"ip_version"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if len(in.Name) < 2 || in.IPVersion != "ipv4" && in.IPVersion != "ipv6" {
			return do(bad("validation failed"))
		}
		return do(created(s.ipSet(s.put("ipset", Object{"name": in.Name, "description": in.Description, "ip_version": in.IPVersion}))))
	}
	set := s.objects["ipset"][seg[2]]
	if a := gone(set, "ip set"); a != nil {
		return a
	}
	id := seg[2]
	switch {
	case is("GET", all+"/*"):
		return do(ok(s.ipSet(id)))
	case is("PUT", all+"/*"):
		var in struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		set["name"], set["description"] = cmp.Or(in.Name, set["name"].(string)), cmp.Or(in.Description, set["description"].(string))
		return do(ok(s.ipSet(id)))
	case is("DELETE", all+"/*"):
		for _, rule := range s.objects["rule"] {
			if rule["peer"].(Object)["ip_set_id"] == id {
				return do(conflict("this ip set is referenced by a security group rule; remove those rules first"))
			}
		}
		for _, e := range s.rows("ipentry", "ip_set_id", id) {
			delete(s.objects["ipentry"], e["id"].(string))
		}
		delete(s.objects["ipset"], id)
		return do(ok(nil))
	case is("POST", all+"/*/entries"):
		var in struct {
			Entries []struct {
				CIDR    string `json:"cidr"`
				Comment string `json:"comment"`
			} `json:"entries"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		added, skipped, invalid := 0, 0, []string{}
		for _, e := range in.Entries {
			p, err := netip.ParsePrefix(e.CIDR)
			if err != nil || p.Addr().Is4() != (set["ip_version"] == "ipv4") {
				invalid = append(invalid, e.CIDR+": entry does not match the ip version of this set")
				continue
			}
			cidr := p.Masked().String()
			if slices.ContainsFunc(s.rows("ipentry", "ip_set_id", id), func(o Object) bool { return o["cidr"] == cidr }) {
				skipped++
				continue
			}
			s.put("ipentry", Object{"ip_set_id": id, "cidr": cidr, "comment": e.Comment})
			added++
		}
		if added+skipped == 0 {
			return do(bad("no valid entries were given"))
		}
		return do(ok(Object{"added": added, "skipped": skipped, "invalid": invalid}))
	case is("DELETE", all+"/*/entries/*"):
		if e := s.objects["ipentry"][seg[4]]; e != nil && e["ip_set_id"] == id {
			delete(s.objects["ipentry"], seg[4])
		}
		return do(ok(nil))
	}
	return nil
}

func (s *Server) interfaces(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/networkinterfaces"
	switch {
	case is("GET", all):
		return do(s.list(r, "eni"))
	case is("POST", all):
		var in struct {
			Name             string   `json:"name"`
			Description      string   `json:"description"`
			SubnetID         string   `json:"subnet_id"`
			PrivateIP        string   `json:"private_ip"`
			SecurityGroupIDs []string `json:"security_group_ids"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		subnet := s.objects["subnet"][in.SubnetID]
		if a := gone(subnet, "parent subnet"); a != nil {
			return a
		}
		for _, g := range in.SecurityGroupIDs {
			if a := gone(s.objects["group"][g], "security group"); a != nil {
				return a
			}
		}
		if in.PrivateIP != "" && !netip.MustParsePrefix(subnet["cidr"].(string)).Contains(netip.MustParseAddr(in.PrivateIP)) {
			return do(bad("the address is not in the subnet's range"))
		}
		if in.PrivateIP == "" {
			in.PrivateIP = netip.MustParsePrefix(subnet["cidr"].(string)).Addr().String()
			in.PrivateIP = in.PrivateIP[:strings.LastIndex(in.PrivateIP, ".")+1] + fmt.Sprint(100+s.n%100)
		}
		o := Object{"name": cmp.Or(in.Name, fmt.Sprintf("eni-%d", s.n+1)), "description": in.Description, "vpc_id": subnet["vpc_id"], "subnet_id": in.SubnetID,
			"private_ip": in.PrivateIP, "mac_address": fmt.Sprintf("bc:24:11:00:00:%02x", s.n%256), "security_group_ids": append([]string{}, in.SecurityGroupIDs...),
			"instance_id": nil, "interface_type": "secondary", "requester_managed": false, "status": "available", "attach_state": "detached"}
		s.put("eni", o)
		return do(created(maps.Clone(o)))
	}
	o := s.objects["eni"][seg[2]]
	if a := gone(o, "network interface"); a != nil {
		return a
	}
	managed := func() *answer {
		if o["requester_managed"] == true || o["interface_type"] == "primary" {
			return do(bad("this network interface is managed by the resource it belongs to and cannot be changed directly"))
		}
		return nil
	}
	switch {
	case is("GET", all+"/*"):
		return do(ok(maps.Clone(o)))
	case is("PUT", all+"/*"):
		var in struct {
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o["name"], o["description"] = cmp.Or(in.Name, o["name"].(string)), cmp.Or(in.Description, o["description"].(string))
		return do(ok(maps.Clone(o)))
	case is("DELETE", all+"/*"):
		if a := managed(); a != nil {
			return a
		}
		delete(s.objects["eni"], seg[2])
		return do(ok(nil))
	case is("POST", all+"/*/attach"):
		var in struct {
			InstanceID string `json:"instance_id"`
		}
		if a := managed(); a != nil {
			return a
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		vm := s.objects["vm"][in.InstanceID]
		switch {
		case o["instance_id"] != nil && o["instance_id"] != in.InstanceID:
			return do(bad("network interface is already attached to another instance"))
		case vm == nil:
			return do(missing("instance"))
		case vm["vpc_id"] != o["vpc_id"]:
			return do(bad("instance is not in the same VPC as the network interface"))
		}
		o["instance_id"], o["status"], o["attach_state"] = in.InstanceID, "in-use", "attached"
		return do(ok(maps.Clone(o)))
	case is("POST", all+"/*/detach"):
		if a := managed(); a != nil {
			return a
		}
		o["instance_id"], o["status"], o["attach_state"] = nil, "available", "detached"
		return do(ok(maps.Clone(o)))
	}
	return nil
}

// peerings takes an accepter VPC that the fake does not have for one of another
// account. The approval code is "code-" and the peering's id.
func (s *Server) peerings(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "vpc/peerings"
	activate := func(o Object) *answer {
		if o["status"] != "pending_acceptance" {
			return do(bad("only a pending peering can be accepted or rejected"))
		}
		o["status"] = "active"
		return do(ok(public(o)))
	}
	switch {
	case is("GET", all):
		a := s.list(r, "peering")
		return &a
	case is("POST", all):
		var in struct {
			Name        string `json:"name"`
			RequesterID string `json:"requester_vpc_id"`
			AccepterID  string `json:"accepter_vpc_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		from, to := s.objects["vpc"][in.RequesterID], s.objects["vpc"][in.AccepterID]
		switch {
		case in.RequesterID == in.AccepterID:
			return do(bad("a VPC cannot be peered with itself"))
		case from == nil:
			return do(bad("vpc not found"))
		}
		for _, o := range s.objects["peering"] {
			pair := []any{o["requester_vpc_id"], o["accepter_vpc_id"]}
			if o["status"] != "rejected" && slices.Contains(pair, any(in.RequesterID)) && slices.Contains(pair, any(in.AccepterID)) {
				return do(bad("these VPCs already have a peering"))
			}
		}
		if to != nil && netip.MustParsePrefix(from["cidr"].(string)).Overlaps(netip.MustParsePrefix(to["cidr"].(string))) {
			return do(bad("the VPC address ranges overlap"))
		}
		o := Object{"name": in.Name, "requester_vpc_id": in.RequesterID, "accepter_vpc_id": in.AccepterID, "status": "pending_acceptance"}
		id := s.put("peering", o)
		out := Object{"peering": public(o)}
		if to == nil {
			out["approval_code"] = "code-" + id
		}
		return do(created(out))
	case is("POST", all+"/accept"):
		var in struct {
			Code string `json:"code"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o := s.objects["peering"][strings.TrimPrefix(in.Code, "code-")]
		if o == nil || o["status"] != "pending_acceptance" || !strings.HasPrefix(in.Code, "code-") {
			return do(bad("that approval code is not valid"))
		}
		return activate(o)
	}
	o := s.objects["peering"][seg[2]]
	if a := gone(o, "vpc peering"); a != nil {
		return a
	}
	switch {
	case is("GET", all+"/*"):
		return do(ok(public(o)))
	case is("POST", all+"/*/accept"):
		if s.objects["vpc"][o["accepter_vpc_id"].(string)] == nil {
			return do(bad("this peering is accepted with its approval code, by the other account"))
		}
		return activate(o)
	case is("DELETE", all+"/*"):
		delete(s.objects["peering"], seg[2])
		return do(ok(nil))
	}
	return nil
}
