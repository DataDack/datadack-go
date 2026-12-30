package datadacktest

import (
	"fmt"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// Ids of the images and the names of the machine types that every Server has.
const (
	ImageUbuntu2404 = "0f000000-0000-7000-8000-000000002404"
	ImageUbuntu2604 = "0f000000-0000-7000-8000-000000002604"
	ImageWindows    = "0f000000-0000-7000-8000-000000002025"
	MachineSmall    = "dd.compute.8"
	MachineLarge    = "dd.compute.16"
	// MachineLargeFormerID is an id that older VMs carry for MachineLarge.
	MachineLargeFormerID = "0f100000-0000-7000-8000-000000000099"
)

func machineTypes() []Object {
	row := func(n int, name string, cpus, memory, price int, former ...string) Object {
		return Object{"id": fmt.Sprintf("0f100000-0000-7000-8000-%012d", n), "name": name, "family": "compute", "architecture": "x86_64",
			"description": name, "vcpus": cpus, "ram_gb": memory, "gpu_count": 0, "price_monthly": price, "merged_ids": former}
	}
	return []Object{row(2, MachineLarge, 8, 16, 11330, MachineLargeFormerID), row(1, MachineSmall, 4, 8, 5660)}
}

func images() []Object {
	version := func(id, version, name string, isDefault bool) Object {
		return Object{"id": id, "os_version": version, "name": name, "architecture": "x86_64", "is_default": isDefault, "status": "available", "min_disk_gb": 4}
	}
	return []Object{
		{"name": "ubuntu", "is_active": true, "versions": []Object{version(ImageUbuntu2604, "26.04", "Ubuntu 26.04 LTS", true), version(ImageUbuntu2404, "24.04", "Ubuntu 24.04 LTS", false)}},
		{"name": "windows", "is_active": true, "versions": []Object{version(ImageWindows, "2025", "Windows Server 2025", true)}},
	}
}

func conflict(message string) answer { return answer{status: 409, message: message} }

func created(data any) answer { return answer{status: 201, data: data} }

// broken is how the API reports what it did not foresee.
func broken() answer {
	return answer{status: 500, message: "the service could not complete this request (ref test)"}
}

const (
	stopFirst   = "stop the instance to change its public IP; the guest takes its address when it boots"
	hasSnapshot = "delete the instance's snapshots first"
)

func (s *Server) compute(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	// one finds the resource named by the path, then answers with f.
	one := func(kind, name string, f func(Object) answer) *answer {
		if o := s.objects[kind][seg[2]]; o != nil {
			return do(f(o))
		}
		return do(missing(name))
	}
	show := func(o Object) answer { return ok(public(o)) }
	const disk, address, machine = "compute/diskstorage", "vpc/staticips", "compute/instances"
	switch {
	case is("GET", "platform/pricing/vm-prices"):
		return do(ok(machineTypes()))
	case is("GET", "platform/infra/catalog/images"):
		return do(ok(images()))

	case is("GET", "compute/sshkeys"):
		return do(s.list(r, "key"))
	case is("POST", "compute/sshkeys"):
		return do(s.createKey(body))
	case is("GET", "compute/sshkeys/*"):
		return one("key", "ssh key", show)
	case is("DELETE", "compute/sshkeys/*"):
		return one("key", "ssh key", func(Object) answer { delete(s.objects["key"], seg[2]); return ok(nil) })

	case is("GET", address):
		return do(s.list(r, "ip"))
	case is("POST", address):
		return do(s.createIP(body))
	case is("GET", address+"/*"):
		return one("ip", "static ip", show)
	case is("DELETE", address+"/*"):
		return one("ip", "static ip", func(o Object) answer {
			if a := s.detachIP(o); a != nil {
				return *a
			}
			delete(s.objects["ip"], seg[2])
			return ok(nil)
		})
	case is("POST", address+"/*/assign"):
		return one("ip", "static ip", func(o Object) answer { return s.attachIP(o, body) })
	case is("POST", address+"/*/unassign"):
		return one("ip", "static ip", func(o Object) answer {
			if a := s.detachIP(o); a != nil {
				return *a
			}
			return show(o)
		})

	case is("GET", disk):
		return do(s.list(r, "disk"))
	case is("POST", disk):
		return do(s.createDisk(body))
	case is("GET", disk+"/*"):
		return one("disk", "disk", show)
	case is("PUT", disk+"/*"):
		return one("disk", "disk", func(o Object) answer { return s.rename(o, body, false) })
	case is("DELETE", disk+"/*"):
		return one("disk", "disk", func(o Object) answer {
			switch {
			case o["is_boot"] == true:
				return conflict("the boot disk is managed by its instance and cannot be detached or deleted directly")
			case o["instance_id"] != nil:
				return conflict("cannot delete a disk that is attached to an instance; detach it first")
			}
			delete(s.objects["disk"], seg[2])
			return ok(nil)
		})
	case is("POST", disk+"/*/resize"):
		return one("disk", "disk", func(o Object) answer { return s.resizeDisk(o, body) })
	case is("POST", disk+"/*/attach"):
		return one("disk", "disk", func(o Object) answer { return s.attachDisk(o, body) })
	case is("POST", disk+"/*/detach"):
		return one("disk", "disk", func(o Object) answer {
			vm, _ := o["instance_id"].(string)
			if len(s.named("snapshot", "instance_id", vm)) > 0 {
				return conflict(hasSnapshot)
			}
			o["instance_id"], o["status"] = nil, "available"
			return show(o)
		})

	case is("GET", "billing/charge/subscriptions"):
		rows := []Object{}
		for _, kind := range []string{"vm", "disk", "ip", "lb"} {
			if o := s.objects[kind][r.URL.Query().Get("resource_id")]; o != nil && o["billing_cycle"] != nil {
				rows = append(rows, Object{"resource_id": o["id"], "cycle": "monthly", "status": "cancelled"},
					Object{"resource_id": o["id"], "cycle": o["billing_cycle"], "status": "active"})
			}
		}
		return do(ok(rows))

	case len(seg) > 1 && seg[1] == "snapshots":
		return s.snapshots(r, seg, is, body)

	case is("GET", machine):
		return do(s.list(r, "vm"))
	case is("POST", machine):
		return do(s.createVM(body))
	case is("GET", machine+"/*"):
		return one("vm", "instance", s.readVM)
	case is("PUT", machine+"/*"):
		return one("vm", "instance", func(o Object) answer { return s.rename(o, body, true) })
	case is("DELETE", machine+"/*"):
		return one("vm", "instance", s.deleteVM)
	case is("POST", machine+"/*/scheduled-deletion"):
		return one("vm", "instance", func(o Object) answer { o["delete_at"] = "2027-01-31T17:30:00Z"; return show(o) })
	case is("DELETE", machine+"/*/scheduled-deletion"):
		return one("vm", "instance", func(o Object) answer { delete(o, "delete_at"); return show(o) })
	case is("POST", machine+"/*/actions/stop"):
		return one("vm", "instance", func(o Object) answer { return s.power(o, "running", "stopping", "stopped") })
	case is("POST", machine+"/*/actions/start"):
		return one("vm", "instance", func(o Object) answer { return s.power(o, "stopped", "starting", "running") })
	case is("POST", machine+"/*/machine-type"):
		return one("vm", "instance", func(o Object) answer {
			var in struct {
				ID string `json:"machine_type_id"`
			}
			if a := s.decode(body, &in); a != nil {
				return *a
			}
			switch {
			case o["status"] != "stopped":
				return conflict("stop the instance before changing its configuration")
			case o["machine_type_id"] == in.ID:
				return conflict("the instance already uses that machine type")
			}
			o["machine_type_id"] = in.ID
			return show(o)
		})
	case is("POST", machine+"/*/billing-cycle"):
		return one("vm", "instance", func(o Object) answer { return s.changeBilling(o, body) })
	case is("POST", machine+"/*/public-ip"), is("POST", machine+"/*/public-ip/type"), is("POST", machine+"/*/public-ip/release"):
		return one("vm", "instance", func(o Object) answer { return s.changeAddress(o, seg[len(seg)-1], body) })
	case is("GET", machine+"/*/securitygroups"):
		return one("vm", "instance", func(o Object) answer {
			out := []Object{}
			for _, id := range o["groups"].([]string) {
				out = append(out, s.group(id))
			}
			return ok(out)
		})
	case is("POST", machine+"/*/securitygroups"):
		return one("vm", "instance", func(o Object) answer {
			var in struct {
				ID string `json:"security_group_id"`
			}
			if a := s.decode(body, &in); a != nil {
				return *a
			}
			if a := s.usable([]string{in.ID}, o["vpc_id"]); a != nil {
				return *a
			}
			if groups := o["groups"].([]string); !slices.Contains(groups, in.ID) {
				o["groups"] = append(slices.Clone(groups), in.ID)
			}
			return ok(nil)
		})
	case is("DELETE", machine+"/*/securitygroups/*"):
		return one("vm", "instance", func(o Object) answer {
			groups := slices.Clone(o["groups"].([]string))
			i := slices.Index(groups, seg[4])
			switch {
			case i < 0:
				return answer{status: 404, message: "security group is not attached to this instance"}
			case len(groups) == 1:
				return conflict("cannot detach the last security group; an instance must keep at least one")
			}
			o["groups"] = slices.Delete(groups, i, i+1)
			return ok(nil)
		})
	}
	return nil
}

func (s *Server) createKey(body []byte) answer {
	var in struct {
		Name      string `json:"name"`
		PublicKey string `json:"public_key"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	parts := strings.Fields(in.PublicKey)
	if len(in.Name) < 2 || len(parts) == 0 {
		return bad("validation failed")
	}
	material := parts[min(1, len(parts)-1)]
	fingerprint := fmt.Sprintf("%x", material)
	for _, k := range s.named("key", "fingerprint", fingerprint) {
		return conflict(fmt.Sprintf("this ssh key is already saved in the account as %q (%s)", k["name"], k["id"]))
	}
	o := Object{"name": in.Name, "public_key": in.PublicKey, "fingerprint": fingerprint}
	s.put("key", o)
	return created(maps.Clone(o))
}

func (s *Server) address() string {
	s.n++
	return fmt.Sprintf("203.0.113.%d", s.n%250+1)
}

func (s *Server) createIP(body []byte) answer {
	var in struct {
		Name         string `json:"name"`
		Region       string `json:"region"`
		BillingCycle string `json:"billing_cycle"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if len(in.Name) < 2 {
		return bad("validation failed")
	}
	if in.Region != Region {
		return broken()
	}
	o := Object{"name": in.Name, "region": in.Region, "ip_address": s.address(), "status": "available", "association_type": "",
		"association_id": nil, "billing_cycle": in.BillingCycle}
	s.put("ip", o)
	return created(maps.Clone(o))
}

func (s *Server) attachIP(o Object, body []byte) answer {
	var in struct {
		ID string `json:"instance_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	vm := s.objects["vm"][in.ID]
	kind, _ := o["association_type"].(string)
	switch {
	case vm == nil:
		return missing("instance")
	case kind != "" && kind != "instance":
		return conflict("this address is attached to a load balancer or gateway; detach it there before assigning it to an instance")
	case vm["status"] != "stopped":
		return conflict(stopFirst)
	}
	o["status"], o["association_type"], o["association_id"] = "associated", "instance", in.ID
	o["billing_cycle"] = vm["billing_cycle"]
	vm["public_ip"], vm["public_ip_type"], vm["public_ip_kind"] = o["ip_address"], "static", "reserved"
	return ok(public(o))
}

func (s *Server) detachIP(o Object) *answer {
	id, _ := o["association_id"].(string)
	if id == "" {
		return nil
	}
	if o["association_type"] != "instance" {
		a := conflict("this address is attached to a load balancer, gateway or app; detach it there before releasing it")
		return &a
	}
	if vm := s.objects["vm"][id]; vm != nil {
		if vm["status"] != "stopped" {
			a := conflict(stopFirst)
			return &a
		}
		vm["public_ip"], vm["public_ip_type"], vm["public_ip_kind"] = "", "none", "none"
	}
	o["status"], o["association_type"], o["association_id"] = "available", "", nil
	return nil
}

func (s *Server) createDisk(body []byte) answer {
	var in struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		SizeGB       int    `json:"size_gb"`
		Region       string `json:"region"`
		Zone         string `json:"zone"`
		BillingCycle string `json:"billing_cycle"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if len(in.Name) < 2 || in.SizeGB < 1 || in.Region == "" {
		return bad("validation failed")
	}
	o := Object{"name": in.Name, "description": in.Description, "size_gb": in.SizeGB, "region": in.Region, "zone": in.Zone, "status": "available",
		"is_boot": false, "delete_on_termination": false, "instance_id": nil, "billing_cycle": in.BillingCycle}
	s.put("disk", o)
	return created(maps.Clone(o))
}

func (s *Server) resizeDisk(o Object, body []byte) answer {
	var in struct {
		SizeGB int `json:"size_gb"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	id, _ := o["instance_id"].(string)
	switch vm := s.objects["vm"][id]; {
	case in.SizeGB <= o["size_gb"].(int):
		return conflict("a disk can only grow: the new size must be larger than the current one")
	case len(s.named("snapshot", "instance_id", id)) > 0:
		return conflict(hasSnapshot)
	case vm != nil && vm["status"] != "stopped":
		return conflict("stop the instance this disk is attached to before resizing it")
	case vm == nil && o["held_by"] != nil:
		return conflict("attach the disk to a stopped instance to resize it")
	case vm != nil && o["is_boot"] == true:
		vm["disk_size_gb"] = in.SizeGB
	}
	o["size_gb"] = in.SizeGB
	return ok(public(o))
}

func (s *Server) attachDisk(o Object, body []byte) answer {
	var in struct {
		ID string `json:"instance_id"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	vm := s.objects["vm"][in.ID]
	switch {
	case o["status"] == "in_use":
		return conflict("disk is already attached")
	case vm == nil:
		return missing("target instance")
	case len(s.named("snapshot", "instance_id", in.ID)) > 0:
		return conflict(hasSnapshot)
	case vm["status"] == "pending":
		return conflict("the instance is not running on a host yet; try again once it has launched")
	case vm["zone"] != o["zone"]:
		return conflict("this disk's data is stored on a different host than the instance; it can only be attached to instances on the same host")
	}
	o["status"], o["instance_id"], o["held_by"] = "in_use", in.ID, in.ID
	o["billing_cycle"] = vm["billing_cycle"]
	return ok(public(o))
}

// rename is the update of a disk or a VM: it ignores what is empty.
func (s *Server) rename(o Object, body []byte, vm bool) answer {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Protection  *bool  `json:"termination_protection"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	if in.Protection != nil && !vm {
		s.t.Errorf("a disk has no termination_protection")
	}
	if in.Name != "" {
		o["name"] = in.Name
	}
	if in.Description != "" {
		o["description"] = in.Description
	}
	if in.Protection != nil {
		o["termination_protection"] = *in.Protection
	}
	return ok(public(o))
}

// usable checks security groups that a VM is to get.
func (s *Server) usable(ids []string, vpc any) *answer {
	for _, id := range ids {
		var a answer
		switch g := s.objects["group"][id]; {
		case g == nil:
			a = bad("security group not found")
		case g["vpc_id"] != vpc:
			a = bad("an instance in a VPC can only use security groups of that VPC")
		default:
			continue
		}
		return &a
	}
	return nil
}

func (s *Server) createVM(body []byte) answer {
	var in struct {
		Name                  string   `json:"name"`
		Description           string   `json:"description"`
		Region                string   `json:"region"`
		Zone                  string   `json:"zone"`
		MachineTypeID         string   `json:"machine_type_id"`
		ImageID               string   `json:"image_id"`
		SubnetID              string   `json:"subnet_id"`
		SecurityGroupIDs      []string `json:"security_group_ids"`
		SSHKeyID              string   `json:"ssh_key_id"`
		ResourceGroupID       string   `json:"resource_group_id"`
		UserData              string   `json:"user_data"`
		PrivateIP             string   `json:"private_ip"`
		DiskSizeGB            int      `json:"disk_size_gb"`
		PublicIPType          string   `json:"public_ip_type"`
		TerminationProtection bool     `json:"termination_protection"`
		DeleteOnTermination   bool     `json:"delete_on_termination"`
		BillingCycle          string   `json:"billing_cycle"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	switch {
	case len(in.Name) < 2 || in.Region == "" || in.DiskSizeGB != 0 && in.DiskSizeGB < 10:
		return bad("validation failed")
	case !slices.ContainsFunc(machineTypes(), func(t Object) bool { return t["id"] == in.MachineTypeID }):
		return bad("machine type not found")
	case in.ImageID == ImageWindows:
		return bad("a Windows image needs an administrator password")
	case in.ImageID != ImageUbuntu2404 && in.ImageID != ImageUbuntu2604:
		return bad("image not found")
	case in.SSHKeyID != "" && s.objects["key"][in.SSHKeyID] == nil:
		return bad("SSH key not found in this account")
	case in.UserData != "" && !strings.HasPrefix(in.UserData, "#"):
		return bad("user_data must start with #cloud-config, #!, #cloud-boothook or #include")
	}
	var vpc any
	private := ""
	if in.SubnetID != "" {
		sub := s.objects["subnet"][in.SubnetID]
		if sub == nil {
			return bad("subnet not found")
		}
		i := slices.IndexFunc(zones(), func(z Object) bool { return z["id"] == sub["availability_zone_id"] })
		if zone := zones()[i]["code"].(string); in.Zone == "" {
			in.Zone = zone
		} else if in.Zone != zone {
			return bad("subnet is not in the selected availability zone")
		}
		vpc = sub["vpc_id"]
		net := netip.MustParsePrefix(sub["cidr"].(string))
		private = in.PrivateIP
		if private == "" {
			ip := net.Addr().Next()
			for range len(s.objects["vm"]) + 1 {
				ip = ip.Next()
			}
			private = ip.String()
		} else if ip, err := netip.ParseAddr(private); err != nil || !net.Contains(ip) {
			return bad("private IP is not a usable host address in the subnet")
		}
	}
	if a := s.usable(in.SecurityGroupIDs, vpc); a != nil {
		return *a
	}
	if len(in.SecurityGroupIDs) == 0 && vpc != nil {
		for id, g := range s.objects["group"] {
			if g["vpc_id"] == vpc && g["is_default"] == true {
				in.SecurityGroupIDs = []string{id}
			}
		}
	}
	size := max(in.DiskSizeGB, 4)
	o := Object{"name": in.Name, "description": in.Description, "region": in.Region, "zone": in.Zone, "machine_type_id": in.MachineTypeID,
		"image_id": in.ImageID, "vpc_id": vpc, "subnet_id": optional(in.SubnetID), "ssh_key_id": optional(in.SSHKeyID),
		"resource_group_id": optional(in.ResourceGroupID), "user_data": in.UserData, "private_ip": private, "disk_size_gb": size,
		"public_ip": "", "termination_protection": in.TerminationProtection, "hostname": "vm-" + strings.ReplaceAll(private, ".", "-"),
		"status": "pending", "left": s.looks, "fails": s.fails, "groups": slices.Clone(in.SecurityGroupIDs), "billing_cycle": in.BillingCycle}
	switch in.PublicIPType {
	case "ephemeral":
		o["public_ip_kind"], o["public_ip"] = "dynamic", s.address()
	case "static":
		o["public_ip_kind"], o["public_ip"] = "static", s.address()
	default:
		in.PublicIPType, o["public_ip_kind"] = "none", "none"
	}
	o["public_ip_type"] = in.PublicIPType
	id := s.put("vm", o)
	s.put("disk", Object{"name": in.Name + "-boot", "size_gb": size, "region": in.Region, "zone": in.Zone, "status": "in_use", "is_boot": true,
		"delete_on_termination": in.DeleteOnTermination, "instance_id": id})
	return created(public(o))
}

// changeBilling moves a VM and what is attached to it to another billing cycle.
func (s *Server) changeBilling(o Object, body []byte) answer {
	var in struct {
		BillingCycle string `json:"billing_cycle"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	switch {
	case in.BillingCycle != "hourly" && in.BillingCycle != "monthly":
		return bad("validation failed")
	case o["status"] != "running" && o["status"] != "stopped":
		return conflict("billing can be changed only while the instance is running or stopped")
	case o["billing_cycle"] == in.BillingCycle:
		return conflict("the resource is already billed on that cycle")
	}
	o["billing_cycle"] = in.BillingCycle
	for kind, field := range map[string]string{"disk": "instance_id", "ip": "association_id"} {
		for _, attached := range s.objects[kind] {
			if attached[field] == o["id"] {
				attached["billing_cycle"] = in.BillingCycle
			}
		}
	}
	return ok(Object{"billing_cycle": in.BillingCycle})
}

// readVM moves a VM one look further to its end state.
func (s *Server) readVM(o Object) answer {
	id := o["id"].(string)
	if left, _ := o["left"].(int); left > 0 {
		o["left"] = left - 1
		return ok(public(o))
	}
	switch o["status"] {
	case "pending":
		o["status"] = "running"
		if why, _ := o["fails"].(string); why != "" {
			o["status"], o["provision_error"] = "failed", why
		}
	case "stopping":
		o["status"] = "stopped"
		if o["public_ip_kind"] == "dynamic" {
			o["public_ip"] = ""
		}
	case "starting":
		o["status"] = "running"
		if o["public_ip_kind"] == "dynamic" {
			o["public_ip"] = s.address()
		}
	case "deleting":
		for disk, d := range s.objects["disk"] {
			if d["instance_id"] == id {
				delete(s.objects["disk"], disk)
			}
		}
		for snapshot, d := range s.objects["snapshot"] {
			if d["instance_id"] == id {
				delete(s.objects["snapshot"], snapshot)
			}
		}
		for _, o := range s.rows("vmschedule", "instance_id", id) {
			delete(s.objects["vmschedule"], o["id"].(string))
		}
		for _, ip := range s.objects["ip"] {
			if ip["association_id"] == id {
				ip["status"], ip["association_type"], ip["association_id"] = "available", "", nil
			}
		}
		delete(s.objects["vm"], id)
		return missing("instance")
	}
	return ok(public(o))
}

func (s *Server) deleteVM(o Object) answer {
	if o["termination_protection"] == true {
		return conflict("termination protection is enabled; disable it before deleting")
	}
	if s.holds && o["billing_cycle"] == "monthly" {
		return answer{status: 409, code: "BillingMonthNotOver", message: fmt.Sprintf("%v is billed monthly and stays until its billing month ends on 31 January 2027. "+
			"Schedule it to be deleted then, or contact support to delete it earlier.", o["name"])}
	}
	var held []string
	for _, d := range s.objects["disk"] {
		if d["held_by"] == o["id"] && (d["instance_id"] != o["id"] || d["delete_on_termination"] != true) {
			held = append(held, d["name"].(string))
		}
	}
	if len(held) > 0 {
		return conflict("this instance holds data disks that would be destroyed with it; delete them, attach them to another instance on the same host, " +
			"or turn on delete-on-termination first: " + strings.Join(held, ", "))
	}
	o["status"], o["left"] = "deleting", s.looks
	return ok(nil)
}

func (s *Server) power(o Object, from, via, to string) answer {
	switch o["status"] {
	case from:
		o["status"], o["left"] = via, s.looks
	case to:
	default:
		return conflict("another lifecycle operation is in progress for this instance")
	}
	return ok(public(o))
}

func (s *Server) changeAddress(o Object, action string, body []byte) answer {
	var in struct {
		Type string `json:"type"`
		Keep bool   `json:"keep_reservation"`
	}
	if a := s.decode(body, &in); a != nil {
		return *a
	}
	have := o["public_ip_kind"]
	switch {
	case have == "reserved":
		return conflict("this instance's public IP is a reserved static IP; detach it first")
	case action != "type" && o["status"] != "stopped":
		return conflict(stopFirst)
	case action != "public-ip" && have == "none", action == "type" && o["public_ip"] == "":
		return conflict("this instance has no public IP")
	case action == "public-ip" && have != "none" && have != in.Type:
		return conflict("this instance already has a public IP; release it or change it instead")
	case action == "release":
		o["public_ip"], o["public_ip_kind"], o["public_ip_type"] = "", "none", "none"
		return ok(public(o))
	}
	o["public_ip_kind"], o["public_ip_type"] = in.Type, map[string]string{"static": "static", "dynamic": "ephemeral"}[in.Type]
	if in.Type == "static" && o["public_ip"] == "" {
		o["public_ip"] = s.address()
	}
	return ok(public(o))
}
