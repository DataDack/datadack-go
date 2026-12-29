package datadacktest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// rows are the stored resources whose field has a value, in the order they were
// made.
func (s *Server) rows(kind, field string, value any) []Object {
	out := []Object{}
	for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
		if o := s.objects[kind][id]; o[field] == value {
			out = append(out, o)
		}
	}
	return out
}

func publics(rows []Object) []Object {
	out := []Object{}
	for _, o := range rows {
		out = append(out, public(o))
	}
	return out
}

type templateBody struct {
	Name                string   `json:"name"`
	Description         string   `json:"description"`
	Region              string   `json:"region"`
	MachineTypeID       string   `json:"machine_type_id"`
	ImageID             string   `json:"image_id"`
	SSHKeyID            string   `json:"ssh_key_id"`
	SecurityGroupIDs    []string `json:"security_group_ids"`
	UserData            string   `json:"user_data"`
	DiskSizeGB          int      `json:"disk_size_gb"`
	DataVolumes         []Object `json:"data_volumes"`
	PublicIPType        string   `json:"public_ip_type"`
	BillingCycle        string   `json:"billing_cycle"`
	DeleteOnTermination bool     `json:"delete_on_termination"`
}

// launchable reports what is wrong with a template, or nil.
func (s *Server) launchable(in templateBody) *answer {
	var a answer
	switch {
	case len(in.Name) < 2 || in.Region == "" || in.DiskSizeGB != 0 && in.DiskSizeGB < 10:
		a = bad("validation failed")
	case in.MachineTypeID != "" && !slices.ContainsFunc(machineTypes(), func(t Object) bool { return t["id"] == in.MachineTypeID }):
		a = bad("machine type not found")
	default:
		for _, id := range in.SecurityGroupIDs {
			if s.objects["group"][id] == nil {
				a = bad("security group %s not found", id)
				return &a
			}
		}
		return nil
	}
	return &a
}

func (in templateBody) object(version, byDefault int) Object {
	groups, _ := json.Marshal(append([]string{}, in.SecurityGroupIDs...))
	volumes := in.DataVolumes
	if volumes == nil {
		volumes = []Object{}
	}
	return Object{"name": in.Name, "version": version, "default_version": byDefault, "description": in.Description, "region": in.Region,
		"machine_type_id": optional(in.MachineTypeID), "image_id": optional(in.ImageID), "ssh_key_id": optional(in.SSHKeyID),
		"security_group_ids": string(groups), "user_data": in.UserData, "disk_size_gb": cmp.Or(in.DiskSizeGB, 10), "data_volumes": volumes,
		"public_ip_type": in.PublicIPType, "billing_cycle": in.BillingCycle}
}

// launches is the template version that a group launches from.
func (s *Server) launches(g Object) Object {
	any := s.objects["template"][g["launch_template_id"].(string)]
	if any == nil {
		return nil
	}
	want := g["launch_template_version"].(int)
	if want == 0 {
		want = any["default_version"].(int)
	}
	rows := s.rows("template", "name", any["name"])
	if want < 0 {
		return slices.MaxFunc(rows, func(a, b Object) int { return cmp.Compare(a["version"].(int), b["version"].(int)) })
	}
	for _, t := range rows {
		if t["version"] == want {
			return t
		}
	}
	return nil
}

func (s *Server) users(template any) []string {
	var out []string
	for _, g := range s.objects["asg"] {
		t := s.objects["template"][g["launch_template_id"].(string)]
		if g["status"] != "deleting" && t != nil && t["name"] == template {
			out = append(out, g["name"].(string))
		}
	}
	return out
}

