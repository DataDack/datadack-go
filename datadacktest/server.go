// Package datadacktest is a small DataDack API for tests. It keeps everything
// in memory, answers as the real API does for the routes this library uses,
// and can be told to fail. It creates nothing real.
package datadacktest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const (
	// AccessKey signs in to every Server.
	AccessKey = "sk_test567890abcdefghijklmnopqrstuvwxyz"
	// AccountID is the account AccessKey belongs to.
	AccountID = "0a000000-0000-7000-8000-000000000001"
	// Region has the zones ZoneA and ZoneB.
	Region = "ap-south-3"
	// ZoneA is a zone's code.
	ZoneA = "ap-south-3a"
	// ZoneB is another zone's code.
	ZoneB = "ap-south-3b"
)

// Object is one stored resource, with the API's own field names.
type Object = map[string]any

// Fault changes how the next matching requests are answered.
type Fault struct {
	// Method and Path pick the requests. Path matches from its start.
	Method, Path string
	// Times is how many requests it hits; 1 when zero.
	Times int
	// Status answers with this error instead of running the request.
	Status        int
	Code, Message string
	// Lose runs the request, then cuts the connection before answering.
	Lose bool
}

// Server is a running fake.
type Server struct {
	// URL is the endpoint to use.
	URL string

	mu       sync.Mutex
	t        testing.TB
	n        int
	accounts []Object
	objects  map[string]map[string]Object // kind, id
	answers  map[string]answer            // by idempotency key
	faults   []*Fault
	requests []string
	looks    int
	fails    string
	holds    bool
}

type answer struct {
	status  int
	code    string
	message string
	data    any
	request string
	pages   int
}

// The one member that the account has at first.
const (
	UserID    = "0a000000-0000-7000-8000-000000000001"
	UserEmail = "asha@example.com"
)

// New starts a fake that ends with the test. A request the real API would not
// take in this form fails the test.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{t: t, looks: 1, answers: map[string]answer{},
		accounts: []Object{{"id": AccountID, "name": "Test"}},
		objects: map[string]map[string]Object{"vpc": {}, "subnet": {}, "group": {}, "rule": {}, "table": {}, "router": {},
			"vm": {}, "key": {}, "ip": {}, "disk": {}, "snapshot": {},
			"template": {}, "asg": {}, "policy": {}, "schedule": {}, "refresh": {}, "lb": {}, "listener": {}, "lbrule": {}, "tg": {}, "target": {},
			"acl": {}, "aclrule": {}, "aclsubnet": {}, "ipset": {}, "ipentry": {}, "eni": {}, "peering": {},
			"route": {}, "routesubnet": {}, "nat": {}, "vpngateway": {}, "vpnuser": {}, "customergateway": {}, "vpnconnection": {},
			"snapschedule": {}, "vmschedule": {}, "domain": {},
			"function": {}, "functionurl": {}, "functionschedule": {},
			"api": {}, "apiintegration": {}, "apiroute": {}, "apiauthorizer": {}, "apistage": {}, "apideployment": {}, "apikey": {}, "apiplan": {},
			"app": {}, "apphostname": {}, "certificate": {},
			"user": {UserID: {"id": UserID, "name": "Asha", "email": UserEmail, "is_active": true}}, "iampolicy": {}, "role": {}, "iamgroup": {}, "groupuser": {}, "userrole": {}, "attachment": {}, "accesskey": {}, "alarm": {}, "channel": {}}}
	h := httptest.NewServer(s)
	t.Cleanup(h.Close)
	s.URL = h.URL
	return s
}

// SetAccounts changes the accounts the key's owner belongs to.
func (s *Server) SetAccounts(rows ...Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.accounts = rows
}

// Looks sets how many times a new or deleted network is still in progress
// when read. 1 at first.
func (s *Server) Looks(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.looks = n
}

// FailProvisioning makes networks created from now on end as "failed" with
// this reason. "" makes them work again.
func (s *Server) FailProvisioning(reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fails = reason
}

// HoldMonthlyVMs makes the fake refuse, as the real API does, to delete a VM
// that is billed monthly. Off by default, so that a test can clean up.
func (s *Server) HoldMonthlyVMs(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.holds = on
}

// Inject adds a fault.
func (s *Server) Inject(f Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Times == 0 {
		f.Times = 1
	}
	s.faults = append(s.faults, &f)
}

