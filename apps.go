package datadack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// Apps manages web apps that DataDack builds from a GitHub repository, and the
// hostnames that serve them.
type Apps struct{ c *Client }

const (
	appsPath      = "/api/v1/managedapps/projects"
	hostnamesPath = "/api/v1/domains/registry"
)

// App is a web app. DataDack builds and deploys what is pushed to its branch,
// once the pull request that adds the build to the repository is merged.
type App struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	RepoOwner string `json:"repo_owner"`
	RepoName  string `json:"repo_name"`
	Branch    string `json:"branch"`
	Framework string `json:"framework"`
	AppBuild
	// Subdomain is the first part of the address that DataDack gives an app.
	Subdomain string `json:"subdomain"`
	URL       string `json:"url"`
	// Served tells whether anything has been deployed yet.
	Served      bool   `json:"served"`
	DeployState string `json:"deploy_state"`
	SetupState  string `json:"setup_state"`
	SetupURL    string `json:"setup_pr_url"`
	SetupError  string `json:"setup_error"`
}

// AppBuild is how an app is built. What is empty is chosen by the framework.
type AppBuild struct {
	RootDir        string `json:"root_dir"`
	InstallCommand string `json:"install_command"`
	BuildCommand   string `json:"build_command"`
	OutputDir      string `json:"output_dir"`
	NodeVersion    string `json:"node_version"`
}

// AppCreate is what an app is made of. DataDack chooses an empty name and an
// empty branch by the repository.
type AppCreate struct {
	Name           string `json:"name,omitempty"`
	InstallationID int64  `json:"installation_id"`
	RepoOwner      string `json:"repo_owner"`
	RepoName       string `json:"repo_name"`
	Branch         string `json:"branch,omitempty"`
	Framework      string `json:"framework,omitempty"`
	AppBuild
	Env map[string]string `json:"env,omitempty"`
}

// AppUpdate changes an app. An empty name or branch stays as it is; the whole
// build is set, for the next deployment.
type AppUpdate struct {
	Name   string `json:"name,omitempty"`
	Branch string `json:"branch,omitempty"`
	AppBuild
}

// GitHubConnection is a GitHub user or organisation that the account may use
// repositories of. It is made in the console.
type GitHubConnection struct {
	InstallationID int64  `json:"installation_id"`
	Login          string `json:"github_login"`
	Revoked        bool   `json:"revoked"`
}

func appPath(id string) string { return appsPath + "/" + url.PathEscape(id) }

// Connections reads the GitHub connections of the account.
func (s *Apps) Connections(ctx context.Context) ([]GitHubConnection, error) {
	return call[[]GitHubConnection](ctx, s.c, http.MethodGet, "/api/v1/managedapps/github/connections", nil)
}

// Connection finds the usable connection of a GitHub user or organisation, or
// nil.
func (s *Apps) Connection(ctx context.Context, login string) (*GitHubConnection, error) {
	rows, err := s.Connections(ctx)
	for i := range rows {
		if strings.EqualFold(rows[i].Login, login) && !rows[i].Revoked {
			return &rows[i], err
		}
	}
	return nil, err
}

// Get reads an app.
func (s *Apps) Get(ctx context.Context, id string) (*App, error) {
	return call[*App](ctx, s.c, http.MethodGet, appPath(id), nil)
}

// List reads every app.
func (s *Apps) List(ctx context.Context) ([]App, error) {
	return list[App](ctx, s.c, appsPath, url.Values{})
}

// Create makes an app and opens a pull request in its repository, which adds
// the build. When that fails the app is there all the same, with a SetupError.
func (s *Apps) Create(ctx context.Context, in AppCreate) (*App, error) {
	return call[*App](ctx, s.c, http.MethodPost, appsPath, in)
}

// Update changes an app. What is running changes with the next deployment.
func (s *Apps) Update(ctx context.Context, id string, in AppUpdate) (*App, error) {
	return call[*App](ctx, s.c, http.MethodPut, appPath(id), in)
}

// SetSubdomain moves an app to another address at once. The old one stops
// working.
func (s *Apps) SetSubdomain(ctx context.Context, id, subdomain string) (*App, error) {
	return call[*App](ctx, s.c, http.MethodPut, appPath(id)+"/hostname", map[string]string{"label": subdomain})
}

// EnvNames reads the names of an app's environment variables. Nothing gives out
// their values.
func (s *Apps) EnvNames(ctx context.Context, id string) ([]string, error) {
	return call[[]string](ctx, s.c, http.MethodGet, appPath(id)+"/env", nil)
}

// SetEnv sets all environment variables of an app, for the next deployment.
func (s *Apps) SetEnv(ctx context.Context, id string, env map[string]string) error {
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPut, appPath(id)+"/env", map[string]any{"env": orEmpty(env)})
	return err
}

