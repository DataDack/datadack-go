package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// APIs manages the API gateway: HTTP APIs with their integrations, routes,
// authorizers, stages and deployments, and the keys and plans of their callers.
//
// Only what the gateway really does is here. The API also stores WebSocket
// APIs, timeouts, templates and changes to a request, but nothing uses them.
type APIs struct{ c *Client }

// API is an address whose routes call functions and other web servers.
type API struct {
	ID          string `json:"apiId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Endpoint    string `json:"apiEndpoint"`
	// Disabled answers every request with 403.
	Disabled bool     `json:"disableExecuteApiEndpoint"`
	CORS     *APICORS `json:"corsConfiguration"`
}

// APICORS lets the web pages of other origins call an API.
type APICORS struct {
	Origins       []string `json:"allowOrigins,omitempty"`
	Methods       []string `json:"allowMethods,omitempty"`
	Headers       []string `json:"allowHeaders,omitempty"`
	ExposeHeaders []string `json:"exposeHeaders,omitempty"`
	MaxAge        int      `json:"maxAge,omitempty"` // seconds
	Credentials   bool     `json:"allowCredentials,omitempty"`
}

// APIConfig is all that can be set on an API.
type APIConfig struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Disabled    bool     `json:"disableExecuteApiEndpoint"`
	CORS        *APICORS `json:"corsConfiguration,omitempty"`
}

func apiPath(id string, more ...string) string {
	path := "/v2/apis/" + url.PathEscape(id)
	for _, s := range more {
		path += "/" + url.PathEscape(s)
	}
	return path
}

// items reads every page of a listing under /v2.
func items[T any](ctx context.Context, c *Client, path string) (rows []T, err error) {
	for token := ""; ; {
		page, err := bare[struct {
			Items []T    `json:"items"`
			Next  string `json:"nextToken"`
		}](ctx, c, http.MethodGet, path+"?maxResults=200&nextToken="+url.QueryEscape(token), nil, true)
		if err != nil {
			return nil, err
		}
		rows = append(rows, page.Items...)
		if page.Next == "" || page.Next == token {
			return rows, nil
		}
		token = page.Next
	}
}

func (s *APIs) remove(ctx context.Context, path string) error {
	return gone(bare[json.RawMessage](ctx, s.c, http.MethodDelete, path, nil, true))
}

// Get reads an API.
func (s *APIs) Get(ctx context.Context, id string) (*API, error) {
	return bare[*API](ctx, s.c, http.MethodGet, apiPath(id), nil, true)
}

// List reads every API.
func (s *APIs) List(ctx context.Context) ([]API, error) { return items[API](ctx, s.c, "/v2/apis") }

// Create makes an HTTP API. It comes with the stage DefaultStage.
func (s *APIs) Create(ctx context.Context, in APIConfig) (*API, error) {
	body := struct {
		APIConfig
		Protocol string `json:"protocolType"`
	}{in, "HTTP"}
	return bare[*API](ctx, s.c, http.MethodPost, "/v2/apis", body, false)
}

// Update sets the whole configuration; no CORS removes it.
func (s *APIs) Update(ctx context.Context, id string, in APIConfig) (*API, error) {
	v, err := bare[*API](ctx, s.c, http.MethodPatch, apiPath(id), in, true)
	if err != nil || in.CORS != nil || v.CORS == nil {
		return v, err
	}
	// An update without CORS leaves it as it was.
	if _, err := bare[json.RawMessage](ctx, s.c, http.MethodDelete, apiPath(id, "cors"), nil, true); err != nil {
		return v, err
	}
	v.CORS = nil
	return v, nil
}

// Delete removes an API with all that is in it.
func (s *APIs) Delete(ctx context.Context, id string) error { return s.remove(ctx, apiPath(id)) }

// What an integration can be.
const (
	IntegrationFunction = "AWS_PROXY"
	IntegrationHTTP     = "HTTP_PROXY"
	IntegrationMock     = "MOCK"
)

// APIIntegration is what answers the requests of the routes that use it.
type APIIntegration struct {
	ID          string `json:"integrationId,omitempty"`
	Type        string `json:"integrationType"`
	Description string `json:"description"`
	// URI is the function's name, or an http(s) address, of which only the
	// scheme, the host and the port count.
	URI string `json:"integrationUri"`
}

// GetIntegration reads an integration.
func (s *APIs) GetIntegration(ctx context.Context, api, id string) (*APIIntegration, error) {
	return bare[*APIIntegration](ctx, s.c, http.MethodGet, apiPath(api, "integrations", id), nil, true)
}

// CreateIntegration makes an integration.
func (s *APIs) CreateIntegration(ctx context.Context, api string, in APIIntegration) (*APIIntegration, error) {
	in.ID = ""
	return bare[*APIIntegration](ctx, s.c, http.MethodPost, apiPath(api, "integrations"), in, false)
}

// UpdateIntegration sets the whole integration.
func (s *APIs) UpdateIntegration(ctx context.Context, api, id string, in APIIntegration) (*APIIntegration, error) {
	in.ID = ""
	return bare[*APIIntegration](ctx, s.c, http.MethodPatch, apiPath(api, "integrations", id), in, true)
}

// DeleteIntegration removes an integration, which no route may use any more.
func (s *APIs) DeleteIntegration(ctx context.Context, api, id string) error {
	return s.remove(ctx, apiPath(api, "integrations", id))
}

// How a route checks who calls it.
const (
	RouteOpen   = "NONE"
	RouteSigned = "AWS_IAM"
	RouteJWT    = "JWT"
	RouteCustom = "CUSTOM"
)

// APIRoute says which integration answers which requests.
type APIRoute struct {
	ID  string `json:"routeId,omitempty"`
	Key string `json:"routeKey"` // "GET /pets/{id}" or "$default"
	// Target is IntegrationTarget of the integration's id.
	Target         string   `json:"target"`
	Authorization  string   `json:"authorizationType"`
	AuthorizerID   string   `json:"authorizerId"`
	Scopes         []string `json:"authorizationScopes"`
	APIKeyRequired bool     `json:"apiKeyRequired"`
}

const targetPrefix = "integrations/"

// IntegrationTarget is how a route names an integration.
func IntegrationTarget(id string) string { return targetPrefix + id }

// IntegrationID is the integration that the route names, or nothing.
func (r *APIRoute) IntegrationID() string { return strings.TrimPrefix(r.Target, targetPrefix) }

// GetRoute reads a route.
func (s *APIs) GetRoute(ctx context.Context, api, id string) (*APIRoute, error) {
	return bare[*APIRoute](ctx, s.c, http.MethodGet, apiPath(api, "routes", id), nil, true)
}

// CreateRoute makes a route.
func (s *APIs) CreateRoute(ctx context.Context, api string, in APIRoute) (*APIRoute, error) {
	in.ID, in.Scopes = "", append([]string{}, in.Scopes...)
	return bare[*APIRoute](ctx, s.c, http.MethodPost, apiPath(api, "routes"), in, false)
}

// UpdateRoute sets the whole route.
func (s *APIs) UpdateRoute(ctx context.Context, api, id string, in APIRoute) (*APIRoute, error) {
	in.ID, in.Scopes = "", append([]string{}, in.Scopes...)
	return bare[*APIRoute](ctx, s.c, http.MethodPatch, apiPath(api, "routes", id), in, true)
}

// DeleteRoute removes a route.
func (s *APIs) DeleteRoute(ctx context.Context, api, id string) error {
	return s.remove(ctx, apiPath(api, "routes", id))
}

// What an authorizer can be.
const (
	AuthorizerJWT      = "JWT"
	AuthorizerFunction = "REQUEST"
)

// APIAuthorizer decides who may call the routes that name it.
type APIAuthorizer struct {
	ID   string `json:"authorizerId,omitempty"`
	Name string `json:"name"`
	Type string `json:"authorizerType"`
	// Sources are where the caller's proof is, as in
	// "$request.header.Authorization".
	Sources []string `json:"identitySource"`
	// JWT is for AuthorizerJWT.
	JWT *JWTConfig `json:"jwtConfiguration,omitempty"`
	// Function is asked by AuthorizerFunction. It may answer
	// {"isAuthorized": true} or with a policy.
	Function string `json:"authorizerUri"`
	Simple   bool   `json:"enableSimpleResponses"`
}

// JWTConfig says which tokens are good.
type JWTConfig struct {
	Issuer   string   `json:"issuer"`
	Audience []string `json:"audience"`
}

// GetAuthorizer reads an authorizer.
func (s *APIs) GetAuthorizer(ctx context.Context, api, id string) (*APIAuthorizer, error) {
	return bare[*APIAuthorizer](ctx, s.c, http.MethodGet, apiPath(api, "authorizers", id), nil, true)
}

// CreateAuthorizer makes an authorizer.
func (s *APIs) CreateAuthorizer(ctx context.Context, api string, in APIAuthorizer) (*APIAuthorizer, error) {
	in.ID, in.Sources = "", append([]string{}, in.Sources...)
	return bare[*APIAuthorizer](ctx, s.c, http.MethodPost, apiPath(api, "authorizers"), in, false)
}

// UpdateAuthorizer sets the whole authorizer.
func (s *APIs) UpdateAuthorizer(ctx context.Context, api, id string, in APIAuthorizer) (*APIAuthorizer, error) {
	in.ID, in.Sources = "", append([]string{}, in.Sources...)
	return bare[*APIAuthorizer](ctx, s.c, http.MethodPatch, apiPath(api, "authorizers", id), in, true)
}

// DeleteAuthorizer removes an authorizer, which no route may name any more.
func (s *APIs) DeleteAuthorizer(ctx context.Context, api, id string) error {
	return s.remove(ctx, apiPath(api, "authorizers", id))
}

// APIDeployment is an API's routes and integrations as they were at one moment.
type APIDeployment struct {
	ID          string `json:"deploymentId"`
	Description string `json:"description"`
}

// GetDeployment reads a deployment.
func (s *APIs) GetDeployment(ctx context.Context, api, id string) (*APIDeployment, error) {
	return bare[*APIDeployment](ctx, s.c, http.MethodGet, apiPath(api, "deployments", id), nil, true)
}

// CreateDeployment keeps the routes and integrations as they are now.
func (s *APIs) CreateDeployment(ctx context.Context, api, description string) (*APIDeployment, error) {
	return bare[*APIDeployment](ctx, s.c, http.MethodPost, apiPath(api, "deployments"), map[string]string{"description": description}, false)
}

// DeleteDeployment removes a deployment, which no stage may serve any more.
func (s *APIs) DeleteDeployment(ctx context.Context, api, id string) error {
	return s.remove(ctx, apiPath(api, "deployments", id))
}

// DefaultStage is the stage that an API comes with. It answers without a name
// in the path.
const DefaultStage = "$default"

// APIStage is a version of an API that callers reach. Its name is the first
// part of the path.
type APIStage struct {
	Name        string `json:"stageName"`
	Description string `json:"description"`
	// DeploymentID is what it serves. Without one, AutoDeploy serves the routes
	// as they are.
	DeploymentID string            `json:"deploymentId"`
	AutoDeploy   bool              `json:"autoDeploy"`
	Variables    map[string]string `json:"stageVariables"`
	Throttle     APIThrottle       `json:"defaultRouteSettings"`
	// Routes are other limits for some routes, by their key.
	Routes map[string]APIThrottle `json:"routeSettings"`
}

// APIThrottle limits the requests of each route. Zeros are no limit for a
// stage, but no requests at all for one route.
type APIThrottle struct {
	Rate  float64 `json:"throttlingRateLimit"` // a second
	Burst int     `json:"throttlingBurstLimit"`
}

func (in APIStage) body(named bool) any {
	in.Variables = orEmpty(in.Variables)
	if in.Routes == nil {
		in.Routes = map[string]APIThrottle{}
	}
	if named {
		return in
	}
	return struct {
		APIStage
		Name *string `json:"stageName,omitempty"`
	}{APIStage: in}
}

// GetStage reads a stage.
func (s *APIs) GetStage(ctx context.Context, api, name string) (*APIStage, error) {
	return bare[*APIStage](ctx, s.c, http.MethodGet, apiPath(api, "stages", name), nil, true)
}

// CreateStage makes a stage.
func (s *APIs) CreateStage(ctx context.Context, api string, in APIStage) (*APIStage, error) {
	return bare[*APIStage](ctx, s.c, http.MethodPost, apiPath(api, "stages"), in.body(true), false)
}

// UpdateStage sets the whole stage in.Name.
func (s *APIs) UpdateStage(ctx context.Context, api string, in APIStage) (*APIStage, error) {
	return bare[*APIStage](ctx, s.c, http.MethodPatch, apiPath(api, "stages", in.Name), in.body(false), true)
}

// DeleteStage removes a stage, which no usage plan may name any more.
func (s *APIs) DeleteStage(ctx context.Context, api, name string) error {
	return s.remove(ctx, apiPath(api, "stages", name))
}

// APIKey is what a caller sends in the header X-Api-Key. It works for the
// stages of the usage plans that it is in.
type APIKey struct {
	ID          string `json:"apiKeyId"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	// Value is only there right after the key was made.
	Value string `json:"value"`
}