// Requests returns "METHOD /path" of every request since the last call,
// without sign-ins.
func (s *Server) Requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.requests
	s.requests = nil
	return out
}

// All returns copies of the stored resources of a kind: vpc, subnet, group,
// rule, table, router, vm, key, ip, disk or snapshot; template (one for each
// version), asg, policy, schedule or refresh of auto scaling; lb, listener,
// lbrule, tg or target of load balancers; acl, aclrule or aclsubnet of network
// ACLs; ipset, ipentry, eni (a network interface) or peering; route (also the
// local one of every table), routesubnet (a subnet's table), nat, vpngateway,
// vpnuser, customergateway or vpnconnection; snapschedule (a snapshot
// schedule), vmschedule (a VM's one) or domain; function, functionurl or
// functionschedule; api, apiintegration, apiroute, apiauthorizer, apistage,
// apideployment, apikey or apiplan; app, apphostname or certificate. Boot disks are disks with
// "is_boot", and the VMs of an auto scaling group have its "asg_id".
func (s *Server) All(kind string) []Object {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Object
	for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
		out = append(out, maps.Clone(s.objects[kind][id]))
	}
	return out
}

// Put stores a resource, as somebody else working in the console would. It
// returns the id.
func (s *Server) Put(kind string, o Object) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.put(kind, o)
}

// Change edits a stored resource, as somebody else would.
func (s *Server) Change(kind, id string, fields Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	o := s.objects[kind][id]
	if o == nil {
		s.t.Errorf("there is no %s %s", kind, id)
		return
	}
	maps.Copy(o, fields)
}

// Drop removes a stored resource, as somebody else would.
func (s *Server) Drop(kind, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.objects[kind], id)
}

func (s *Server) put(kind string, o Object) string {
	s.n++
	id, _ := o["id"].(string)
	if id == "" {
		id = fmt.Sprintf("0b000000-0000-7000-8000-%012d", s.n)
		o["id"] = id
	}
	s.objects[kind][id] = o
	return id
}

// ServeHTTP answers one request.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	bare := strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/v2/")
	if r.Method == "POST" && r.URL.Path == "/api/v1/auth/keys/token" {
		var in struct {
			Secret string `json:"secret_access_key"`
		}
		_ = json.Unmarshal(body, &in)
		if in.Secret != AccessKey {
			write(w, bare, answer{status: 401, message: "invalid access key"})
			return
		}
		write(w, bare, answer{status: 200, data: Object{"access_token": "test-token", "expires_in": 900}})
		return
	}
	s.requests = append(s.requests, r.Method+" "+r.URL.Path)
	if r.Header.Get("Authorization") != "Bearer test-token" {
		write(w, bare, answer{status: 401, message: "unauthorized"})
		return
	}
	lose := false
	for _, f := range s.faults {
		if f.Times > 0 && f.Method == r.Method && strings.HasPrefix(r.URL.Path, f.Path) {
			f.Times--
			if !f.Lose {
				write(w, bare, answer{status: f.Status, message: f.Message, data: Object{}}, f.Code)
				return
			}
			lose = true
			break
		}
	}
	if r.URL.Path != "/api/v1/org/accounts/me" && r.Header.Get("X-Account-Id") != AccountID {
		write(w, bare, answer{status: 403, message: "you are not a member of this account"})
		return
	}
	key, request := r.Header.Get("Idempotency-Key"), r.Method+" "+r.URL.Path+" "+string(body)
	a, seen := s.answers[key]
	switch {
	case key != "" && r.Method == "POST" && seen && a.request == request:
	case key != "" && r.Method == "POST" && seen:
		a = answer{status: 422, message: "this Idempotency-Key was used for another request"}
	default:
		a = s.route(r, body)
		a.request = request
		if key != "" && r.Method == "POST" && a.status < 300 {
			s.answers[key] = a
		}
	}
	if lose {
		panic(http.ErrAbortHandler)
	}
	write(w, bare, a)
}

