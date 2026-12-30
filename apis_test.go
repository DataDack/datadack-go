package datadack_test

import (
	"fmt"
	"reflect"
	"testing"

	datadack "github.com/DataDack/datadack-go"
	"github.com/DataDack/datadack-go/datadacktest"
)

func TestAPIs(t *testing.T) {
	s, c, ctx := connect(t)
	cfg := datadack.APIConfig{Name: "shop", Description: "The shop", CORS: &datadack.APICORS{Origins: []string{"https://shop.example.com"}, MaxAge: 60}}
	api := must[*datadack.API](t)(c.APIs.Create(ctx, cfg))
	if api.Endpoint == "" || api.CORS == nil || api.CORS.MaxAge != 60 {
		t.Errorf("got %+v", api)
	}
	cfg.CORS, cfg.Disabled, cfg.Description = nil, true, ""
	must[*datadack.API](t)(c.APIs.Update(ctx, api.ID, cfg))
	if v := must[*datadack.API](t)(c.APIs.Get(ctx, api.ID)); v.CORS != nil || !v.Disabled || v.Description != "" {
		t.Errorf("got %+v", v)
	}

	in := datadack.APIIntegration{Type: datadack.IntegrationFunction, URI: "hello"}
	integration := must[*datadack.APIIntegration](t)(c.APIs.CreateIntegration(ctx, api.ID, in))
	in.Type, in.URI = datadack.IntegrationHTTP, "https://${stageVariables.host}"
	if v := must[*datadack.APIIntegration](t)(c.APIs.UpdateIntegration(ctx, api.ID, integration.ID, in)); v.URI != in.URI {
		t.Errorf("got %+v", v)
	}
	auth := must[*datadack.APIAuthorizer](t)(c.APIs.CreateAuthorizer(ctx, api.ID, datadack.APIAuthorizer{Name: "login", Type: datadack.AuthorizerJWT, JWT: &datadack.JWTConfig{Issuer: "https://login.example.com", Audience: []string{"shop"}}}))
	auth.Name = "sign-in"
	if v := must[*datadack.APIAuthorizer](t)(c.APIs.UpdateAuthorizer(ctx, api.ID, auth.ID, *auth)); v.Name != "sign-in" || v.JWT.Audience[0] != "shop" {
		t.Errorf("got %+v", v)
	}
	route := must[*datadack.APIRoute](t)(c.APIs.CreateRoute(ctx, api.ID, datadack.APIRoute{Key: "GET /pets/{id}", Target: datadack.IntegrationTarget(integration.ID), Authorization: datadack.RouteJWT, AuthorizerID: auth.ID, Scopes: []string{"read"}}))
	if route.IntegrationID() != integration.ID {
		t.Errorf("got %+v", route)
	}
	if err := c.APIs.DeleteIntegration(ctx, api.ID, integration.ID); !datadack.IsConflict(err) {
		t.Errorf("got %v", err)
	}
	if v := must[*datadack.APIRoute](t)(c.APIs.UpdateRoute(ctx, api.ID, route.ID, datadack.APIRoute{Key: "$default", Target: route.Target, Authorization: datadack.RouteOpen, APIKeyRequired: true})); v.AuthorizerID != "" || len(v.Scopes) != 0 || !v.APIKeyRequired {
		t.Errorf("got %+v", v)
	}

	deployment := must[*datadack.APIDeployment](t)(c.APIs.CreateDeployment(ctx, api.ID, "first"))
	stage := datadack.APIStage{Name: "v1", DeploymentID: deployment.ID, Variables: map[string]string{"host": "a"}, Throttle: datadack.APIThrottle{Rate: 5, Burst: 10}, Routes: map[string]datadack.APIThrottle{"$default": {Rate: 1, Burst: 1}}}
	must[*datadack.APIStage](t)(c.APIs.CreateStage(ctx, api.ID, stage))
	if v := must[*datadack.APIStage](t)(c.APIs.GetStage(ctx, api.ID, "v1")); v.AutoDeploy || !reflect.DeepEqual(*v, stage) {
		t.Errorf("got %+v", v)
	}
	if v := must[*datadack.APIStage](t)(c.APIs.UpdateStage(ctx, api.ID, datadack.APIStage{Name: "v1", AutoDeploy: true})); v.DeploymentID != "" || v.Throttle.Rate != 0 || len(v.Variables)+len(v.Routes) != 0 {
		t.Errorf("got %+v", v)
	}

	key := must[*datadack.APIKey](t)(c.APIs.CreateKey(ctx, datadack.APIKeyConfig{Name: "partner", Enabled: true}))
	if value := must[string](t)(c.APIs.KeyValue(ctx, key.ID)); value != key.Value || value == "" {
		t.Errorf("got %q, not %q", value, key.Value)
	}
	if v := must[*datadack.APIKey](t)(c.APIs.UpdateKey(ctx, key.ID, datadack.APIKeyConfig{Name: "partner"})); v.Enabled {
		t.Errorf("got %+v", v)
	}
	plan := datadack.UsagePlan{Name: "free", Throttle: &datadack.PlanRate{Rate: 1, Burst: 2}, Quota: &datadack.PlanQuota{Limit: 100, Period: "DAY"}, Keys: []string{key.ID}, Stages: []datadack.PlanStage{{API: api.ID, Stage: "v1"}, {API: api.ID, Stage: datadack.DefaultStage}}}
	p := must[*datadack.UsagePlan](t)(c.APIs.CreatePlan(ctx, plan))
	if len(p.Keys) != 1 || len(p.Stages) != 2 || p.Quota.Limit != 100 {
		t.Errorf("got %+v", p)
	}
	plan.Keys, plan.Stages, plan.Quota, plan.Throttle = nil, plan.Stages[1:], nil, nil
	if v := must[*datadack.UsagePlan](t)(c.APIs.UpdatePlan(ctx, p.ID, plan)); len(v.Keys) != 0 || len(v.Stages) != 1 || v.Quota != nil || v.Throttle != nil {
		t.Errorf("got %+v", v)
	}
	// It failed half way: the plan is there and must not be lost.
	plan.Keys = []string{"nobody"}
	if v, err := c.APIs.CreatePlan(ctx, plan); err == nil || v == nil || len(v.Stages) != 1 {
		t.Errorf("got %+v, %v", v, err)
	}

	for range 2 { // what is gone already is no error
		for _, err := range []error{c.APIs.DeletePlan(ctx, p.ID), c.APIs.DeleteKey(ctx, key.ID), c.APIs.DeleteRoute(ctx, api.ID, route.ID), c.APIs.DeleteIntegration(ctx, api.ID, integration.ID),
			c.APIs.DeleteAuthorizer(ctx, api.ID, auth.ID), c.APIs.DeleteStage(ctx, api.ID, "v1"), c.APIs.DeleteDeployment(ctx, api.ID, deployment.ID)} {
			if err != nil {
				t.Error(err)
			}
		}
	}
	if err := c.APIs.Delete(ctx, api.ID); err != nil {
		t.Error(err)
	}
	if _, err := c.APIs.GetStage(ctx, api.ID, "v1"); !datadack.IsNotFound(err) {
		t.Errorf("got %v", err)
	}

	for i := range 205 {
		must[*datadack.API](t)(c.APIs.Create(ctx, datadack.APIConfig{Name: fmt.Sprint(i)}))
	}
	if rows := must[[]datadack.API](t)(c.APIs.List(ctx)); len(rows) != 205 {
		t.Errorf("listed %d", len(rows))
	}
	s.Inject(datadacktest.Fault{Method: "POST", Path: "/v2/apis", Lose: true, Times: 1})
	if _, err := c.APIs.Create(ctx, cfg); !datadack.IsUnsure(err) || len(s.All("api")) != 206 {
		t.Errorf("got %v with %d APIs", err, len(s.All("api")))
	}
}
