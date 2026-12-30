package datadack

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"time"
)

// Functions manages serverless functions, their addresses and their schedules.
//
// Its routes are outside /api/v1 and answer without an envelope. They do not
// recognise a repeated request.
type Functions struct{ c *Client }

// Function is a piece of code that runs when something calls it. Its name is
// its identity.
type Function struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	ARN         string `json:"functionArn"`
	Runtime     string `json:"runtime"`
	Handler     string `json:"handler"`
	// PackageType is "zip" for a function that is made of files.
	PackageType string            `json:"packageType"`
	MemoryMB    int               `json:"memorySize"`
	Timeout     int               `json:"timeout"` // seconds
	StorageMB   int               `json:"ephemeralStorageMb"`
	Reserved    int               `json:"reservedConcurrency"`
	Environment map[string]string `json:"env"`
	Code        struct {
		SHA256 string `json:"sha256"`
	} `json:"codeArtifact"`

	// What Deploy carries over, because the API would forget it.
	Provisioned     int               `json:"provisionedConcurrency"`
	Retries         int               `json:"maxRetryAttempts"`
	MaxEventAge     int               `json:"maxEventAgeSeconds"`
	Labels          map[string]string `json:"labels"`
	Layers          []Layer           `json:"layers"`
	Architecture    string            `json:"architecture"`
	ResourceGroupID string            `json:"resourceGroupId"`
}

// Layer is a version of files that several functions share.
type Layer struct {
	Name    string `json:"name"`
	Version int    `json:"version"`
}

// FunctionConfig is all that can change without new code.
type FunctionConfig struct {
	Description string            `json:"description"`
	Handler     string            `json:"handler"`
	MemoryMB    int               `json:"memorySize"`
	Timeout     int               `json:"timeout"`
	StorageMB   int               `json:"ephemeralStorageMb"`
	Reserved    int               `json:"reservedConcurrency"`
	Environment map[string]string `json:"env"`
}

// FunctionDeploy is a function's code and configuration.
type FunctionDeploy struct {
	Name    string
	Runtime string
	// Files are the texts of the files by their path.
	Files map[string]string
	FunctionConfig
}

func functionPath(name string) string { return "/v1/functions/" + url.PathEscape(name) }

// Get reads a function.
func (s *Functions) Get(ctx context.Context, name string) (*Function, error) {
	return bare[*Function](ctx, s.c, http.MethodGet, functionPath(name), nil, true)
}

// List reads every function.
func (s *Functions) List(ctx context.Context) ([]Function, error) {
	out, err := bare[struct {
		Functions []Function `json:"functions"`
	}](ctx, s.c, http.MethodGet, "/v1/functions", nil, true)
	return out.Functions, err
}

// Create makes a function. The API would replace one of the same name without
// a word, so Create looks first and refuses with a conflict.
//
// It can fail after the function was made, and then returns both.
func (s *Functions) Create(ctx context.Context, in FunctionDeploy) (*Function, error) {
	_, err := s.Get(ctx, in.Name)
	if err == nil {
		return nil, &Error{Status: http.StatusConflict, Code: "FunctionNameInUse", Message: "a function named " + in.Name + " exists already", Method: http.MethodPost, Path: "/v1/functions/source"}
	}
	if !IsNotFound(err) {
		return nil, err
	}
	return s.deploy(ctx, in, &Function{})
}

// Deploy replaces the code and the configuration of a function. What
// FunctionDeploy does not name stays as it is.
func (s *Functions) Deploy(ctx context.Context, in FunctionDeploy) (*Function, error) {
	had, err := s.Get(ctx, in.Name)
	if err != nil {
		return nil, err
	}
	return s.deploy(ctx, in, had)
}

func (s *Functions) deploy(ctx context.Context, in FunctionDeploy, had *Function) (*Function, error) {
	type file struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	body := map[string]any{"name": in.Name, "runtime": in.Runtime, "handler": in.Handler, "memorySize": in.MemoryMB, "timeout": in.Timeout, "env": in.Environment}
	files := []file{}
	for _, path := range slices.Sorted(maps.Keys(in.Files)) {
		files = append(files, file{path, in.Files[path]})
	}
	body["files"] = files
	if len(had.Labels) > 0 {
		body["labels"] = had.Labels
	}
	if len(had.Layers) > 0 {
		body["layers"] = had.Layers
	}
	if had.Architecture != "" {
		body["architecture"] = had.Architecture
	}
	if had.ResourceGroupID != "" {
		body["resourceGroupId"] = had.ResourceGroupID
	}
	// Deploying the same twice gives the same function.
	v, err := bare[*Function](ctx, s.c, http.MethodPost, "/v1/functions/source", body, true)
	if err != nil {
		return nil, err
	}
	// The route takes only a part of the configuration.
	patch := struct {
		FunctionConfig
		Provisioned int `json:"provisionedConcurrency"`
		Retries     int `json:"maxRetryAttempts"`
		MaxEventAge int `json:"maxEventAgeSeconds"`
	}{in.FunctionConfig, had.Provisioned, had.Retries, had.MaxEventAge}
	patch.Environment = orEmpty(patch.Environment)
	done, err := bare[*Function](ctx, s.c, http.MethodPatch, functionPath(in.Name), patch, true)
	if err != nil {
		return v, fmt.Errorf("the code of the function %s is deployed, but not all of its configuration: %w", in.Name, err)
	}
	return done, nil
}