// write answers with the envelope of the API, or without it as bare says.
func write(w http.ResponseWriter, bare bool, a answer, code ...string) {
	c := a.code + strings.Join(code, "")
	if c == "" && a.status >= 400 {
		c = map[int]string{400: "BadRequest", 500: "InternalError", 401: "Unauthorized", 403: "Forbidden", 404: "NotFound", 409: "Conflict"}[a.status]
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(a.status)
	if bare {
		if a.status >= 400 && a.request == plainError {
			a.data = Object{"Type": "User", "message": a.message}
		} else if a.status >= 400 {
			a.data = Object{"error": Object{"code": c, "message": a.message, "status": a.status, "retryable": false}}
		}
		if a.data != nil {
			_ = json.NewEncoder(w).Encode(a.data)
		}
		return
	}
	_ = json.NewEncoder(w).Encode(Object{"data": a.data, "meta": Object{
		"success": a.status < 400, "message": a.message, "statusCode": a.status, "code": c, "traceId": "test-trace", "pages": a.pages}})
}

func ok(data any) answer              { return answer{status: 200, message: "OK", data: data} }
func bad(f string, a ...any) answer   { return answer{status: 400, message: fmt.Sprintf(f, a...)} }
func missing(what string) answer      { return answer{status: 404, message: what + " not found"} }
func inUse(f string, a ...any) answer { return answer{status: 409, message: fmt.Sprintf(f, a...)} }

func (s *Server) route(r *http.Request, body []byte) answer {
	if strings.HasPrefix(r.URL.Path, "/v1/") {
		return s.functions(r, body)
	}
	if strings.HasPrefix(r.URL.Path, "/v2/") {
		return s.gateway(r, body)
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/")
	seg := strings.Split(path, "/")
	is := func(method, pattern string) bool {
		p := strings.Split(pattern, "/")
		if r.Method != method || len(p) != len(seg) {
			return false
		}
		for i := range p {
			if p[i] != "*" && p[i] != seg[i] {
				return false
			}
		}
		return true
	}
	switch {
	case is("GET", "org/accounts/me"):
		return ok(s.accounts)
	case is("GET", "platform/infra/availability-zones"):
		return ok(zones())

	case is("GET", "vpc/networks"):
		return s.list(r, "vpc")
	case is("GET", "vpc/subnets"):
		return s.list(r, "subnet")
	case is("GET", "vpc/securitygroups"):
		return s.list(r, "group")

	case is("POST", "vpc/networks"):
		return s.createVPC(body)
	case is("GET", "vpc/networks/*"):
		return s.readNetwork("vpc", "vpc network", seg[2])
	case is("PUT", "vpc/networks/*"):
		return s.updateVPC(seg[2], body)
	case is("GET", "vpc/networks/*/delete-impact"):
		if s.objects["vpc"][seg[2]] == nil {
			return missing("vpc network")
		}
		return ok(s.vpcImpact(seg[2]))
	case is("DELETE", "vpc/networks/*"):
		return s.deleteVPC(seg[2])

	case is("POST", "vpc/subnets"):
		return s.createSubnet(body)
	case is("GET", "vpc/subnets/*"):
		return s.readNetwork("subnet", "subnet", seg[2])
	case is("PUT", "vpc/subnets/*"):
		var in struct {
			Name string `json:"name"`
		}
		o := s.objects["subnet"][seg[2]]
		if o == nil {
			return missing("subnet")
		}
		if a := s.decode(body, &in); a != nil {
			return *a
		}
		if in.Name != "" {
			o["name"] = in.Name
		}
		return ok(maps.Clone(o))
	case is("GET", "vpc/subnets/*/delete-impact"):
		if s.objects["subnet"][seg[2]] == nil {
			return missing("subnet")
		}
		blockers := Object{}
		if rows := s.named("nat", "subnet_id", seg[2]); len(rows) > 0 {
			blockers["nat_gateways"] = rows
		}
		return ok(Object{"removed": Object{}, "blockers": blockers, "instances": s.named("vm", "subnet_id", seg[2]), "unplugged_interfaces": nil})
	case is("DELETE", "vpc/subnets/*"):
		o := s.objects["subnet"][seg[2]]
		if o == nil {
			return missing("subnet")
		}
		if vms := s.named("vm", "subnet_id", seg[2]); len(vms) > 0 {
			return inUse("subnet in use: choose terminate or detach for every VM on this network before deleting it: %s", vms[0]["name"])
		}
		if nats := s.named("nat", "subnet_id", seg[2]); len(nats) > 0 {
			return inUse("subnet in use: delete the NAT gateway in this subnet (%s) first; other subnets route through it", nats[0]["name"])
		}
		o["status"], o["left"] = "deleting", s.looks
		return ok(nil)

	case is("POST", "vpc/securitygroups"):
		return s.createGroup(body)
	case is("GET", "vpc/securitygroups/*"):
		if s.objects["group"][seg[2]] == nil {
			return missing("security group")
		}
		return ok(s.group(seg[2]))
	case is("PUT", "vpc/securitygroups/*"):
		return s.updateGroup(seg[2], body)
	case is("DELETE", "vpc/securitygroups/*"):
		return s.deleteGroup(seg[2])
	case is("GET", "vpc/securitygroups/*/rules"):
		if s.objects["group"][seg[2]] == nil {
			return missing("security group")
		}
		return ok(Object{"revision": 1, "rules": s.rules(seg[2])})
	case is("POST", "vpc/securitygroups/*/rules"):
		return s.saveRule(seg[2], "", body)
	case is("PUT", "vpc/securitygroups/*/rules/*"):
		return s.saveRule(seg[2], seg[4], body)
	case is("DELETE", "vpc/securitygroups/*/rules/*"):
		if o := s.objects["rule"][seg[4]]; o == nil || o["security_group_id"] != seg[2] {
			return missing("rule")
		}
		delete(s.objects["rule"], seg[4])
		return ok(nil)
	}
	for _, routes := range []func(*http.Request, []string, func(string, string) bool, []byte) *answer{s.compute, s.autoscaling, s.balancers, s.networking, s.routing, s.vpns, s.domains, s.iam, s.alerts, s.apps} {
		if a := routes(r, seg, is, body); a != nil {
			return *a
		}
	}
	s.t.Errorf("datadacktest has no route %s %s", r.Method, r.URL.Path)
	return answer{status: 501, message: "not in this fake"}
}

// list answers one page.
func (s *Server) list(r *http.Request, kind string) answer {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("limit"))
	if page < 1 || size < 1 || size > 100 {
		return bad("invalid page or limit")
	}
	rows := []Object{}
	for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
		o := s.objects[kind][id]
		if vpc := q.Get("vpc_id"); vpc != "" && o["vpc_id"] != vpc {
			continue
		}
		if vm := q.Get("instance_id"); vm != "" && o["instance_id"] != vm {
			continue
		}
		if schedule := q.Get("schedule_id"); schedule != "" && o["schedule_id"] != schedule {
			continue
		}
		if kind == "group" {
			o = s.group(id)
		}
		rows = append(rows, public(o))
	}
	a := ok(rows[min((page-1)*size, len(rows)):min(page*size, len(rows))])
	a.pages = (len(rows) + size - 1) / size
	return a
}

