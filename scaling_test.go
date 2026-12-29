package datadack_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func subnetIn(t *testing.T, c *datadack.Client, ctx context.Context, vpcID, cidr string) string {
	t.Helper()
	zone := must[*datadack.Zone](t)(c.Zones.ByCode(ctx, datadacktest.ZoneA))
	sub := must[*datadack.Subnet](t)(c.Subnets.Create(ctx, datadack.SubnetCreate{VPCID: vpcID, CIDR: cidr, Region: datadacktest.Region, AvailabilityZoneID: zone.ID}))
	return must[*datadack.Subnet](t)(c.Subnets.WaitAvailable(ctx, sub.ID)).ID
}

func webTemplate(t *testing.T, c *datadack.Client, ctx context.Context) datadack.LaunchTemplateInput {
	t.Helper()
	small := must[*datadack.MachineType](t)(c.Catalog.MachineTypeByName(ctx, datadacktest.MachineSmall))
	return datadack.LaunchTemplateInput{Name: "web", Region: datadacktest.Region, MachineTypeID: small.ID, ImageID: datadacktest.ImageUbuntu2404}
}

func size(n int) *int { return &n }

func TestLaunchTemplateVersions(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	g := must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: "web", VPCID: v.ID}))
	in := webTemplate(t, c, ctx)
	in.SecurityGroupIDs, in.PublicIP, in.DataDisks = []string{g.ID}, datadack.PublicIPDynamic, []datadack.LaunchDataDisk{{SizeGB: 20}}
	one := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Create(ctx, in))
	if one.Version != 1 || one.BillingCycle != datadack.BillingHourly || one.PublicIP() != datadack.PublicIPDynamic ||
		!slices.Equal(one.SecurityGroupIDs, []string{g.ID}) || len(one.DataDisks) != 1 || one.DataDisks[0].SizeGB != 20 {
		t.Errorf("%+v", one)
	}
	in.SecurityGroupIDs = nil
	two := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.CreateVersion(ctx, one.ID, in))
	if two.Version != 2 || two.DefaultVersion != 1 || len(two.SecurityGroupIDs) != 0 {
		t.Errorf("%+v", two)
	}
	if d := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Default(ctx, two.ID)); d.ID != one.ID {
		t.Errorf("a new version became the default: %+v", d)
	}
	if err := c.LaunchTemplates.DeleteVersion(ctx, one.ID, 1); !datadack.IsConflict(err) {
		t.Errorf("the default version was deleted: %v", err)
	}
	if err := errors.Join(c.LaunchTemplates.SetDefault(ctx, one.ID, 2), c.LaunchTemplates.DeleteVersion(ctx, two.ID, 1)); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.LaunchTemplate](t)(c.LaunchTemplates.Versions(ctx, two.ID)); len(rows) != 1 || rows[0].ID != two.ID {
		t.Errorf("%+v", rows)
	}
	if err := c.LaunchTemplates.Delete(ctx, two.ID); err != nil {
		t.Error(err)
	}
	if _, err := c.LaunchTemplates.Get(ctx, two.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
}