// Delete removes an app and what runs of it. The repository stays as it is.
func (s *Apps) Delete(ctx context.Context, id string) error { return s.c.remove(ctx, appPath(id)) }

// AppHostname is a name of a customer's own domain that serves an app.
type AppHostname struct {
	Hostname string `json:"hostname"`
	AppID    string `json:"resource_id"`
	// Status is StatusActive once the DNS records were found.
	Status       string `json:"status"`
	Managed      bool   `json:"managed"`
	Verification struct {
		LastError string `json:"last_error"`
	} `json:"verification"`
	// DNS is what the domain's DNS must contain.
	DNS struct {
		TXTName  string `json:"txt_name"`
		TXTValue string `json:"txt_value"`
		Target   string `json:"cname_target"`
		// Proven says that the TXT record is not needed, because the account
		// has proved that it owns the domain above.
		Proven bool `json:"ownership_proven"`
	} `json:"dns_instructions"`
}

const statusReleased = "released"

func hostnamePath(name string) string { return hostnamesPath + "/" + url.PathEscape(name) }

// GetHostname reads a hostname.
func (s *Apps) GetHostname(ctx context.Context, name string) (*AppHostname, error) {
	v, err := call[*AppHostname](ctx, s.c, http.MethodGet, hostnamePath(name), nil)
	if err == nil && v.Status == statusReleased {
		// It stays readable for a while after it was given up.
		return nil, &Error{Status: http.StatusNotFound, Message: "hostname not found", Method: http.MethodGet, Path: hostnamePath(name)}
	}
	return v, err
}

// AddHostname lets a hostname serve an app, which must have been deployed once.
func (s *Apps) AddHostname(ctx context.Context, app, name string) (*AppHostname, error) {
	return call[*AppHostname](ctx, s.c, http.MethodPost, hostnamesPath, map[string]string{
		"hostname": name, "resource_type": "mgd_app_project", "resource_id": app, "kind": "external"})
}

// WaitHostname looks for the DNS records of a hostname until they are there.
func (s *Apps) WaitHostname(ctx context.Context, name string) (*AppHostname, error) {
	last := &AppHostname{Status: StatusPending}
	for {
		v, err := call[*AppHostname](ctx, s.c, http.MethodPost, hostnamePath(name)+"/verify", nil)
		var e *Error
		switch {
		case err == nil && v.Status == StatusActive:
			return v, nil
		case err == nil:
			last = v
		case !errors.As(err, &e) || e.Status != http.StatusTooManyRequests:
			if ctx.Err() == nil {
				return nil, err
			}
		}
		if s.c.sleep(ctx, 4*s.c.cfg.PollInterval) != nil {
			return last, &StateError{Resource: "hostname", ID: name, Status: last.Status, Reason: last.Verification.LastError}
		}
	}
}

// RemoveHostname gives a hostname up.
func (s *Apps) RemoveHostname(ctx context.Context, name string) error {
	return s.c.remove(ctx, hostnamePath(name))
}

const certificatesPath = "/api/v1/domains/certificates"

// Certificate is a TLS certificate that the owner of a domain uploaded, or that
// DataDack got for a hostname.
type Certificate struct {
	ID          string   `json:"id"`
	Subject     string   `json:"subject"`
	Names       []string `json:"sans"`
	Source      string   `json:"source"` // "imported" when it was uploaded
	Status      string   `json:"status"`
	Issuer      string   `json:"issuer_cn"`
	Fingerprint string   `json:"fingerprint_sha256"`
	Expires     string   `json:"not_after"`
}

// CertificateFiles is a certificate with its chain and key, all in PEM.
type CertificateFiles struct {
	Certificate string `json:"certificate"`
	Chain       string `json:"chain"`
	PrivateKey  string `json:"private_key"`
}

// GetCertificate reads a certificate.
func (s *Domains) GetCertificate(ctx context.Context, id string) (*Certificate, error) {
	return call[*Certificate](ctx, s.c, http.MethodGet, certificatesPath+"/"+url.PathEscape(id), nil)
}

// Certificates reads every certificate that the account can use.
func (s *Domains) Certificates(ctx context.Context) ([]Certificate, error) {
	return list[Certificate](ctx, s.c, certificatesPath, url.Values{})
}

// ImportCertificate uploads a certificate, which must be for a hostname that
// the account has. The same one again is no second certificate.
func (s *Domains) ImportCertificate(ctx context.Context, in CertificateFiles) (*Certificate, error) {
	v, err := call[struct {
		Certificate *Certificate `json:"certificate"`
	}](ctx, s.c, http.MethodPost, certificatesPath, in)
	return v.Certificate, err
}

// DeleteCertificate removes an uploaded certificate. DataDack then gets one of
// its own for the hostnames.
func (s *Domains) DeleteCertificate(ctx context.Context, id string) error {
	return s.c.remove(ctx, certificatesPath+"/"+url.PathEscape(id))
}