func zones() []Object {
	var out []Object
	for i, code := range []string{ZoneA, ZoneB} {
		out = append(out, Object{"id": fmt.Sprintf("0c000000-0000-7000-8000-%012d", i+1), "code": code, "name": "Zone " + code,
			"region_code": Region, "region_name": "Test region", "is_available": true})
	}
	return out
}

// decode reads a body and refuses fields the API does not know, which the real
// one would silently ignore.
func (s *Server) decode(body []byte, v any) *answer {
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		s.t.Errorf("the API does not take %s: %v", body, err)
		a := bad("validation failed")
		return &a
	}
	return nil
}

// named lists the resources whose field has a value, as a delete preview does.
func (s *Server) named(kind, field, value string) []Object {
	var out []Object
	for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
		if o := s.objects[kind][id]; o[field] == value {
			out = append(out, Object{"id": id, "name": o["name"]})
		}
	}
	return out
}

// readNetwork moves a VPC or subnet one look further to its end state.
func (s *Server) readNetwork(kind, name, id string) answer {
	o := s.objects[kind][id]
	if o == nil {
		return missing(name)
	}
	if left, _ := o["left"].(int); left > 0 {
		o["left"] = left - 1
		return ok(public(o))
	}
	switch o["status"] {
	case "pending", "provisioning":
		o["status"] = "available"
		if why, _ := o["fails"].(string); why != "" {
			o["status"], o["provision_error"] = "failed", why
		}
	case "deleting":
		s.dropGateway(kind, id)
		for _, n := range s.rows("eni", "subnet_id", id) {
			delete(s.objects["eni"], n["id"].(string))
		}
		for _, link := range []string{"aclsubnet", "routesubnet"} {
			for _, a := range s.rows(link, "subnet_id", id) {
				delete(s.objects[link], a["id"].(string))
			}
		}
		if kind == "vpc" {
			for _, a := range s.rows("acl", "vpc_id", id) {
				s.dropACL(a["id"].(string))
			}
			for _, p := range append(s.rows("peering", "requester_vpc_id", id), s.rows("peering", "accepter_vpc_id", id)...) {
				delete(s.objects["peering"], p["id"].(string))
			}
			for _, k := range []string{"nat", "vpngateway"} {
				for _, g := range s.rows(k, "vpc_id", id) {
					s.dropGateway(k, g["id"].(string))
					delete(s.objects[k], g["id"].(string))
				}
			}
			for _, t := range s.rows("table", "vpc_id", id) {
				s.dropTable(t["id"].(string))
			}
			for _, k := range []string{"subnet", "group", "router"} {
				for _, c := range s.named(k, "vpc_id", id) {
					for _, r := range s.rules(c["id"].(string)) {
						delete(s.objects["rule"], r["id"].(string))
					}
					delete(s.objects[k], c["id"].(string))
				}
			}
		}
		delete(s.objects[kind], id)
		return missing(name)
	}
	return ok(public(o))
}

