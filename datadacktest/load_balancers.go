package datadacktest

import (
	"cmp"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

func (s *Server) createBalancer(body []byte) answer {
	var in struct {
		Name    string `json:"name"`
		Type    string `json:"type"`
		Scheme  string `json:"scheme"`
		Subnets []struct {
			SubnetID string `json:"subnet_id"`
		} `json:"subnets"`
		SecurityGroupIDs []string `json:"security_group_ids"`
		BillingCycle     string   `json:"billing_cycle"`
		ResourceGroupID  string   `json:"resource_group_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	switch {
	case len(in.Name) < 2 || in.Type != "application" && in.Type != "network":
		return bad("validation failed")
	case in.Scheme != "internet_facing":
		return bad("internal load balancers are not supported yet: the control plane cannot reach a load balancer with no public address")
	case len(in.Subnets) == 0:
		return bad("a subnet is required: the load balancer needs a private NIC to reach its targets")
	}
	var subnets []string
	for _, ref := range in.Subnets {
		if s.objects["subnet"][ref.SubnetID] == nil {
			return bad("subnet not found")
		}
		subnets = append(subnets, ref.SubnetID)
	}
	vpc := s.objects["subnet"][subnets[0]]["vpc_id"]
	for _, id := range in.SecurityGroupIDs {
		switch g := s.objects["group"][id]; {
		case g == nil:
			return missing("security group")
		case g["vpc_id"] != nil && g["vpc_id"] != vpc:
			return bad("security group belongs to a VPC the load balancer has no interface in")
		}
	}
	o := Object{"name": in.Name, "type": in.Type, "scheme": in.Scheme, "status": "provisioning", "left": s.looks, "fails": s.fails, "vpc_id": vpc,
		"subnet_id": subnets[0], "subnets": subnets, "groups": slices.Clone(in.SecurityGroupIDs), "public_ip": s.address(), "private_ip": "10.0.1.200",
		"resource_group_id": optional(in.ResourceGroupID), "billing_cycle": in.BillingCycle}
	id := s.put("lb", o)
	o["dns_name"] = fmt.Sprintf("%s-%s.lb.example.com", strings.ToLower(in.Name), id[len(id)-6:])
	return created(public(o))
}

func (s *Server) readBalancer(o Object) answer {
	id := o["id"].(string)
	if left, _ := o["left"].(int); left > 0 {
		o["left"] = left - 1
		return ok(public(o))
	}
	switch o["status"] {
	case "provisioning":
		o["status"] = "active"
		if why, _ := o["fails"].(string); why != "" {
			o["status"], o["provision_error"] = "failed", why
		}
	case "deleting":
		for _, l := range s.rows("listener", "load_balancer_id", id) {
			s.closeListener(l)
		}
		delete(s.objects["lb"], id)
		return missing("load balancer")
	}
	return ok(public(o))
}

func (s *Server) closeListener(l Object) {
	for _, r := range s.rows("lbrule", "listener_id", l["id"]) {
		delete(s.objects["lbrule"], r["id"].(string))
	}
	delete(s.objects["listener"], l["id"].(string))
}

// reaches checks that a load balancer has a way to a target group.
func (s *Server) reaches(lb Object, id string) *answer {
	tg := s.objects["tg"][id]
	if tg == nil {
		a := missing("target group")
		return &a
	}
	for _, sub := range lb["subnets"].([]string) {
		if o := s.objects["subnet"][sub]; o != nil && o["vpc_id"] == tg["vpc_id"] {
			return nil
		}
	}
	a := bad("the target group is in a VPC this load balancer is not attached to, so it could never reach its targets")
	return &a
}

func (s *Server) balancers(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "compute/loadbalancer"
	if len(seg) < 2 || seg[1] != "loadbalancer" {
		return nil
	}
	if len(seg) > 2 && seg[2] == "targetgroups" {
		return s.targetGroupRoutes(r, seg, is, body)
	}
	switch {
	case is("GET", all):
		return do(s.list(r, "lb"))
	case is("POST", all):
		return do(s.createBalancer(body))
	}
	if len(seg) < 3 {
		return nil
	}
	lb := s.objects["lb"][seg[2]]
	if lb == nil {
		return do(missing("load balancer"))
	}
	subnets := lb["subnets"].([]string)
	groups, _ := lb["groups"].([]string)
	switch {
	case is("GET", all+"/*"):
		return do(s.readBalancer(lb))
	case is("PUT", all+"/*"):
		var in struct {
			Name            string `json:"name"`
			ResourceGroupID string `json:"resource_group_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		lb["name"] = cmp.Or(in.Name, lb["name"].(string))
		if in.ResourceGroupID != "" {
			lb["resource_group_id"] = in.ResourceGroupID
		}
		return do(ok(public(lb)))
	case is("DELETE", all+"/*"):
		lb["status"], lb["left"] = "deleting", s.looks
		return do(ok(nil))

	case is("GET", all+"/*/subnets"):
		out := []Object{}
		for i, id := range subnets {
			out = append(out, Object{"load_balancer_id": lb["id"], "subnet_id": id, "nic_index": i + 1})
		}
		return do(ok(out))
	case is("POST", all+"/*/subnets"):
		var in struct {
			SubnetID string `json:"subnet_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		switch {
		case lb["status"] != "active":
			return do(conflict("subnets can only change on an active load balancer"))
		case s.objects["subnet"][in.SubnetID] == nil:
			return do(missing("subnet"))
		case slices.Contains(subnets, in.SubnetID):
			return do(conflict("that subnet is already attached to this load balancer"))
		}
		lb["subnets"] = append(slices.Clone(subnets), in.SubnetID)
		return do(answer{status: 202, data: Object{"subnet_id": in.SubnetID}})
	case is("DELETE", all+"/*/subnets/*"):
		i := slices.Index(subnets, seg[4])
		switch {
		case i < 0:
			return do(answer{status: 404, message: "that subnet is not attached to this load balancer"})
		case i == 0:
			return do(conflict("the first subnet cannot be detached: it carries the route to every other private network"))
		}
		lb["subnets"] = slices.Delete(slices.Clone(subnets), i, i+1)
		return do(answer{status: 202})

	case is("GET", all+"/*/securitygroups"):
		out := []Object{}
		for _, id := range groups {
			out = append(out, s.group(id))
		}
		return do(ok(out))
	case is("POST", all+"/*/securitygroups"):
		var in struct {
			ID string `json:"security_group_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if s.objects["group"][in.ID] == nil {
			return do(missing("security group"))
		}
		if !slices.Contains(groups, in.ID) {
			lb["groups"] = append(slices.Clone(groups), in.ID)
		}
		return do(ok(nil))
	case is("DELETE", all+"/*/securitygroups/*"):
		i := slices.Index(groups, seg[4])
		if i < 0 {
			return do(answer{status: 404, message: "security group is not attached to this load balancer"})
		}
		lb["groups"] = slices.Delete(slices.Clone(groups), i, i+1)
		return do(ok(nil))

	case is("GET", all+"/*/listeners"):
		return do(ok(publics(s.rows("listener", "load_balancer_id", lb["id"]))))
	case is("POST", all+"/*/listeners"):
		return do(s.createListener(lb, body))
	}
	if len(seg) < 5 || seg[3] != "listeners" {
		return nil
	}
	l := s.objects["listener"][seg[4]]
	if l == nil || l["load_balancer_id"] != lb["id"] {
		return do(missing("listener"))
	}
	const listeners = all + "/*/listeners/*"
	switch {
	case is("PUT", listeners):
		var in struct {
			TargetGroupID string `json:"default_target_group_id"`
			CertificateID string `json:"ssl_certificate_id"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.TargetGroupID != "" {
			if a := s.reaches(lb, in.TargetGroupID); a != nil {
				return a
			}
			l["default_target_group_id"] = in.TargetGroupID
		}
		if in.CertificateID != "" {
			if !secure(l["protocol"]) {
				return do(bad("listener :%d speaks %s, which does not terminate TLS, so it cannot have a certificate", l["port"], l["protocol"]))
			}
			l["ssl_certificate_id"] = in.CertificateID
		}
		return do(ok(public(l)))
	case is("DELETE", listeners):
		s.closeListener(l)
		return do(ok(nil))
	case is("GET", listeners+"/rules"):
		rows := s.rows("lbrule", "listener_id", l["id"])
		slices.SortFunc(rows, func(a, b Object) int { return a["priority"].(int) - b["priority"].(int) })
		return do(ok(rows))
	case is("POST", listeners+"/rules"):
		return do(s.saveListenerRule(lb, l, "", body))
	case is("PUT", listeners+"/rules/*"), is("DELETE", listeners+"/rules/*"):
		if o := s.objects["lbrule"][seg[6]]; o == nil || o["listener_id"] != l["id"] {
			return do(missing("rule"))
		}
		if r.Method == "PUT" {
			return do(s.saveListenerRule(lb, l, seg[6], body))
		}
		delete(s.objects["lbrule"], seg[6])
		return do(ok(nil))
	}
	return nil
}

func secure(protocol any) bool { return protocol == "HTTPS" || protocol == "TLS" }

func (s *Server) createListener(lb Object, body []byte) answer {
	var in struct {
		Protocol      string `json:"protocol"`
		Port          int    `json:"port"`
		TargetGroupID string `json:"default_target_group_id"`
		CertificateID string `json:"ssl_certificate_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	web := in.Protocol == "HTTP" || in.Protocol == "HTTPS"
	switch {
	case !web && in.Protocol != "TCP" && in.Protocol != "TLS" || in.Port < 1 || in.Port > 65535:
		return bad("validation failed")
	case web != (lb["type"] == "application"):
		return bad("listener protocol does not match the load balancer type: %s listener on a %s load balancer (:%d)", in.Protocol, lb["type"], in.Port)
	case secure(in.Protocol) && in.CertificateID == "":
		return bad("listener :%d speaks %s and needs a certificate: choose one in the certificate manager, or use HTTP", in.Port, in.Protocol)
	case !secure(in.Protocol) && in.CertificateID != "":
		return bad("listener :%d speaks %s, which does not terminate TLS, so it cannot have a certificate", in.Port, in.Protocol)
	}
	if a := s.reaches(lb, in.TargetGroupID); a != nil {
		return *a
	}
	for _, l := range s.rows("listener", "load_balancer_id", lb["id"]) {
		if l["port"] == in.Port {
			return conflict("a listener already exists on that port")
		}
	}
	o := Object{"load_balancer_id": lb["id"], "protocol": in.Protocol, "port": in.Port, "default_target_group_id": in.TargetGroupID, "ssl_certificate_id": in.CertificateID}
	s.put("listener", o)
	return created(maps.Clone(o))
}

func (s *Server) saveListenerRule(lb, l Object, id string, body []byte) answer {
	var in struct {
		Priority      int      `json:"priority"`
		Hosts         []string `json:"hosts"`
		TargetGroupID string   `json:"target_group_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if in.Priority < 1 || in.Priority > 50000 || len(in.Hosts) < 1 || len(in.Hosts) > 5 {
		return bad("validation failed")
	}
	if a := s.reaches(lb, in.TargetGroupID); a != nil {
		return *a
	}
	for i, h := range in.Hosts {
		in.Hosts[i] = strings.ToLower(h)
	}
	for _, other := range s.rows("lbrule", "listener_id", l["id"]) {
		if other["id"] == id {
			continue
		}
		if other["priority"] == in.Priority {
			return conflict("another rule on this listener already has that priority")
		}
		for _, h := range in.Hosts {
			if slices.Contains(other["hosts"].([]string), h) {
				return conflict("another rule on this listener already matches that host (" + h + ")")
			}
		}
	}
	o := Object{"listener_id": l["id"], "priority": in.Priority, "hosts": in.Hosts, "target_group_id": in.TargetGroupID}
	if id != "" {
		o["id"] = id
		s.put("lbrule", o)
		return ok(maps.Clone(o))
	}
	s.put("lbrule", o)
	return created(maps.Clone(o))
}

type targetGroupSettings struct {
	Algorithm string `json:"algorithm"`
	Path      string `json:"health_check_path"`
	Interval  int    `json:"health_check_interval_s"`
	Healthy   int    `json:"healthy_threshold"`
	Unhealthy int    `json:"unhealthy_threshold"`
	Proxy     string `json:"proxy_protocol"`
}

// apply sets what the request names, and refuses what the API would.
func (in targetGroupSettings) apply(o Object) *answer {
	if in.Path != "" && in.Path[0] != '/' || in.Interval != 0 && (in.Interval < 5 || in.Interval > 300) || in.Healthy > 10 || in.Unhealthy > 10 {
		a := bad("validation failed")
		return &a
	}
	o["algorithm"] = cmp.Or(in.Algorithm, o["algorithm"].(string))
	o["health_check_path"] = cmp.Or(in.Path, o["health_check_path"].(string))
	o["health_check_interval_s"] = cmp.Or(in.Interval, o["health_check_interval_s"].(int))
	o["healthy_threshold"] = cmp.Or(in.Healthy, o["healthy_threshold"].(int))
	o["unhealthy_threshold"] = cmp.Or(in.Unhealthy, o["unhealthy_threshold"].(int))
	if in.Proxy != "" {
		o["proxy_protocol"] = strings.TrimSuffix(in.Proxy, "none")
	}
	return nil
}

func (s *Server) targetGroupRoutes(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "compute/loadbalancer/targetgroups"
	switch {
	case is("GET", all):
		return do(s.list(r, "tg"))
	case is("POST", all):
		var in struct {
			Name     string `json:"name"`
			VPCID    string `json:"vpc_id"`
			Protocol string `json:"protocol"`
			Port     int    `json:"port"`
			targetGroupSettings
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if len(in.Name) < 2 || in.Port < 1 || in.Port > 65535 {
			return do(bad("validation failed"))
		}
		if s.objects["vpc"][in.VPCID] == nil {
			return do(missing("VPC"))
		}
		o := Object{"name": in.Name, "vpc_id": in.VPCID, "protocol": cmp.Or(in.Protocol, "HTTP"), "port": in.Port, "algorithm": "round_robin",
			"health_check_path": "/healthz", "health_check_interval_s": 30, "healthy_threshold": 3, "unhealthy_threshold": 3, "proxy_protocol": ""}
		if a := in.apply(o); a != nil {
			return a
		}
		s.put("tg", o)
		return do(created(maps.Clone(o)))
	}
	o := s.objects["tg"][seg[3]]
	if o == nil {
		return do(missing("target group"))
	}
	switch {
	case is("GET", all+"/*"):
		return do(ok(o))
	case is("PUT", all+"/*"):
		var in struct {
			Name string `json:"name"`
			targetGroupSettings
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		o["name"] = cmp.Or(in.Name, o["name"].(string))
		if a := in.apply(o); a != nil {
			return a
		}
		return do(ok(maps.Clone(o)))
	case is("DELETE", all+"/*"):
		if len(s.rows("listener", "default_target_group_id", seg[3]))+len(s.rows("lbrule", "target_group_id", seg[3])) > 0 {
			return do(conflict("target group is still referenced by a listener or a listener rule"))
		}
		for _, t := range s.rows("target", "target_group_id", seg[3]) {
			delete(s.objects["target"], t["id"].(string))
		}
		delete(s.objects["tg"], seg[3])
		return do(ok(nil))
	case is("GET", all+"/*/targets"):
		return do(ok(s.rows("target", "target_group_id", seg[3])))
	case is("POST", all+"/*/targets"):
		var in struct {
			Type       string `json:"target_type"`
			InstanceID string `json:"instance_id"`
			IPAddress  string `json:"ip_address"`
			Port       int    `json:"port"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		t := Object{"target_group_id": seg[3], "port": cmp.Or(in.Port, o["port"].(int)), "target_type": in.Type, "health_status": "initial"}
		if in.Type == "ip" {
			t["ip_address"] = in.IPAddress
		} else {
			switch vm := s.objects["vm"][in.InstanceID]; {
			case vm == nil:
				return do(missing("target"))
			case vm["private_ip"] == "":
				return do(bad("instance has no private IP: it must be in a VPC subnet to be a load-balancer target"))
			}
			t["instance_id"] = in.InstanceID
		}
		for _, other := range s.rows("target", "target_group_id", seg[3]) {
			if other["instance_id"] == t["instance_id"] && other["ip_address"] == t["ip_address"] && other["port"] == t["port"] {
				return do(conflict("instance is already registered on that port"))
			}
		}
		s.put("target", t)
		return do(created(maps.Clone(t)))
	case is("DELETE", all+"/*/targets/*"):
		if t := s.objects["target"][seg[5]]; t == nil || t["target_group_id"] != seg[3] {
			return do(missing("target"))
		}
		delete(s.objects["target"], seg[5])
		return do(ok(nil))
	}
	return nil
}
