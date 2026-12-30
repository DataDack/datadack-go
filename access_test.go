package datadack_test

import (
	"slices"
	"testing"
	"time"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

const document = `{"Version": "2012-10-17", "Statement": [{"Effect": "Allow", "Action": "vm:instances:list", "Resource": "*"}]}`

func TestIAM(t *testing.T) {
	s, c, ctx := connect(t)
	const user = datadacktest.UserID
	if rows := must[[]datadack.User](t)(c.IAM.Users(ctx)); len(rows) != 1 || rows[0].Email != datadacktest.UserEmail || !rows[0].Active {
		t.Errorf("got %+v", rows)
	}
	policy := must[*datadack.Policy](t)(c.IAM.CreatePolicy(ctx, datadack.PolicyCreate{Name: "look", Description: "Reads", Document: document}))
	empty := ""
	if v := must[*datadack.Policy](t)(c.IAM.UpdatePolicy(ctx, policy.ID, datadack.PolicyUpdate{Description: &empty})); v.Description != "" || v.Name != "look" {
		t.Errorf("got %+v", v)
	}
	role := must[*datadack.Role](t)(c.IAM.CreateRole(ctx, datadack.NamedCreate{Name: "ops"}))
	group := must[*datadack.UserGroup](t)(c.IAM.CreateGroup(ctx, datadack.NamedCreate{Name: "team"}))

	for kind, id := range map[string]string{datadack.PrincipalUser: user, datadack.PrincipalRole: role.ID, datadack.PrincipalGroup: group.ID} {
		// The answer is lost, but the policy is there.
		s.Inject(datadacktest.Fault{Method: "POST", Path: "/api/v1/auth/iam/policies/attach", Lose: true, Times: 1})
		if err := c.IAM.AttachPolicy(ctx, kind, id, policy.ID); err != nil {
			t.Fatal(err)
		}
		if err := c.IAM.AttachPolicy(ctx, kind, id, policy.ID); !datadack.IsConflict(err) {
			t.Errorf("got %v", err)
		}
		if rows := must[[]string](t)(c.IAM.AttachedPolicies(ctx, kind, id)); !slices.Equal(rows, []string{policy.ID}) {
			t.Errorf("got %v", rows)
		}
		if err := c.IAM.DeletePolicy(ctx, policy.ID); !datadack.IsConflict(err) {
			t.Errorf("got %v", err)
		}
		for range 2 { // the second finds nothing, which is fine
			if err := c.IAM.DetachPolicy(ctx, kind, id, policy.ID); err != nil {
				t.Error(err)
			}
		}
	}
	for _, err := range []error{c.IAM.AssignRole(ctx, user, role.ID), c.IAM.AddToGroup(ctx, group.ID, user)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	if a, b := must[[]string](t)(c.IAM.UserRoles(ctx, user)), must[[]string](t)(c.IAM.GroupUsers(ctx, group.ID)); !slices.Equal(a, []string{role.ID}) || !slices.Equal(b, []string{user}) {
		t.Errorf("got %v and %v", a, b)
	}
	for range 2 {
		for _, err := range []error{c.IAM.RevokeRole(ctx, user, role.ID), c.IAM.RemoveFromGroup(ctx, group.ID, user)} {
			if err != nil {
				t.Error(err)
			}
		}
	}
	for _, err := range []error{c.IAM.DeletePolicy(ctx, policy.ID), c.IAM.DeleteRole(ctx, role.ID), c.IAM.DeleteGroup(ctx, group.ID)} {
		if err != nil {
			t.Error(err)
		}
	}
	if _, err := c.IAM.GetPolicy(ctx, policy.ID); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}
}

func TestUserAccessKeys(t *testing.T) {
	s, c, ctx := connect(t)
	const user = datadacktest.UserID
	until := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	key, secret, err := c.IAM.CreateAccessKey(ctx, user, datadack.UserAccessKeyCreate{Name: "ci", Scopes: []string{"vm:*"}, Expires: until})
	if err != nil || secret == "" || !key.Expires.Equal(until) || !key.Active {
		t.Fatalf("got %+v, %v", key, err)
	}
	off := false
	must[*datadack.UserAccessKey](t)(c.IAM.UpdateAccessKey(ctx, user, key.ID, datadack.UserAccessKeyUpdate{Active: &off}))
	v := must[*datadack.UserAccessKey](t)(c.IAM.GetAccessKey(ctx, user, key.ID))
	if v == nil || v.Active || v.KeyID != key.KeyID || !v.Expires.Equal(until) || !slices.Equal(v.Scopes, []string{"vm:*"}) {
		t.Errorf("got %+v", v)
	}
	if err := c.IAM.DeleteAccessKey(ctx, user, key.ID); err != nil {
		t.Error(err)
	}
	if v := must[*datadack.UserAccessKey](t)(c.IAM.GetAccessKey(ctx, user, key.ID)); v != nil {
		t.Errorf("got %+v", v)
	}
	// Asking again could make a second key that nobody knows of.
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/api/v1/auth/keys/users", Lose: true, Times: 1})
	if _, _, err := c.IAM.CreateAccessKey(ctx, user, datadack.UserAccessKeyCreate{Name: "lost"}); !datadack.IsUnsure(err) {
		t.Errorf("got %v", err)
	}
	if n := len(s.All("accesskey")); n != 1 {
		t.Errorf("%d keys, want 1", n)
	}
}

func TestAlerts(t *testing.T) {
	s, c, ctx := connect(t)
	hook := datadack.ChannelTarget{Webhook: &datadack.WebhookTarget{URL: "https://example.com/alerts", Secret: "x"}}
	ch := must[*datadack.Channel](t)(c.Alerts.CreateChannel(ctx, datadack.ChannelCreate{Name: "ops", Target: hook}))
	if ch.Type != datadack.ChannelWebhook || ch.LastDelivery != "sent" || !ch.Enabled || ch.MinSeverity != "warning" {
		t.Errorf("got %+v", ch)
	}
	off := false
	if v := must[*datadack.Channel](t)(c.Alerts.UpdateChannel(ctx, ch.ID, datadack.ChannelUpdate{Enabled: &off, ChannelTarget: hook})); v.Enabled || v.Name != "ops" {
		t.Errorf("got %+v", v)
	}
	in := datadack.AlarmInput{Name: "cpu", Namespace: "vm", Metric: "cpu", Dimensions: map[string]string{"instance_id": "x"}, Statistic: "avg", PeriodSeconds: 60,
		EvaluationPeriods: 3, DatapointsToAlarm: 2, Comparison: "gt", Threshold: 80, MissingData: "missing", Severity: "critical", Channels: []datadack.AlarmChannel{{ID: ch.ID, On: []string{datadack.AlarmFiring}}}}
	al := must[*datadack.Alarm](t)(c.Alerts.CreateAlarm(ctx, in))
	if !al.Enabled || al.State != datadack.AlarmNoData || al.Threshold != 80 || len(al.Channels) != 1 || al.Dimensions["instance_id"] != "x" {
		t.Errorf("got %+v", al)
	}
	if err := c.Alerts.EnableAlarm(ctx, al.ID, false); err != nil {
		t.Error(err)
	}
	in.Threshold = 90
	if v := must[*datadack.Alarm](t)(c.Alerts.UpdateAlarm(ctx, al.ID, in)); v.Enabled || v.Threshold != 90 {
		t.Errorf("got %+v", v)
	}
	for _, err := range []error{c.Alerts.DeleteChannel(ctx, ch.ID), c.Alerts.DeleteAlarm(ctx, al.ID), c.Alerts.DeleteAlarm(ctx, al.ID)} {
		if err != nil {
			t.Error(err)
		}
	}
	if v := must[*datadack.Channel](t)(c.Alerts.GetChannel(ctx, ch.ID)); v != nil {
		t.Errorf("got %+v", v)
	}
	s.FailProvisioning("404 from the webhook")
	if v := must[*datadack.Channel](t)(c.Alerts.CreateChannel(ctx, datadack.ChannelCreate{Name: "wrong", Target: hook})); v.LastDelivery != "failed: 404 from the webhook" {
		t.Errorf("got %+v", v)
	}
}