func TestAutoScalingGroup(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	sub := subnetIn(t, c, ctx, v.ID, "10.0.1.0/24")
	in := webTemplate(t, c, ctx)
	tpl := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Create(ctx, in))
	g := must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Create(ctx, datadack.AutoScalingGroupCreate{
		Name: "web", MinSize: 1, MaxSize: 4, DesiredSize: 2, LaunchTemplateID: tpl.ID, SubnetIDs: []string{sub}}))
	if !slices.Equal(g.SubnetIDs, []string{sub}) {
		t.Errorf("subnets %v", g.SubnetIDs)
	}
	if err := c.AutoScaling.WaitForVMs(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	g = must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Get(ctx, g.ID))
	if !slices.Equal(g.SubnetIDs, []string{sub}) || !slices.Equal(g.TerminationPolicies, []string{"OldestInstance"}) || len(g.MachineTypeIDs()) != 0 {
		t.Errorf("%+v", g)
	}
	if vms := must[[]datadack.GroupVM](t)(c.AutoScaling.VMs(ctx, g.ID)); len(vms) != 2 || !vms[0].InService() || vms[0].Version != 1 {
		t.Errorf("%+v", vms)
	}

	// The group takes the size it has along when the limits move past it.
	g = must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Update(ctx, g.ID, datadack.AutoScalingGroupUpdate{MinSize: size(3)}))
	if g.DesiredSize != 3 {
		t.Errorf("desired %d", g.DesiredSize)
	}
	// Scaling changed the group between our read and our write.
	s.Inject(datadacktest.Fault{Method: "PUT", Path: "/api/v1/compute/autoscaling/", Status: 409, Message: "auto scaling group revision conflict"})
	g = must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Update(ctx, g.ID, datadack.AutoScalingGroupUpdate{MinSize: size(0), DesiredSize: size(1)}))
	if g.MinSize != 0 || g.DesiredSize != 1 {
		t.Errorf("%+v", g)
	}
	if _, err := c.AutoScaling.Update(ctx, g.ID, datadack.AutoScalingGroupUpdate{DesiredSize: size(9)}); err == nil {
		t.Error("a size above the maximum was taken")
	}

	large := must[*datadack.MachineType](t)(c.Catalog.MachineTypeByName(ctx, datadacktest.MachineLarge))
	g = must[*datadack.AutoScalingGroup](t)(c.AutoScaling.SetMachineTypes(ctx, g.ID, []string{large.ID}))
	if !slices.Equal(g.MachineTypeIDs(), []string{large.ID}) {
		t.Errorf("%v", g.MachineTypeIDs())
	}
	if err := c.LaunchTemplates.Delete(ctx, tpl.ID); !datadack.IsConflict(err) {
		t.Errorf("a template in use was deleted: %v", err)
	}
	if err := errors.Join(c.AutoScaling.Delete(ctx, g.ID), c.AutoScaling.WaitGone(ctx, g.ID), c.LaunchTemplates.Delete(ctx, tpl.ID)); err != nil {
		t.Error(err)
	}
	if left := s.All("vm"); len(left) > 0 {
		t.Errorf("the group left VMs behind: %v", left)
	}
}

func TestReplacingTheVMsOfAGroup(t *testing.T) {
	_, c, ctx := connect(t)
	v := network(t, c, ctx)
	in := webTemplate(t, c, ctx)
	tpl := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Create(ctx, in))
	g := must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Create(ctx, datadack.AutoScalingGroupCreate{
		Name: "web", MinSize: 1, MaxSize: 2, DesiredSize: 1, LaunchTemplateID: tpl.ID, SubnetIDs: []string{subnetIn(t, c, ctx, v.ID, "10.0.1.0/24")}}))
	if err := c.AutoScaling.WaitForVMs(ctx, g.ID); err != nil {
		t.Fatal(err)
	}
	must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.CreateVersion(ctx, tpl.ID, in))
	r := must[*datadack.Refresh](t)(c.AutoScaling.StartRefresh(ctx, g.ID, datadack.RefreshInput{Version: 2, MaxHealthyPercent: 200}))
	if !r.Running() {
		t.Errorf("%+v", r)
	}
	for range 3 {
		must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Get(ctx, g.ID))
	}
	if vms := must[[]datadack.GroupVM](t)(c.AutoScaling.VMs(ctx, g.ID)); len(vms) != 1 || vms[0].Version != 2 {
		t.Errorf("%+v", vms)
	}
	must[*datadack.Refresh](t)(c.AutoScaling.StartRefresh(ctx, g.ID, datadack.RefreshInput{Version: 1}))
	if err := c.AutoScaling.CancelRefreshes(ctx, g.ID); err != nil {
		t.Error(err)
	}
	if rows := must[[]datadack.Refresh](t)(c.AutoScaling.Refreshes(ctx, g.ID)); rows[0].Status != "Cancelled" || rows[1].Status != "Successful" {
		t.Errorf("%+v", rows)
	}
}

func TestWaitForVMsSaysWhatIsWrong(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	sub := subnetIn(t, c, ctx, v.ID, "10.0.1.0/24")
	tpl := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Create(ctx, webTemplate(t, c, ctx)))
	s.FailProvisioning("no capacity")
	g := must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Create(ctx, datadack.AutoScalingGroupCreate{
		Name: "web", MaxSize: 1, DesiredSize: 1, LaunchTemplateID: tpl.ID, SubnetIDs: []string{sub}}))
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err := c.AutoScaling.WaitForVMs(short, g.ID)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "0 of 1") || !strings.Contains(err.Error(), "no capacity") {
		t.Errorf("%v", err)
	}
}