// APIKeyConfig is all that can be set on a key.
type APIKeyConfig struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// GetKey reads a key without its value.
func (s *APIs) GetKey(ctx context.Context, id string) (*APIKey, error) {
	return bare[*APIKey](ctx, s.c, http.MethodGet, "/v2/apikeys/"+url.PathEscape(id), nil, true)
}

// KeyValue reads the value of a key.
func (s *APIs) KeyValue(ctx context.Context, id string) (string, error) {
	v, err := bare[struct{ Value string }](ctx, s.c, http.MethodGet, "/v2/apikeys/"+url.PathEscape(id)+"/value", nil, true)
	return v.Value, err
}

// CreateKey makes a key, whose value the API chooses.
func (s *APIs) CreateKey(ctx context.Context, in APIKeyConfig) (*APIKey, error) {
	return bare[*APIKey](ctx, s.c, http.MethodPost, "/v2/apikeys", in, false)
}

// UpdateKey changes a key. Its value stays.
func (s *APIs) UpdateKey(ctx context.Context, id string, in APIKeyConfig) (*APIKey, error) {
	return bare[*APIKey](ctx, s.c, http.MethodPatch, "/v2/apikeys/"+url.PathEscape(id), in, true)
}

// DeleteKey removes a key, also from its usage plans.
func (s *APIs) DeleteKey(ctx context.Context, id string) error {
	return s.remove(ctx, "/v2/apikeys/"+url.PathEscape(id))
}

