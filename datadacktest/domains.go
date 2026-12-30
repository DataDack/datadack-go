package datadacktest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

// domains is the ownership of domains. The DNS record that proves it is found
// after as many looks as Looks says, or never after FailProvisioning.
func (s *Server) domains(_ *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all = "domains/registrar"
	switch {
	case len(seg) < 2 || seg[0] != "domains" || seg[1] != "registrar":
		return nil
	case is("GET", all): // not in pages
		rows := []Object{}
		for _, o := range s.objects["domain"] {
			rows = append(rows, public(o))
		}
		slices.SortFunc(rows, func(a, b Object) int { return strings.Compare(a["domain"].(string), b["domain"].(string)) })
		return do(ok(rows))
	case is("POST", all):
		var in struct {
			Domain string `json:"domain"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if !strings.Contains(in.Domain, ".") {
			return do(bad("%q is not a fully qualified domain name", in.Domain))
		}
		if rows := s.rows("domain", "domain", in.Domain); len(rows) > 0 {
			return do(created(public(rows[0])))
		}
		token := fmt.Sprintf("%032d", s.n)
		id := s.put("domain", Object{"domain": in.Domain, "status": "pending", "last_error": "", "left": s.looks, "fails": s.fails, "hostnames": []Object{},
			"verification": Object{"type": "TXT", "name": "_dd-challenge." + in.Domain, "value": "dd-verify=" + token},
			"routing":      Object{"cname_target": "cname.example.test", "a_value": "203.0.113.10"}})
		return do(created(public(s.objects["domain"][id])))
	}
	rows := s.rows("domain", "domain", seg[2])
	if len(rows) == 0 {
		return do(answer{status: 404, message: "no such registered domain"})
	}
	o := rows[0]
	switch {
	case is("GET", all+"/*"):
		return do(ok(public(o)))
	case is("POST", all+"/*/verify"):
		why, _ := o["fails"].(string)
		switch left, _ := o["left"].(int); {
		case o["status"] == "verified":
		case why != "":
			o["last_error"] = why
		case left > 0:
			o["left"], o["last_error"] = left-1, "no TXT record was found"
		default:
			o["status"], o["last_error"] = "verified", ""
		}
		return do(ok(public(o)))
	case is("DELETE", all+"/*"):
		if used := o["hostnames"].([]Object); len(used) > 0 {
			return do(conflict(fmt.Sprintf("%s is still serving %d hostname(s); remove those first", seg[2], len(used))))
		}
		delete(s.objects["domain"], o["id"].(string))
		return do(ok(nil))
	}
	return nil
}