func TestPoliciesAndSchedules(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	tpl := must[*datadack.LaunchTemplate](t)(c.LaunchTemplates.Create(ctx, webTemplate(t, c, ctx)))
	g := must[*datadack.AutoScalingGroup](t)(c.AutoScaling.Create(ctx, datadack.AutoScalingGroupCreate{
		Name: "web", MaxSize: 3, LaunchTemplateID: tpl.ID, SubnetIDs: []string{subnetIn(t, c, ctx, v.ID, "10.0.1.0/24")}}))
	p := must[*datadack.ScalingPolicy](t)(c.AutoScaling.CreatePolicy(ctx, g.ID, datadack.ScalingPolicyInput{Name: "cpu", Type: datadack.TargetTracking, Metric: datadack.MetricCPU, TargetValue: 60}))
	if got := must[*datadack.ScalingPolicy](t)(c.AutoScaling.GetPolicy(ctx, g.ID, p.ID)); got.TargetValue != 60 || got.ScaleInCooldownS != 300 {
		t.Errorf("%+v", got)
	}
	at := must[*datadack.Schedule](t)(c.AutoScaling.CreateSchedule(ctx, g.ID, datadack.ScheduleInput{Name: "morning", Cron: "0 9 * * 1-5", Timezone: "Asia/Kolkata", MinSize: size(2)}))
	if got := must[*datadack.Schedule](t)(c.AutoScaling.GetSchedule(ctx, g.ID, at.ID)); *got.MinSize != 2 || got.MaxSize != nil {
		t.Errorf("%+v", got)
	}
	if err := errors.Join(c.AutoScaling.DeletePolicy(ctx, g.ID, p.ID), c.AutoScaling.DeleteSchedule(ctx, g.ID, at.ID)); err != nil {
		t.Error(err)
	}
	if _, err := c.AutoScaling.GetPolicy(ctx, g.ID, p.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
	s.Drop("asg", g.ID)
	if _, err := c.AutoScaling.GetSchedule(ctx, g.ID, at.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
}

func TestLoadBalancer(t *testing.T) {
	s, c, ctx := connect(t)
	v := network(t, c, ctx)
	sub, second := subnetIn(t, c, ctx, v.ID, "10.0.1.0/24"), subnetIn(t, c, ctx, v.ID, "10.0.2.0/24")
	web := must[*datadack.SecurityGroup](t)(c.SecurityGroups.Create(ctx, datadack.SecurityGroupCreate{Name: "web", VPCID: v.ID}))
	lb := must[*datadack.LoadBalancer](t)(c.LoadBalancers.Create(ctx, datadack.LoadBalancerCreate{
		Name: "front", Type: datadack.LoadBalancerApplication, SubnetIDs: []string{sub}, SecurityGroupIDs: []string{web.ID}, BillingCycle: datadack.BillingHourly}))
	lb = must[*datadack.LoadBalancer](t)(c.LoadBalancers.WaitActive(ctx, lb.ID))
	if lb.PublicIP == "" || lb.DNSName == "" || lb.SubnetID != sub {
		t.Errorf("%+v", lb)
	}
	if cycle := must[string](t)(c.BillingCycle(ctx, lb.ID)); cycle != datadack.BillingHourly {
		t.Errorf("billed %q", cycle)
	}
	if err := c.LoadBalancers.AttachSubnet(ctx, lb.ID, second); err != nil {
		t.Error(err)
	}
	if got := must[[]string](t)(c.LoadBalancers.Subnets(ctx, lb.ID)); !slices.Equal(got, []string{sub, second}) {
		t.Errorf("%v", got)
	}
	if err := c.LoadBalancers.DetachSubnet(ctx, lb.ID, sub); !datadack.IsConflict(err) {
		t.Errorf("the first subnet was detached: %v", err)
	}
	if err := errors.Join(c.LoadBalancers.DetachSubnet(ctx, lb.ID, second), c.LoadBalancers.DetachSecurityGroup(ctx, lb.ID, web.ID),
		c.LoadBalancers.AttachSecurityGroup(ctx, lb.ID, web.ID)); err != nil {
		t.Error(err)
	}
	if got := must[[]string](t)(c.LoadBalancers.SecurityGroups(ctx, lb.ID)); !slices.Equal(got, []string{web.ID}) {
		t.Errorf("%v", got)
	}
	s.Inject(datadacktest.Fault{Method: "DELETE", Path: "/api/v1/compute/loadbalancer/" + lb.ID + "/securitygroups", Lose: true})
	if err := errors.Join(c.LoadBalancers.SetSecurityGroups(ctx, lb.ID, nil), c.LoadBalancers.SetSecurityGroups(ctx, lb.ID, []string{web.ID}),
		c.LoadBalancers.SetSubnets(ctx, lb.ID, []string{second, sub}), c.LoadBalancers.SetSubnets(ctx, lb.ID, []string{sub})); err != nil {
		t.Error(err)
	}
	if got := must[[]string](t)(c.LoadBalancers.Subnets(ctx, lb.ID)); !slices.Equal(got, []string{sub}) {
		t.Errorf("%v", got)
	}

	group := func(name string) *datadack.TargetGroup {
		return must[*datadack.TargetGroup](t)(c.TargetGroups.Create(ctx, datadack.TargetGroupCreate{Name: name, VPCID: v.ID, Port: 8080}))
	}
	shop, blog := group("shop"), group("blog")
	if shop.Protocol != datadack.ProtocolHTTP || shop.HealthCheckIntervalS != 30 {
		t.Errorf("%+v", shop)
	}
	up := must[*datadack.TargetGroup](t)(c.TargetGroups.Update(ctx, shop.ID, "", datadack.TargetGroupSettings{Algorithm: datadack.LeastConnections, ProxyProtocol: "v2"}))
	if up.Name != "shop" || up.Algorithm != datadack.LeastConnections || up.ProxyProtocol != "v2" {
		t.Errorf("%+v", up)
	}
	vm := launch(t, c, ctx, func(in *datadack.VMCreate) { in.SubnetID = sub })
	target := must[*datadack.Target](t)(c.TargetGroups.AddTarget(ctx, shop.ID, datadack.TargetInput{VMID: vm.ID}))
	other := must[*datadack.Target](t)(c.TargetGroups.AddTarget(ctx, shop.ID, datadack.TargetInput{IPAddress: "10.0.1.9", Port: 81}))
	if target.Port != 8080 || target.VMID != vm.ID || other.IPAddress != "10.0.1.9" || other.VMID != "" {
		t.Errorf("%+v %+v", target, other)
	}

	l := must[*datadack.Listener](t)(c.LoadBalancers.CreateListener(ctx, lb.ID, datadack.ListenerCreate{Protocol: datadack.ProtocolHTTP, Port: 80, TargetGroupID: shop.ID}))
	r := must[*datadack.ListenerRule](t)(c.LoadBalancers.CreateRule(ctx, lb.ID, l.ID, datadack.ListenerRuleInput{Priority: 10, Hosts: []string{"blog.example.com"}, TargetGroupID: blog.ID}))
	if err := c.TargetGroups.Delete(ctx, blog.ID); !datadack.IsConflict(err) {
		t.Errorf("a target group in use was deleted: %v", err)
	}
	r = must[*datadack.ListenerRule](t)(c.LoadBalancers.UpdateRule(ctx, lb.ID, l.ID, r.ID, datadack.ListenerRuleInput{Priority: 20, Hosts: []string{"*.example.com"}, TargetGroupID: blog.ID}))
	if got := must[*datadack.ListenerRule](t)(c.LoadBalancers.GetRule(ctx, lb.ID, l.ID, r.ID)); got.Priority != 20 || got.Hosts[0] != "*.example.com" {
		t.Errorf("%+v", got)
	}
	if l = must[*datadack.Listener](t)(c.LoadBalancers.UpdateListener(ctx, lb.ID, l.ID, datadack.ListenerUpdate{TargetGroupID: blog.ID})); l.TargetGroupID != blog.ID {
		t.Errorf("%+v", l)
	}
	if err := errors.Join(c.LoadBalancers.Delete(ctx, lb.ID), c.LoadBalancers.WaitGone(ctx, lb.ID)); err != nil {
		t.Error(err)
	}
	if _, err := c.LoadBalancers.GetListener(ctx, lb.ID, l.ID); !datadack.IsNotFound(err) {
		t.Errorf("%v", err)
	}
	if err := errors.Join(c.TargetGroups.RemoveTarget(ctx, shop.ID, target.ID), c.TargetGroups.Delete(ctx, shop.ID), c.TargetGroups.Delete(ctx, blog.ID)); err != nil {
		t.Error(err)
	}
	for _, kind := range []string{"lb", "listener", "lbrule", "tg", "target"} {
		if left := s.All(kind); len(left) > 0 {
			t.Errorf("left behind: %s %v", kind, left)
		}
	}
}