// UsagePlan says how much the callers with a key may use the stages in it.
type UsagePlan struct {
	ID          string     `json:"usagePlanId"`
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Throttle    *PlanRate  `json:"throttle"`
	Quota       *PlanQuota `json:"quota"`
	// Keys and Stages are read with GetPlan.
	Keys   []string    `json:"-"`
	Stages []PlanStage `json:"-"`
}

// PlanRate limits the requests of a key a second.
type PlanRate struct {
	Rate  float64 `json:"rateLimit"`
	Burst int     `json:"burstLimit"`
}

// PlanQuota limits the requests of a key in a DAY, a WEEK or a MONTH.
type PlanQuota struct {
	Limit  int    `json:"limit"`
	Period string `json:"period"`
}

// PlanStage is a stage that the keys of a plan work for.
type PlanStage struct {
	API   string `json:"apiId"`
	Stage string `json:"stage"`
}

type planKeyRow struct {
	ID  string `json:"id"`
	Key string `json:"apiKeyId"`
}

type planStageRow struct {
	ID string `json:"id"`
	PlanStage
}

func planPath(id string) string { return "/v2/usageplans/" + url.PathEscape(id) }

// GetPlan reads a usage plan with its keys and stages.
func (s *APIs) GetPlan(ctx context.Context, id string) (*UsagePlan, error) {
	v, err := bare[*UsagePlan](ctx, s.c, http.MethodGet, planPath(id), nil, true)
	if err != nil {
		return nil, err
	}
	keys, err := items[planKeyRow](ctx, s.c, planPath(id)+"/keys")
	if err != nil {
		return nil, err
	}
	for _, k := range keys {
		v.Keys = append(v.Keys, k.Key)
	}
	stages, err := items[planStageRow](ctx, s.c, planPath(id)+"/apis")
	for _, k := range stages {
		v.Stages = append(v.Stages, k.PlanStage)
	}
	return v, err
}