// Configure changes the configuration and keeps the code.
func (s *Functions) Configure(ctx context.Context, name string, in FunctionConfig) (*Function, error) {
	in.Environment = orEmpty(in.Environment)
	return bare[*Function](ctx, s.c, http.MethodPatch, functionPath(name), in, true)
}

// Delete removes a function and the addresses that DataDack made for it. Its
// schedules stay, so delete them first.
func (s *Functions) Delete(ctx context.Context, name string) error {
	return gone(bare[json.RawMessage](ctx, s.c, http.MethodDelete, functionPath(name), nil, true))
}

// Who may call a function's address.
const (
	FunctionPublic = "NONE"
	FunctionSigned = "AWS_IAM"
)

// FunctionURL is an address that calls a function.
type FunctionURL struct {
	Domain       string `json:"domain"`
	FunctionName string `json:"functionName"`
	AuthType     string `json:"authType"`
	Disabled     bool   `json:"disabled"`
	Generated    bool   `json:"generated"`
}

// URLs reads the addresses of a function.
func (s *Functions) URLs(ctx context.Context, function string) ([]FunctionURL, error) {
	out, err := bare[struct {
		URLs []FunctionURL `json:"functionUrls"`
	}](ctx, s.c, http.MethodGet, functionPath(function)+"/urls", nil, true)
	return out.URLs, err
}

// GetURL finds an address, and returns nil when the function does not have it.
func (s *Functions) GetURL(ctx context.Context, function, domain string) (*FunctionURL, error) {
	rows, err := s.URLs(ctx, function)
	for _, v := range rows {
		if v.Domain == domain {
			return &v, nil
		}
	}
	return nil, err
}

// CreateURL gives a function an address of DataDack's choice.
func (s *Functions) CreateURL(ctx context.Context, function, authType string) (*FunctionURL, error) {
	return bare[*FunctionURL](ctx, s.c, http.MethodPost, "/v1/function-urls", map[string]string{"functionName": function, "authType": authType}, false)
}

// DeleteURL gives an address up.
func (s *Functions) DeleteURL(ctx context.Context, domain string) error {
	return gone(bare[json.RawMessage](ctx, s.c, http.MethodDelete, "/v1/function-urls/"+url.PathEscape(domain), nil, true))
}

// FunctionSchedule calls a function again and again.
type FunctionSchedule struct {
	ID           string            `json:"id,omitempty"`
	FunctionName string            `json:"functionName"`
	Name         string            `json:"name"`
	Type         string            `json:"type"` // "cron" or "rate"
	State        string            `json:"state,omitempty"`
	Schedule     string            `json:"schedule"`
	MaxAttempts  int               `json:"maxAttempts,omitempty"`
	Payload      map[string]string `json:"payload,omitempty"`
	NextFireAt   time.Time         `json:"nextFireAt,omitzero"`
}

// GetSchedule finds a schedule, and returns nil when there is none.
func (s *Functions) GetSchedule(ctx context.Context, id string) (*FunctionSchedule, error) {
	out, err := bare[struct {
		Triggers []FunctionSchedule `json:"triggers"`
	}](ctx, s.c, http.MethodGet, "/v1/triggers", nil, true)
	for _, v := range out.Triggers {
		if v.ID == id {
			return &v, nil
		}
	}
	return nil, err
}

// CreateSchedule makes a schedule. The API has no way to change one.
func (s *Functions) CreateSchedule(ctx context.Context, in FunctionSchedule) (*FunctionSchedule, error) {
	return bare[*FunctionSchedule](ctx, s.c, http.MethodPost, "/v1/triggers", in, false)
}

// DeleteSchedule removes a schedule.
func (s *Functions) DeleteSchedule(ctx context.Context, id string) error {
	return gone(bare[json.RawMessage](ctx, s.c, http.MethodDelete, "/v1/triggers/"+url.PathEscape(id), nil, true))
}

func gone(_ json.RawMessage, err error) error {
	if IsNotFound(err) {
		return nil
	}
	return err
}

func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return m
}
