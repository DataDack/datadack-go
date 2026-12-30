package datadacktest

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
)

// GitHubLogin is the GitHub organisation that the account is connected to. All
// repositories in it exist, except those whose name is "missing".
const GitHubLogin = "shop-dev"

const gitHubInstallation = 4711

type appBuild struct {
	RootDir        *string `json:"root_dir"`
	InstallCommand *string `json:"install_command"`
	BuildCommand   *string `json:"build_command"`
	OutputDir      *string `json:"output_dir"`
	NodeVersion    *string `json:"node_version"`
}

func (b appBuild) set(o Object) *answer {
	if v := b.NodeVersion; v != nil && !slices.Contains([]string{"", "20", "22", "24"}, *v) {
		a := bad("node_version must be one of: 20, 22, 24")
		return &a
	}
	for field, v := range map[string]*string{"root_dir": b.RootDir, "install_command": b.InstallCommand, "build_command": b.BuildCommand, "output_dir": b.OutputDir, "node_version": b.NodeVersion} {
		if v != nil {
			o[field] = strings.TrimSpace(*v)
		}
	}
	return nil
}

// apps is web apps, their hostnames and certificates. An app counts as deployed
// as soon as it is made; Change "served" to false to have it wait. The DNS of a
// hostname is right after as many looks as Looks says.
func (s *Server) apps(r *http.Request, seg []string, is func(method, pattern string) bool, body []byte) *answer {
	do := func(a answer) *answer { return &a }
	const all, names, certs = "managedapps/projects", "domains/registry", "domains/certificates"
	path := strings.Join(seg, "/")
	switch {
	case is("GET", "managedapps/github/connections"):
		return do(ok([]Object{{"installation_id": gitHubInstallation, "github_login": GitHubLogin, "revoked": false}, {"installation_id": 1, "github_login": "left", "revoked": true}}))
	case is("GET", all):
		return do(s.list(r, "app"))
	case is("POST", all):
		var in struct {
			Name           string `json:"name"`
			InstallationID int64  `json:"installation_id"`
			RepoOwner      string `json:"repo_owner"`
			RepoName       string `json:"repo_name"`
			Branch         string `json:"branch"`
			Framework      string `json:"framework"`
			appBuild
			Env map[string]string `json:"env"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		if in.InstallationID != gitHubInstallation {
			return do(bad("github connection not found"))
		}
		if in.RepoName == "missing" {
			return do(bad("the repository is not accessible"))
		}
		if in.Name == "" {
			in.Name = in.RepoName
		}
		if in.Branch == "" {
			in.Branch = "main"
		}
		o := Object{"name": in.Name, "repo_owner": in.RepoOwner, "repo_name": in.RepoName, "branch": in.Branch, "framework": strings.ToLower(in.Framework), "env": in.Env,
			"served": true, "deploy_state": "awaiting_setup", "setup_state": "pr_open", "setup_pr_url": "https://github.com/" + in.RepoOwner + "/" + in.RepoName + "/pull/1"}
		if a := in.set(o); a != nil {
			return a
		}
		id := s.put("app", o)
		s.appAddress(o, in.Name+"-"+id[len(id)-4:])
		return do(created(maps.Clone(o)))

	case strings.HasPrefix(path, all+"/"):
		o := s.objects["app"][seg[2]]
		if o == nil {
			return do(missing("project"))
		}
		switch {
		case is("GET", all+"/*"):
			return do(ok(maps.Clone(o)))
		case is("PUT", all+"/*"):
			var in struct {
				Name   string `json:"name"`
				Branch string `json:"branch"`
				appBuild
			}
			if a := s.decode(body, &in); a != nil {
				return a
			}
			if a := in.set(o); a != nil {
				return a
			}
			if in.Name != "" {
				o["name"] = in.Name
			}
			if in.Branch != "" {
				o["branch"] = in.Branch
			}
			return do(ok(maps.Clone(o)))
		case is("DELETE", all+"/*"):
			for _, h := range s.rows("apphostname", "resource_id", seg[2]) {
				delete(s.objects["apphostname"], h["id"].(string))
			}
			delete(s.objects["app"], seg[2])
			return do(ok(nil))
		case is("PUT", all+"/*/hostname"):
			var in struct {
				Label string `json:"label"`
			}
			if a := s.decode(body, &in); a != nil {
				return a
			}
			for _, other := range s.rows("app", "subdomain", in.Label) {
				if other["id"] != o["id"] {
					return do(conflict("this address is taken"))
				}
			}
			s.appAddress(o, in.Label)
			return do(ok(maps.Clone(o)))
		case is("GET", all+"/*/env"):
			env, _ := o["env"].(map[string]string)
			return do(ok(append([]string{}, slices.Sorted(maps.Keys(env))...)))
		case is("PUT", all+"/*/env"):
			var in struct {
				Env map[string]string `json:"env"`
			}
			if a := s.decode(body, &in); a != nil {
				return a
			}
			o["env"] = in.Env
			return do(ok(nil))
		}

	case is("POST", names):
		var in struct {
			Hostname     string `json:"hostname"`
			ResourceType string `json:"resource_type"`
			ResourceID   string `json:"resource_id"`
			Kind         string `json:"kind"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		app := s.objects["app"][in.ResourceID]
		if app == nil || app["served"] != true {
			return do(answer{status: 422, message: "deploy the app once before adding a domain"})
		}
		if len(s.objects["apphostname"]) > 0 && s.objects["apphostname"][in.Hostname] != nil {
			return do(conflict("hostname is already taken: " + in.Hostname))
		}
		o := Object{"id": in.Hostname, "hostname": in.Hostname, "resource_id": in.ResourceID, "status": "pending", "managed": false, "left": s.looks, "verification": Object{"verified": false},
			"dns_instructions": Object{"txt_name": "_dd-challenge." + in.Hostname, "txt_value": "dd-verify=0123", "cname_target": "cname.example.test", "ownership_proven": false}}
		s.put("apphostname", o)
		return do(created(maps.Clone(o)))
	case strings.HasPrefix(path, names+"/"):
		o := s.objects["apphostname"][seg[2]]
		if o == nil {
			return do(answer{status: 404, message: "no such domain"})
		}
		switch {
		case is("GET", names+"/*"):
			return do(ok(maps.Clone(o)))
		case is("POST", names+"/*/verify"):
			if left := o["left"].(int); left > 0 {
				o["left"], o["verification"] = left-1, Object{"verified": false, "last_error": "no CNAME record was found"}
			} else {
				o["status"], o["verification"] = "active", Object{"verified": true}
			}
			return do(ok(maps.Clone(o)))
		case is("DELETE", names+"/*"):
			delete(s.objects["apphostname"], seg[2])
			return do(ok(nil))
		}

	case is("GET", certs):
		return do(s.list(r, "certificate"))
	case is("POST", certs):
		var in struct {
			Certificate string `json:"certificate"`
			Chain       string `json:"chain"`
			PrivateKey  string `json:"private_key"`
		}
		if a := s.decode(body, &in); a != nil {
			return a
		}
		pair, err := tls.X509KeyPair([]byte(in.Certificate+"\n"+in.Chain), []byte(in.PrivateKey))
		if err != nil {
			return do(bad("the private key does not belong to this certificate"))
		}
		leaf, err := x509.ParseCertificate(pair.Certificate[0])
		if err != nil {
			return do(bad("no certificate found"))
		}
		covered := slices.ContainsFunc(slices.Collect(maps.Keys(s.objects["apphostname"])), func(name string) bool { return leaf.VerifyHostname(name) == nil })
		if !covered {
			return do(bad("this account has not registered every name on the certificate"))
		}
		print := fmt.Sprintf("%x", sha256.Sum256(leaf.Raw))
		rows := s.rows("certificate", "fingerprint_sha256", print)
		if len(rows) == 0 {
			o := Object{"subject": leaf.DNSNames[0], "sans": leaf.DNSNames, "source": "imported", "status": "issued", "issuer_cn": leaf.Issuer.CommonName, "fingerprint_sha256": print, "not_after": leaf.NotAfter.UTC().Format("2006-01-02T15:04:05Z")}
			s.put("certificate", o)
			rows = []Object{o}
		}
		return do(created(Object{"certificate": rows[0], "hostnames": []string{}, "warnings": nil}))
	case is("GET", certs+"/*"), is("DELETE", certs+"/*"):
		o := s.objects["certificate"][seg[2]]
		switch {
		case o == nil:
			return do(missing("certificate"))
		case r.Method == "GET":
			return do(ok(maps.Clone(o)))
		case o["source"] != "imported":
			return do(conflict("DataDack manages this certificate, so it cannot be removed."))
		}
		delete(s.objects["certificate"], seg[2])
		return do(ok(nil))
	}
	return nil
}

func (s *Server) appAddress(o Object, label string) {
	o["subdomain"], o["url"] = label, "https://"+label+".apps.example.com"
}