func public(o Object) Object {
	o = maps.Clone(o)
	for _, internal := range []string{"left", "fails", "groups", "held_by", "subnets", "secret", "own_ip"} {
		delete(o, internal)
	}
	return o
}

func (s *Server) createVPC(body []byte) answer {
	var in struct {
		Name            string `json:"name"`
		CIDR            string `json:"cidr"`
		Region          string `json:"region"`
		ResourceGroupID string `json:"resource_group_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	p, err := netip.ParsePrefix(in.CIDR)
	switch {
	case err != nil || !p.Addr().Is4() || p != p.Masked():
		return bad("the VPC range must be an IPv4 network such as 10.0.0.0/16")
	case p.Bits() < 16 || p.Bits() > 28:
		return bad("the VPC range must be between /16 and /28")
	case in.Region != Region:
		return bad("unknown region %q", in.Region)
	}
	if in.Name == "" {
		in.Name = fmt.Sprintf("vpc-%d", s.n+1)
	}
	o := Object{"name": in.Name, "cidr": in.CIDR, "region": in.Region, "enable_dns": true, "is_default": false, "firewall_two_chain": false,
		"resource_group_id": optional(in.ResourceGroupID), "status": "pending", "left": s.looks, "fails": s.fails}
	id := s.put("vpc", o)
	s.put("router", Object{"vpc_id": id, "name": in.Name + "-router", "role": "sdn"})
	s.newTable(o, in.Name+"-main", true)
	g := s.put("group", Object{"vpc_id": id, "name": in.Name + "-default", "description": "Default security group", "is_default": true})
	s.put("rule", rule(g, "outbound", "all", "0.0.0.0/0", "Allow all outbound traffic"))
	return answer{status: 201, data: Object{"network": public(o), "subnets": []any{}}}
}

func optional(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func (s *Server) updateVPC(id string, body []byte) answer {
	var in struct {
		Name            string  `json:"name"`
		EnableDNS       *bool   `json:"enable_dns"`
		ResourceGroupID *string `json:"resource_group_id"`
	}
	o := s.objects["vpc"][id]
	if o == nil {
		return missing("vpc network")
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if o["status"] == "deleting" {
		return bad("vpc network is being deleted")
	}
	if in.Name != "" {
		o["name"] = in.Name
	}
	if in.EnableDNS != nil {
		o["enable_dns"] = *in.EnableDNS
	}
	if in.ResourceGroupID != nil {
		o["resource_group_id"] = optional(*in.ResourceGroupID)
	}
	return ok(public(o))
}

func (s *Server) vpcImpact(id string) Object {
	removed := Object{}
	for kind, name := range map[string]string{"subnet": "subnets", "group": "security_groups", "table": "route_tables", "router": "routers",
		"acl": "network_acls", "nat": "nat_gateways", "vpngateway": "vpn_gateways"} {
		if rows := s.named(kind, "vpc_id", id); len(rows) > 0 {
			removed[name] = rows
		}
	}
	return Object{"removed": removed, "blockers": Object{}, "instances": s.named("vm", "vpc_id", id), "unplugged_interfaces": nil}
}

func (s *Server) deleteVPC(id string) answer {
	o := s.objects["vpc"][id]
	if o == nil {
		return missing("vpc network")
	}
	if vms := s.named("vm", "vpc_id", id); len(vms) > 0 {
		return inUse("delete or move VPC instances before deleting the network: %s", vms[0]["name"])
	}
	o["status"], o["left"] = "deleting", s.looks
	return ok(nil)
}

func (s *Server) createSubnet(body []byte) answer {
	var in struct {
		Name   string `json:"name"`
		VPCID  string `json:"vpc_id"`
		CIDR   string `json:"cidr"`
		Region string `json:"region"`
		ZoneID string `json:"availability_zone_id"`
		Public bool   `json:"is_public"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	vpc := s.objects["vpc"][in.VPCID]
	if vpc == nil {
		return bad("parent vpc not found")
	}
	if vpc["status"] == "deleting" {
		return bad("the parent VPC is being deleted, so subnets can no longer be added to it")
	}
	if in.Region != vpc["region"] {
		return bad("subnet region must match the parent VPC region")
	}
	if !slices.ContainsFunc(zones(), func(z Object) bool { return z["id"] == in.ZoneID }) {
		return bad("availability zone not found")
	}
	p, err := netip.ParsePrefix(in.CIDR)
	outer := netip.MustParsePrefix(vpc["cidr"].(string))
	if err != nil || p != p.Masked() || p.Bits() < outer.Bits() || !outer.Contains(p.Addr()) {
		return bad("the subnet range must be a network inside the VPC's range")
	}
	for _, o := range s.objects["subnet"] {
		if o["vpc_id"] == in.VPCID && p.Overlaps(netip.MustParsePrefix(o["cidr"].(string))) {
			return bad("the subnet range overlaps another subnet of the VPC")
		}
	}
	if in.Name == "" {
		in.Name = fmt.Sprintf("subnet-%d", s.n+1)
	}
	o := Object{"name": in.Name, "vpc_id": in.VPCID, "cidr": in.CIDR, "region": in.Region, "availability_zone_id": in.ZoneID,
		"is_public": in.Public, "gateway_ip": p.Addr().Next().String(), "status": "pending", "left": s.looks, "fails": s.fails}
	s.put("subnet", o)
	return answer{status: 201, data: public(o)}
}

func (s *Server) group(id string) Object {
	o := maps.Clone(s.objects["group"][id])
	o["rules"] = s.rules(id)
	return o
}

func (s *Server) rules(group string) []Object {
	out := []Object{}
	for _, id := range slices.Sorted(maps.Keys(s.objects["rule"])) {
		if o := s.objects["rule"][id]; o["security_group_id"] == group {
			out = append(out, o)
		}
	}
	return out
}

func (s *Server) createGroup(body []byte) answer {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		VPCID       string `json:"vpc_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if len(in.Name) < 2 || len(in.Name) > 100 {
		return bad("validation failed")
	}
	if in.VPCID != "" && s.objects["vpc"][in.VPCID] == nil {
		return answer{status: 500, message: "invalid vpc id"}
	}
	for _, o := range s.objects["group"] {
		if o["name"] == in.Name && o["vpc_id"] == optional(in.VPCID) {
			return answer{status: 500, message: "a security group with this name already exists"}
		}
	}
	id := s.put("group", Object{"name": in.Name, "description": in.Description, "vpc_id": optional(in.VPCID), "is_default": false})
	s.put("rule", rule(id, "outbound", "all", "0.0.0.0/0", "Allow all outbound traffic"))
	return answer{status: 201, data: s.group(id)}
}

func (s *Server) updateGroup(id string, body []byte) answer {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	o := s.objects["group"][id]
	if o == nil {
		return missing("security group")
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if in.Name != "" {
		o["name"] = in.Name
	}
	if in.Description != "" {
		o["description"] = in.Description
	}
	return ok(s.group(id))
}

func (s *Server) deleteGroup(id string) answer {
	o := s.objects["group"][id]
	if o == nil {
		return missing("security group")
	}
	if o["is_default"] == true {
		return inUse("default security groups cannot be deleted")
	}
	for _, v := range s.objects["vm"] {
		if groups, _ := v["groups"].([]string); slices.Contains(groups, id) {
			return inUse("DependencyViolation")
		}
	}
	for _, v := range s.objects["lb"] {
		if groups, _ := v["groups"].([]string); slices.Contains(groups, id) {
			return inUse("DependencyViolation")
		}
	}
	for _, r := range s.objects["rule"] {
		if peer, _ := r["peer"].(Object); peer["security_group_id"] == id && r["security_group_id"] != id {
			return inUse("DependencyViolation")
		}
	}
	for _, r := range s.rules(id) {
		delete(s.objects["rule"], r["id"].(string))
	}
	delete(s.objects["group"], id)
	return ok(nil)
}

func rule(group, direction, protocol, cidr, description string) Object {
	return Object{"security_group_id": group, "direction": direction, "protocol": protocol, "ports": Object{"from": nil, "to": nil},
		"icmp_type": nil, "peer": Object{"type": "cidr", "cidr": cidr}, "action": "allow", "description": description}
}

func (s *Server) saveRule(group, id string, body []byte) answer {
	var in struct {
		Direction string `json:"direction"`
		Protocol  string `json:"protocol"`
		Ports     *struct {
			From *int `json:"from"`
			To   *int `json:"to"`
		} `json:"ports"`
		ICMPType *int `json:"icmp_type"`
		Peer     struct {
			Type  string `json:"type"`
			CIDR  string `json:"cidr"`
			Group string `json:"security_group_id"`
			IPSet string `json:"ip_set_id"`
		} `json:"peer"`
		Action      string `json:"action"`
		Description string `json:"description"`
	}
	if s.objects["group"][group] == nil {
		return missing("security group")
	}
	if id != "" && (s.objects["rule"][id] == nil || s.objects["rule"][id]["security_group_id"] != group) {
		return missing("rule")
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	ported, icmp := in.Protocol == "tcp" || in.Protocol == "udp", in.Protocol == "icmp" || in.Protocol == "icmpv6"
	ports, peer := Object{"from": nil, "to": nil}, Object{"type": in.Peer.Type}
	switch {
	case !ported && !icmp && in.Protocol != "all":
		return bad("unsupported protocol")
	case in.Direction != "inbound" && in.Direction != "outbound":
		return bad("direction must be inbound or outbound")
	case in.Action != "allow" && in.Action != "deny":
		return bad("action must be allow or deny")
	case in.Ports != nil && !ported:
		return bad("ports apply only to TCP/UDP")
	case in.ICMPType != nil && !icmp:
		return bad("ICMP type/code require icmp or icmpv6")
	}
	if in.Ports != nil {
		if in.Ports.From == nil || in.Ports.To == nil || *in.Ports.To < *in.Ports.From {
			return bad("invalid port range")
		}
		ports = Object{"from": *in.Ports.From, "to": *in.Ports.To}
	}
	var icmpType any
	if icmp {
		icmpType = -1
		if in.ICMPType != nil {
			icmpType = *in.ICMPType
		}
	}
	switch in.Peer.Type {
	case "cidr":
		p, err := netip.ParsePrefix(in.Peer.CIDR)
		if err != nil {
			return bad("invalid cidr: %q", in.Peer.CIDR)
		}
		peer["cidr"] = p.Masked().String()
	case "security_group":
		other := s.objects["group"][in.Peer.Group]
		if other == nil || other["vpc_id"] != s.objects["group"][group]["vpc_id"] {
			return bad("the source security group belongs to another VPC")
		}
		peer["security_group_id"] = in.Peer.Group
	case "ip_set":
		if s.objects["ipset"][in.Peer.IPSet] == nil && in.Peer.IPSet != ManagedIPSetID {
			return bad("ip set not found")
		}
		peer["ip_set_id"] = in.Peer.IPSet
	default:
		return bad("peer.type is required")
	}
	o := Object{"security_group_id": group, "direction": in.Direction, "protocol": in.Protocol, "ports": ports,
		"icmp_type": icmpType, "peer": peer, "action": in.Action, "description": in.Description}
	same := func(r Object) string {
		return fmt.Sprint(r["direction"], r["protocol"], r["ports"], r["icmp_type"], r["peer"], r["action"])
	}
	for _, r := range s.rules(group) {
		if r["id"] != id && same(r) == same(o) {
			return answer{status: 409, message: "InvalidPermission.Duplicate: existing rule " + r["id"].(string),
				data: Object{"code": "InvalidPermission.Duplicate", "existing_rule_id": r["id"]}}
		}
	}
	status := 201
	if id != "" {
		o["id"], status = id, 200
	}
	s.put("rule", o)
	return answer{status: status, data: maps.Clone(o)}
}