func (p UsagePlan) body() any {
	// Zeros are no limit, and an absent one is unchanged.
	if p.Throttle == nil {
		p.Throttle = &PlanRate{}
	}
	if p.Quota == nil {
		p.Quota = &PlanQuota{Period: "MONTH"}
	}
	return map[string]any{"name": p.Name, "description": p.Description, "throttle": p.Throttle, "quota": p.Quota}
}

// CreatePlan makes a usage plan. It can fail after the plan was made, and then
// returns both.
func (s *APIs) CreatePlan(ctx context.Context, in UsagePlan) (*UsagePlan, error) {
	v, err := bare[*UsagePlan](ctx, s.c, http.MethodPost, "/v2/usageplans", in.body(), false)
	if err != nil {
		return nil, err
	}
	return s.fillPlan(ctx, v, in)
}

// UpdatePlan sets the whole usage plan, with its keys and stages. It can fail
// after a part of it, and then returns what is there now.
func (s *APIs) UpdatePlan(ctx context.Context, id string, in UsagePlan) (*UsagePlan, error) {
	v, err := bare[*UsagePlan](ctx, s.c, http.MethodPatch, planPath(id), in.body(), true)
	if err != nil {
		return nil, err
	}
	return s.fillPlan(ctx, v, in)
}

// fillPlan makes the keys and stages of a plan those of in.
func (s *APIs) fillPlan(ctx context.Context, v *UsagePlan, in UsagePlan) (*UsagePlan, error) {
	path := planPath(v.ID)
	fill := func() error {
		keys, err := items[planKeyRow](ctx, s.c, path+"/keys")
		if err != nil {
			return err
		}
		stages, err := items[planStageRow](ctx, s.c, path+"/apis")
		if err != nil {
			return err
		}
		for _, row := range stages {
			if !slices.Contains(in.Stages, row.PlanStage) {
				if err := s.remove(ctx, path+"/apis/"+url.PathEscape(row.ID)); err != nil {
					return err
				}
			}
		}
		for _, row := range keys {
			if !slices.Contains(in.Keys, row.Key) {
				if err := s.remove(ctx, path+"/keys/"+url.PathEscape(row.ID)); err != nil {
					return err
				}
			}
		}
		// Adding what is there already is a conflict, so a second request does
		// no harm.
		for _, stage := range in.Stages {
			if !slices.ContainsFunc(stages, func(r planStageRow) bool { return r.PlanStage == stage }) {
				if _, err := bare[json.RawMessage](ctx, s.c, http.MethodPost, path+"/apis", stage, true); err != nil && !IsConflict(err) {
					return err
				}
			}
		}
		for _, key := range in.Keys {
			if !slices.ContainsFunc(keys, func(r planKeyRow) bool { return r.Key == key }) {
				if _, err := bare[json.RawMessage](ctx, s.c, http.MethodPost, path+"/keys", map[string]string{"apiKeyId": key}, true); err != nil && !IsConflict(err) {
					return err
				}
			}
		}
		return nil
	}
	failed := fill()
	if now, err := s.GetPlan(ctx, v.ID); err == nil {
		return now, failed
	} else if failed == nil {
		failed = err
	}
	return v, failed
}

// DeletePlan removes a usage plan. Its keys and stages stay.
func (s *APIs) DeletePlan(ctx context.Context, id string) error { return s.remove(ctx, planPath(id)) }
