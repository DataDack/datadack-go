package datadacktest

import (
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// plainError marks a refusal in the words of the routes under /v2.
const plainError = "plain"

var routeKey = regexp.MustCompile(`^(\$default|(ANY|GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) /([A-Za-z0-9._~\-/]|\{[A-Za-z0-9._\-]+\+?\})*)$`)

// stageVariable stands for a text that is only known when a request comes.
var stageVariable = regexp.MustCompile(`\$\{stageVariables\.[A-Za-z0-9_]+\}`)

// child is a collection inside an API: its kind here, the name of its id, what
// a refusal calls it, and what a create and an update may name.
type child struct {
	kind, id, word string
	fields         []string
}

var children = map[string]child{
	"integrations": {"apiintegration", "integrationId", "integration", []string{"integrationType", "description", "integrationUri"}},
	"routes":       {"apiroute", "routeId", "route", []string{"routeKey", "target", "authorizationType", "authorizerId", "authorizationScopes", "apiKeyRequired"}},
	"authorizers":  {"apiauthorizer", "authorizerId", "authorizer", []string{"name", "authorizerType", "identitySource", "jwtConfiguration", "authorizerUri", "enableSimpleResponses"}},
	"deployments":  {"apideployment", "deploymentId", "deployment", []string{"description"}},
	"stages":       {"apistage", "stageName", "stage", []string{"stageName", "description", "deploymentId", "autoDeploy", "stageVariables", "defaultRouteSettings", "routeSettings"}},
}

// gateway answers the routes under /v2, which are in the format of the AWS API
// Gateway.
func (s *Server) gateway(r *http.Request, body []byte) answer {
	a := s.gatewayRoute(r, body)
	if a.status >= 400 {
		a.request = plainError
	}
	return a
}

func (s *Server) gatewayRoute(r *http.Request, body []byte) answer {
	seg := strings.Split(strings.TrimPrefix(r.URL.EscapedPath(), "/v2/"), "/")
	for i := range seg {
		seg[i], _ = url.PathUnescape(seg[i])
	}
	in := Object{}
	if len(body) > 0 {
		if a := s.decode(body, &in); a != nil {
			return *a
		}
	}
	absent := func(what, id string) answer {
		return answer{status: 404, message: "Invalid " + what + " identifier specified " + id}
	}
	noRoute := answer{status: 404, message: "404 page not found"}
	switch seg[0] {
	case "apis":
		fields := []string{"name", "description", "disableExecuteApiEndpoint", "corsConfiguration"}
		if len(seg) == 1 && r.Method == "GET" {
			return s.pages(r, "api", nil)
		}
		if len(seg) == 1 {
			if in["name"] == "" || in["protocolType"] != "HTTP" {
				return bad("name is required")
			}
			id := s.short()
			delete(in, "protocolType")
			o := Object{"id": id, "apiId": id, "protocolType": "HTTP", "apiEndpoint": "https://" + id + ".apis.example.com"}
			s.set(o, in, fields)
			s.put("api", o)
			s.put("apistage", Object{"id": id + "/$default", "api": id, "stageName": "$default", "autoDeploy": true, "defaultRouteSettings": Object{"throttlingRateLimit": 0, "throttlingBurstLimit": 0}})
			return created(o)
		}
		o := s.objects["api"][seg[1]]
		if o == nil {
			return absent("API", seg[1])
		}
		if len(seg) > 2 && children[seg[2]].kind != "" {
			return s.apiChild(r, o, children[seg[2]], seg[3:], in)
		}
		switch {
		case len(seg) == 3 && seg[2] == "cors" && r.Method == "DELETE":
			delete(o, "corsConfiguration")
			return answer{status: 204}
		case len(seg) > 2:
			return noRoute
		case r.Method == "PATCH":
			s.set(o, in, fields)
		case r.Method == "DELETE":
			for _, c := range children {
				maps.DeleteFunc(s.objects[c.kind], func(_ string, v Object) bool { return v["api"] == seg[1] })
			}
			for _, p := range s.objects["apiplan"] {
				p["stages"] = slices.DeleteFunc(p["stages"].([]Object), func(v Object) bool { return v["apiId"] == seg[1] })
			}
			delete(s.objects["api"], seg[1])
			return answer{status: 204}
		}
		return ok(o)

	case "apikeys":
		fields := []string{"name", "description", "enabled"}
		if len(seg) == 1 {
			id := s.short()
			o := Object{"id": id, "apiKeyId": id, "secret": "key-" + id + "-0123456789"}
			s.set(o, in, fields)
			s.put("apikey", o)
			out := maps.Clone(o)
			out["value"] = o["secret"]
			return created(out)
		}
		o := s.objects["apikey"][seg[1]]
		switch {
		case o == nil:
			return absent("API key", seg[1])
		case len(seg) == 3 && seg[2] == "value":
			return ok(Object{"value": o["secret"]})
		case len(seg) > 2:
			return noRoute
		case r.Method == "PATCH":
			s.set(o, in, fields)
		case r.Method == "DELETE":
			for _, p := range s.objects["apiplan"] {
				p["keys"] = slices.DeleteFunc(p["keys"].([]Object), func(v Object) bool { return v["apiKeyId"] == seg[1] })
			}
			delete(s.objects["apikey"], seg[1])
			return answer{status: 204}
		}
		return ok(o)

	case "usageplans":
		fields := []string{"name", "description", "throttle", "quota"}
		if len(seg) == 1 {
			id := s.short()
			o := Object{"id": id, "usagePlanId": id, "keys": []Object{}, "stages": []Object{}}
			s.set(o, in, fields)
			s.put("apiplan", o)
			return created(planBody(o))
		}
		o := s.objects["apiplan"][seg[1]]
		if o == nil {
			return absent("usage plan", seg[1])
		}
		if len(seg) > 2 {
			return s.planChild(r, o, seg[2:], in)
		}
		switch r.Method {
		case "PATCH":
			s.set(o, in, fields)
		case "DELETE":
			delete(s.objects["apiplan"], seg[1])
			return answer{status: 204}
		}
		return ok(planBody(o))
	}
	return noRoute
}

// short makes an id in the form of the gateway's.
func (s *Server) short() string {
	s.n++
	return fmt.Sprintf("a%09d", s.n)
}

func (s *Server) set(o, in Object, fields []string) {
	for k, v := range in {
		if !slices.Contains(fields, k) {
			s.t.Errorf("the API does not take %s", k)
		}
		o[k] = v
	}
}

// pages is one page of what belongs to an API, or of all there is.
func (s *Server) pages(r *http.Request, kind string, api any) answer {
	out := []Object{}
	for _, id := range slices.Sorted(maps.Keys(s.objects[kind])) {
		if api == nil || s.objects[kind][id]["api"] == api {
			out = append(out, s.objects[kind][id])
		}
	}
	return pageOf(r, out)
}

func pageOf(r *http.Request, rows []Object) answer {
	size, _ := strconv.Atoi(r.URL.Query().Get("maxResults"))
	if size == 0 {
		size = 25
	}
	size = min(size, 200)
	n, _ := strconv.Atoi(r.URL.Query().Get("nextToken"))
	n = max(n, 1)
	out := Object{"items": rows[min((n-1)*size, len(rows)):min(n*size, len(rows))]}
	if n*size < len(rows) {
		out["nextToken"] = strconv.Itoa(n + 1)
	}
	return ok(out)
}

// planBody is a plan as the API reports it: a limit of zero is absent.
func planBody(o Object) Object {
	out := maps.Clone(o)
	delete(out, "keys")
	delete(out, "stages")
	if t, _ := o["throttle"].(map[string]any); t == nil || t["rateLimit"] == 0.0 && t["burstLimit"] == 0.0 {
		delete(out, "throttle")
	}
	if q, _ := o["quota"].(map[string]any); q == nil || q["limit"] == 0.0 {
		delete(out, "quota")
	}
	return out
}

func (s *Server) planChild(r *http.Request, plan Object, seg []string, in Object) answer {
	field := map[string]string{"keys": "keys", "apis": "stages"}[seg[0]]
	rows, known := plan[field].([]Object)
	if !known {
		return answer{status: 404, message: "404 page not found"}
	}
	if len(seg) == 2 {
		left := slices.DeleteFunc(slices.Clone(rows), func(v Object) bool { return v["id"] == seg[1] })
		if len(left) == len(rows) {
			return answer{status: 404, message: "Invalid usage plan key identifier specified " + seg[1]}
		}
		plan[field] = left
		return answer{status: 204}
	}
	if r.Method == "GET" {
		return pageOf(r, rows)
	}
	if field == "keys" && s.objects["apikey"][fmt.Sprint(in["apiKeyId"])] == nil {
		return answer{status: 404, message: "Invalid API key identifier specified " + fmt.Sprint(in["apiKeyId"])}
	}
	if field == "stages" && s.objects["apistage"][fmt.Sprintf("%v/%v", in["apiId"], in["stage"])] == nil {
		return answer{status: 404, message: "Invalid stage name specified " + fmt.Sprint(in["stage"])}
	}
	for _, v := range rows {
		if v["apiKeyId"] == in["apiKeyId"] && v["apiId"] == in["apiId"] && v["stage"] == in["stage"] {
			return conflict(strings.TrimSuffix(field, "s") + " is already attached")
		}
	}
	in["id"] = s.short()
	plan[field] = append(rows, in)
	return created(in)
}

func (s *Server) apiChild(r *http.Request, api Object, c child, seg []string, in Object) answer {
	key := func(id string) string {
		if c.kind == "apistage" {
			return fmt.Sprintf("%v/%s", api["id"], id)
		}
		return id
	}
	if len(seg) == 0 && r.Method == "GET" {
		return s.pages(r, c.kind, api["id"])
	}
	o := Object{"api": api["id"]}
	if len(seg) > 0 {
		if o = s.objects[c.kind][key(seg[0])]; o == nil || o["api"] != api["id"] {
			if c.kind == "apistage" {
				return answer{status: 404, message: "Invalid stage name specified " + seg[0]}
			}
			return answer{status: 404, message: "Invalid " + c.word + " identifier specified " + seg[0]}
		}
	}
	switch r.Method {
	case "GET":
		return ok(o)
	case "DELETE":
		if by := s.usedBy(c.kind, o); by != "" {
			return conflict(c.word + " is still referenced by " + by)
		}
		delete(s.objects[c.kind], key(seg[0]))
		return answer{status: 204}
	}
	next := maps.Clone(o)
	s.set(next, in, c.fields)
	if len(seg) > 0 && in["stageName"] != nil {
		s.t.Error("the API does not take stageName in an update")
	}
	if a := s.checkChild(c.kind, next); a != nil {
		return *a
	}
	if len(seg) > 0 {
		maps.Copy(o, next)
		return ok(o)
	}
	id := s.short()
	if c.kind == "apistage" {
		id = fmt.Sprint(next["stageName"])
	}
	next[c.id], next["id"] = id, key(id)
	s.put(c.kind, next)
	return created(next)
}

func (s *Server) usedBy(kind string, o Object) string {
	for _, v := range s.objects["apiroute"] {
		if kind == "apiintegration" && v["target"] == "integrations/"+fmt.Sprint(o["id"]) || kind == "apiauthorizer" && v["authorizerId"] == o["id"] {
			return "a route"
		}
	}
	for _, v := range s.objects["apistage"] {
		if kind == "apideployment" && v["deploymentId"] == o["id"] {
			return "a stage"
		}
	}
	for _, p := range s.objects["apiplan"] {
		for _, v := range p["stages"].([]Object) {
			if kind == "apistage" && v["apiId"] == o["api"] && v["stage"] == o["stageName"] {
				return "a usage plan"
			}
		}
	}
	return ""
}

func (s *Server) checkChild(kind string, o Object) *answer {
	fail := func(a answer) *answer { return &a }
	taken := func(field string) bool {
		for _, v := range s.objects[kind] {
			if v["api"] == o["api"] && v[field] == o[field] && v["id"] != o["id"] {
				return true
			}
		}
		return false
	}
	// names tells whether a reference is empty or something of the same API.
	names := func(kind string, id any) bool {
		v := s.objects[kind][fmt.Sprint(id)]
		return id == nil || id == "" || v != nil && v["api"] == o["api"]
	}
	switch kind {
	case "apiintegration":
		uri := fmt.Sprint(o["integrationUri"])
		u, err := url.Parse(stageVariable.ReplaceAllString(uri, "x"))
		switch o["integrationType"] {
		case "MOCK":
			if uri != "" {
				return fail(bad("a mock integration has no backend uri"))
			}
		case "HTTP_PROXY":
			if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
				return fail(bad("integration uri must be an absolute http(s) url"))
			}
		default:
			if uri == "" {
				return fail(bad("integration uri is required"))
			}
		}
	case "apiroute":
		if !routeKey.MatchString(fmt.Sprint(o["routeKey"])) {
			return fail(bad("invalid route path %q", o["routeKey"]))
		}
		if taken("routeKey") {
			return fail(conflict(fmt.Sprintf("route key %q already exists", o["routeKey"])))
		}
		target, _ := o["target"].(string)
		if !names("apiintegration", strings.TrimPrefix(target, "integrations/")) {
			return fail(answer{status: 404, message: "Invalid integration identifier specified " + target})
		}
		if !names("apiauthorizer", o["authorizerId"]) {
			return fail(answer{status: 404, message: "Invalid authorizer identifier specified"})
		}
		if t := o["authorizationType"]; (t == "JWT" || t == "CUSTOM") && (o["authorizerId"] == nil || o["authorizerId"] == "") {
			return fail(bad("authorizer is required for JWT or CUSTOM authorization"))
		}
	case "apiauthorizer":
		if taken("name") {
			return fail(conflict(fmt.Sprintf("authorizer name %q already exists", o["name"])))
		}
		jwt, _ := o["jwtConfiguration"].(map[string]any)
		if o["authorizerType"] == "JWT" && (jwt == nil || jwt["issuer"] == "") {
			return fail(bad("jwt issuer is required for JWT authorizer"))
		}
		if o["authorizerType"] != "JWT" && o["authorizerUri"] == "" {
			return fail(bad("authorizer uri is required for REQUEST or TOKEN authorizer"))
		}
	case "apistage":
		if taken("stageName") {
			return fail(conflict(fmt.Sprintf("stage name %q already exists", o["stageName"])))
		}
		if !names("apideployment", o["deploymentId"]) {
			return fail(answer{status: 404, message: "Invalid deployment identifier specified"})
		}
	}
	return nil
}