func (s *Server) templates(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const templates = "compute/autoscaling/launchtemplates"
	switch {
	case is("GET", templates):
		out := []Object{}
		for _, id := range slices.Sorted(maps.Keys(s.objects["template"])) {
			out = append(out, s.objects["template"][id])
		}
		return do(ok(out))
	case is("POST", templates):
		var in templateBody
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if a := s.launchable(in); a != nil {
			return a
		}
		if len(s.rows("template", "name", in.Name)) > 0 {
			return do(broken())
		}
		o := in.object(1, 1)
		s.put("template", o)
		return do(created(maps.Clone(o)))
	}
	if len(seg) < 4 || strings.Join(seg[:3], "/") != templates {
		return nil
	}
	o := s.objects["template"][seg[3]]
	if o == nil {
		return do(missing("launch template"))
	}
	versions := s.rows("template", "name", o["name"])
	switch {
	case is("GET", templates+"/*"):
		return do(ok(o))
	case is("DELETE", templates+"/*"):
		if by := s.users(o["name"]); len(by) > 0 {
			return do(conflict(fmt.Sprintf("launch template %q is used by auto scaling group(s) %s; delete them or move them to another template first", o["name"], strings.Join(by, ", "))))
		}
		for _, v := range versions {
			delete(s.objects["template"], v["id"].(string))
		}
		return do(ok(nil))
	case is("POST", templates+"/*/versions"):
		var in struct {
			Template templateBody `json:"template"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		in.Template.Name = o["name"].(string)
		if a := s.launchable(in.Template); a != nil {
			return a
		}
		newest := 0
		for _, v := range versions {
			newest = max(newest, v["version"].(int))
		}
		v := in.Template.object(newest+1, o["default_version"].(int))
		s.put("template", v)
		return do(created(maps.Clone(v)))
	case is("PUT", templates+"/*/default-version/*"):
		n, _ := strconv.Atoi(seg[5])
		if !slices.ContainsFunc(versions, func(v Object) bool { return v["version"] == n }) {
			return do(missing("launch template version"))
		}
		for _, v := range versions {
			v["default_version"] = n
		}
		return do(ok(nil))
	case is("DELETE", templates+"/*/versions/*"):
		n, _ := strconv.Atoi(seg[5])
		for _, v := range versions {
			if v["version"] != n {
				continue
			}
			if v["default_version"] == n {
				return do(conflict(fmt.Sprintf("version %d is the default version; set another version as default first", n)))
			}
			delete(s.objects["template"], v["id"].(string))
			for _, g := range s.objects["asg"] {
				if g["launch_template_id"] == v["id"] {
					g["launch_template_id"] = o["id"]
				}
			}
			return do(ok(nil))
		}
		return do(missing(fmt.Sprintf("launch template version %d", n)))
	}
	return nil
}

// members are the VMs of a group.
func (s *Server) members(g Object) []Object { return s.rows("vm", "asg_id", g["id"]) }

// converge makes a group have the VMs it should, as the platform does by
// itself. Those take a look to run, like any VM.
func (s *Server) converge(g Object) {
	vms := s.members(g)
	for len(vms) > g["desired_capacity"].(int) {
		s.discard(vms[0])
		vms = vms[1:]
	}
	t := s.launches(g)
	for t != nil && len(vms) < g["desired_capacity"].(int) {
		s.n++
		machine := t["machine_type_id"]
		if own := g["mixed_instances_policy"].(Object)["overrides"].([]Object); len(own) > 0 {
			machine = own[0]["machine_type_id"]
		}
		vm := Object{"name": fmt.Sprintf("%s-%d", g["name"], s.n), "asg_id": g["id"], "region": g["region"], "zone": ZoneA, "machine_type_id": machine,
			"image_id": t["image_id"], "template": t["name"], "template_version": t["version"], "billing_cycle": t["billing_cycle"], "groups": []string{},
			"private_ip": fmt.Sprintf("10.0.200.%d", s.n%250), "status": "pending", "left": s.looks, "fails": s.fails,
			"public_ip": "", "public_ip_kind": "none", "public_ip_type": "none", "disk_size_gb": t["disk_size_gb"]}
		s.put("vm", vm)
		vms = append(vms, vm)
	}
	for _, tg := range g["target_group_ids"].([]string) {
		have := s.rows("target", "target_group_id", tg)
		for _, vm := range vms {
			if !slices.ContainsFunc(have, func(t Object) bool { return t["instance_id"] == vm["id"] }) {
				s.put("target", Object{"target_group_id": tg, "instance_id": vm["id"], "port": s.objects["tg"][tg]["port"], "health_status": "healthy", "target_type": "instance"})
			}
		}
	}
}

func (s *Server) discard(vm Object) {
	for _, t := range s.rows("target", "instance_id", vm["id"]) {
		delete(s.objects["target"], t["id"].(string))
	}
	delete(s.objects["vm"], vm["id"].(string))
}

func (s *Server) readGroup(g Object) answer {
	if g["status"] == "deleting" {
		if left, _ := g["left"].(int); left > 0 {
			g["left"] = left - 1
			return ok(public(g))
		}
		for _, vm := range s.members(g) {
			s.discard(vm)
		}
		for _, kind := range []string{"policy", "schedule", "refresh"} {
			for _, o := range s.rows(kind, "asg_id", g["id"]) {
				delete(s.objects[kind], o["id"].(string))
			}
		}
		delete(s.objects["asg"], g["id"].(string))
		return missing("auto scaling group")
	}
	s.converge(g)
	for _, r := range s.rows("refresh", "asg_id", g["id"]) {
		s.refresh(g, r)
	}
	return ok(public(g))
}

// refresh replaces every VM at once, one look after it was asked for.
func (s *Server) refresh(g, r Object) {
	switch r["status"] {
	case "Cancelling":
		r["status"] = "Cancelled"
	case "Pending":
		r["status"] = "InProgress"
	case "InProgress":
		for _, vm := range s.members(g) {
			if r["skip_matching"] != true || vm["template_version"] != r["target_template_version"] {
				s.discard(vm)
			}
		}
		s.converge(g)
		r["status"] = "Successful"
	}
}

func sizes(low, high, want int) *answer {
	if low > high || want < low || want > high {
		a := bad("desired capacity must be between min_size and max_size")
		return &a
	}
	return nil
}

// targetGroups checks the target groups that something is to use.
func (s *Server) targetGroups(ids []string) *answer {
	for _, id := range ids {
		if s.objects["tg"][id] == nil {
			a := missing("target group")
			return &a
		}
	}
	return nil
}

func (s *Server) createScalingGroup(body []byte) answer {
	var in struct {
		Name                string   `json:"name"`
		Description         string   `json:"description"`
		MinSize             int      `json:"min_size"`
		MaxSize             int      `json:"max_size"`
		Desired             int      `json:"desired_capacity"`
		TemplateID          string   `json:"launch_template_id"`
		Version             int      `json:"launch_template_version"`
		SubnetIDs           []string `json:"subnet_ids"`
		MachineTypeID       string   `json:"machine_type_id"`
		TargetGroupIDs      []string `json:"target_group_ids"`
		HealthCheckType     string   `json:"health_check_type"`
		HealthCheckGrace    int      `json:"health_check_grace_period"`
		Cooldown            int      `json:"cooldown_seconds"`
		MaxLifetime         *int     `json:"max_instance_lifetime"`
		TerminationPolicies []string `json:"termination_policies"`
		ZoneBalance         string   `json:"az_distribution"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if len(in.Name) < 2 || in.MaxSize < 1 || len(in.SubnetIDs) == 0 {
		return bad("validation failed")
	}
	if a := sizes(in.MinSize, in.MaxSize, in.Desired); a != nil {
		return *a
	}
	if a := s.targetGroups(in.TargetGroupIDs); a != nil {
		return *a
	}
	t := s.objects["template"][in.TemplateID]
	if t == nil {
		return missing("launch template")
	}
	overrides := []Object{}
	if in.MachineTypeID != "" {
		overrides = append(overrides, Object{"machine_type_id": in.MachineTypeID})
	}
	if in.HealthCheckType == "load_balancer" && len(in.TargetGroupIDs) == 0 {
		return bad("health_check_type elb requires a target group")
	}
	g := Object{"name": in.Name, "description": in.Description, "region": t["region"], "status": "active", "launch_template_id": in.TemplateID,
		"launch_template_version": in.Version, "min_size": in.MinSize, "max_size": in.MaxSize, "desired_capacity": in.Desired, "subnet_ids": in.SubnetIDs,
		"target_group_ids": append([]string{}, in.TargetGroupIDs...), "health_check_type": cmp.Or(in.HealthCheckType, "instance"),
		"health_check_grace_period": cmp.Or(in.HealthCheckGrace, 300), "cooldown_seconds": cmp.Or(in.Cooldown, 300), "max_instance_lifetime": in.MaxLifetime,
		"az_distribution": cmp.Or(in.ZoneBalance, "balanced_best_effort"), "revision": 1, "left": s.looks, "mixed_instances_policy": Object{"overrides": overrides}}
	if len(in.TerminationPolicies) == 0 {
		in.TerminationPolicies = []string{"OldestInstance"}
	}
	g["termination_policies"] = "{" + strings.Join(in.TerminationPolicies, ",") + "}"
	if a := s.canLaunch(g); a != nil {
		return *a
	}
	for _, id := range in.SubnetIDs {
		if s.objects["subnet"][id] == nil {
			return bad("subnet %s not found", id)
		}
	}
	s.put("asg", g)
	out := public(g)
	delete(out, "subnet_ids") // only reading one group shows them
	return created(out)
}

func (s *Server) canLaunch(g Object) *answer {
	t := s.launches(g)
	var a answer
	switch {
	case t == nil:
		a = bad("launch template version %d not found", g["launch_template_version"])
	case t["image_id"] == nil:
		a = bad("launch template version %d has no image; add one to the template before a group can launch from it", t["version"])
	case t["machine_type_id"] == nil && len(g["mixed_instances_policy"].(Object)["overrides"].([]Object)) == 0:
		a = bad("launch template version %d has no instance type; choose one for the group", t["version"])
	default:
		return nil
	}
	return &a
}

func (s *Server) updateScalingGroup(g Object, body []byte) answer {
	var in struct {
		Revision            int       `json:"revision"`
		Description         *string   `json:"description"`
		MinSize             *int      `json:"min_size"`
		MaxSize             *int      `json:"max_size"`
		Desired             *int      `json:"desired_capacity"`
		TemplateID          *string   `json:"launch_template_id"`
		Version             *int      `json:"launch_template_version"`
		TargetGroupIDs      *[]string `json:"target_group_ids"`
		HealthCheckType     *string   `json:"health_check_type"`
		HealthCheckGrace    *int      `json:"health_check_grace_period"`
		Cooldown            *int      `json:"cooldown_seconds"`
		MaxLifetime         *int      `json:"max_instance_lifetime"`
		TerminationPolicies []string  `json:"termination_policies"`
		ZoneBalance         *string   `json:"az_distribution"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if in.Revision != g["revision"] {
		return conflict("auto scaling group revision conflict")
	}
	next := maps.Clone(g)
	set(next, "description", in.Description)
	set(next, "min_size", in.MinSize)
	set(next, "max_size", in.MaxSize)
	set(next, "desired_capacity", in.Desired)
	set(next, "launch_template_version", in.Version)
	set(next, "health_check_type", in.HealthCheckType)
	set(next, "health_check_grace_period", in.HealthCheckGrace)
	set(next, "cooldown_seconds", in.Cooldown)
	set(next, "max_instance_lifetime", in.MaxLifetime)
	set(next, "az_distribution", in.ZoneBalance)
	if len(in.TerminationPolicies) > 0 {
		next["termination_policies"] = "{" + strings.Join(in.TerminationPolicies, ",") + "}"
	}
	if in.TargetGroupIDs != nil {
		if a := s.targetGroups(*in.TargetGroupIDs); a != nil {
			return *a
		}
		next["target_group_ids"] = *in.TargetGroupIDs
	}
	if in.TemplateID != nil {
		t, was := s.objects["template"][*in.TemplateID], s.objects["template"][g["launch_template_id"].(string)]
		if t == nil {
			return missing("launch template")
		}
		// Another version's id names the same template, and is not kept.
		if t["name"] != was["name"] {
			for _, r := range s.rows("refresh", "asg_id", g["id"]) {
				if r["status"] == "Pending" || r["status"] == "InProgress" {
					return conflict("an instance refresh is in progress; wait for it to finish or cancel it before switching the launch template")
				}
			}
			next["launch_template_id"] = *in.TemplateID
			if in.Version == nil {
				next["launch_template_version"] = 0
			}
		}
	}
	if a := sizes(next["min_size"].(int), next["max_size"].(int), next["desired_capacity"].(int)); a != nil {
		return *a
	}
	if next["health_check_type"] == "load_balancer" && len(next["target_group_ids"].([]string)) == 0 {
		return bad("health_check_type elb requires a target group")
	}
	if a := s.canLaunch(next); a != nil {
		return *a
	}
	next["revision"] = in.Revision + 1
	for _, tg := range g["target_group_ids"].([]string) {
		if !slices.Contains(next["target_group_ids"].([]string), tg) {
			for _, vm := range s.members(g) {
				for _, t := range s.rows("target", "instance_id", vm["id"]) {
					if t["target_group_id"] == tg {
						delete(s.objects["target"], t["id"].(string))
					}
				}
			}
		}
	}
	maps.Copy(g, next)
	out := public(g)
	delete(out, "subnet_ids")
	return ok(out)
}

// set changes a field when a request names it.
func set[T any](o Object, field string, v *T) {
	if v != nil {
		o[field] = *v
	}
}

func (s *Server) autoscaling(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const groups = "compute/autoscaling"
	if len(seg) < 2 || seg[1] != "autoscaling" {
		return nil
	}
	if a := s.templates(r, seg, is, body); a != nil {
		return a
	}
	switch {
	case is("GET", groups):
		return do(s.list(r, "asg"))
	case is("POST", groups):
		return do(s.createScalingGroup(body))
	}
	if len(seg) < 3 {
		return nil
	}
	g := s.objects["asg"][seg[2]]
	if g == nil {
		return do(missing("auto scaling group"))
	}
	// child adds, lists or deletes what hangs off a group.
	child := func(path, kind, name string, in any) *answer {
		switch {
		case is("GET", groups+"/*/"+path):
			return do(ok(publics(s.rows(kind, "asg_id", g["id"]))))
		case is("POST", groups+"/*/"+path):
			if a := s.decode(body, in); a != nil {
				return a
			}
			o := Object{}
			raw, _ := json.Marshal(in)
			_ = json.Unmarshal(raw, &o)
			o["asg_id"] = g["id"]
			s.put(kind, o)
			return do(created(maps.Clone(o)))
		case is("DELETE", groups+"/*/"+path+"/*"):
			if s.objects[kind][seg[4]] == nil {
				return do(missing(name))
			}
			delete(s.objects[kind], seg[4])
			return do(ok(nil))
		}
		return nil
	}
	switch {
	case is("GET", groups+"/*"):
		return do(s.readGroup(g))
	case is("PUT", groups+"/*"):
		return do(s.updateScalingGroup(g, body))
	case is("DELETE", groups+"/*"):
		g["status"], g["left"], g["desired_capacity"] = "deleting", s.looks, 0
		return do(ok(nil))
	case is("GET", groups+"/*/instances"):
		out := []Object{}
		for _, vm := range s.members(g) {
			s.readVM(vm)
			state := "pending"
			if vm["status"] == "running" {
				state = "InService"
			}
			out = append(out, Object{"instance_id": vm["id"], "name": vm["name"], "lifecycle_state": state, "health_status": "Healthy", "status": vm["status"],
				"provision_error": vm["provision_error"], "zone": vm["zone"], "private_ip": vm["private_ip"], "public_ip": vm["public_ip"],
				"launch_template_name": vm["template"], "launch_template_version": vm["template_version"]})
		}
		return do(ok(out))
	case is("PUT", groups+"/*/mixed-instances"):
		var in struct {
			Overrides []Object `json:"overrides"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		next := maps.Clone(g)
		next["mixed_instances_policy"] = Object{"overrides": append([]Object{}, in.Overrides...)}
		if a := s.canLaunch(next); a != nil {
			return a
		}
		next["revision"] = g["revision"].(int) + 1
		maps.Copy(g, next)
		return do(ok(public(g)))
	case is("GET", groups+"/*/instance-refreshes"):
		rows := s.rows("refresh", "asg_id", g["id"])
		slices.Reverse(rows)
		out := publics(rows)
		for _, r := range rows {
			s.refresh(g, r)
		}
		return do(ok(out))
	case is("POST", groups+"/*/instance-refreshes"):
		var in struct {
			Version int  `json:"target_template_version"`
			Min     int  `json:"min_healthy_percentage"`
			Max     int  `json:"max_healthy_percentage"`
			Skip    bool `json:"skip_matching"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.Version < 1 {
			return do(bad("validation failed"))
		}
		next := maps.Clone(g)
		next["launch_template_version"] = in.Version
		if a := s.canLaunch(next); a != nil {
			return a
		}
		maps.Copy(g, next)
		o := Object{"asg_id": g["id"], "status": "Pending", "target_template_version": in.Version, "skip_matching": in.Skip,
			"min_healthy_percentage": cmp.Or(in.Min, 90), "max_healthy_percentage": cmp.Or(in.Max, 100), "reason": ""}
		s.put("refresh", o)
		return do(answer{status: 202, data: maps.Clone(o)})
	case is("POST", groups+"/*/instance-refreshes/*/cancel"):
		if o := s.objects["refresh"][seg[4]]; o != nil && (o["status"] == "Pending" || o["status"] == "InProgress") {
			o["status"] = "Cancelling"
		}
		return do(ok(nil))
	}
	if a := child("policies", "policy", "scaling policy", &struct {
		Name             string  `json:"name"`
		Type             string  `json:"policy_type"`
		Metric           string  `json:"metric"`
		TargetValue      float64 `json:"target_value"`
		Adjustment       int     `json:"adjustment"`
		ScaleInCooldown  int     `json:"scale_in_cooldown_s"`
		ScaleOutCooldown int     `json:"scale_out_cooldown_s"`
	}{ScaleInCooldown: 300, ScaleOutCooldown: 60}); a != nil {
		return a
	}
	return child("scheduled-actions", "schedule", "scheduled action", &struct {
		Name     string `json:"name"`
		Cron     string `json:"cron"`
		Timezone string `json:"timezone"`
		MinSize  *int   `json:"min_size,omitempty"`
		MaxSize  *int   `json:"max_size,omitempty"`
		Desired  *int   `json:"desired_capacity,omitempty"`
	}{Timezone: "UTC"})
}
