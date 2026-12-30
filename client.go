// Package datadack is the Go client of the DataDack Cloud API.
//
// It signs in, renews its token, repeats requests where that is safe, waits
// for resources to become ready and turns refusals into typed errors.
package datadack

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Version of this library, sent in the User-Agent header.
const Version = "0.8.0"

// codeInFlight is the server's refusal of a key whose first request has not
// finished: the one conflict worth repeating.
const codeInFlight = "IdempotencyKeyInFlight"

const (
	maxResponse    = 64 << 20
	maxAttempts    = 4
	maxRetryAfter  = 60 * time.Second
	requestTimeout = 120 * time.Second
	// expirySlack renews a token before the server stops taking it.
	expirySlack = 60 * time.Second

	defaultPollInterval = 3 * time.Second
)

// Config sets up a Client.
type Config struct {
	// Credential signs in. Required.
	Credential Credential
	// Endpoint is DefaultEndpoint when empty.
	Endpoint string
	// AccountID is the account to act in. Empty picks the one the key is tied
	// to, or the only one its owner belongs to.
	AccountID string
	// UserAgent names the program, such as "my-tool/1.2". This library's own
	// name follows it.
	UserAgent string
	// PollInterval is the time between two looks at a resource that is not
	// ready yet. 3 seconds when zero.
	PollInterval time.Duration
	// Debug, when set, gets one line per attempt: method, path, status, time
	// and request id. Never a header, a body or a query.
	Debug func(string)
	// Note tells the person something, such as a wait before a retry.
	Note func(string)
}

// Client talks to one endpoint as one credential. It is safe for concurrent
// use.
type Client struct {
	// Zones reads the availability zones.
	Zones *Zones
	// VPCs manages private networks.
	VPCs *VPCs
	// Subnets manages the subnets of VPCs.
	Subnets *Subnets
	// SecurityGroups manages firewall groups and their rules.
	SecurityGroups *SecurityGroups
	// SSHKeys manages the public keys that VMs are created with.
	SSHKeys *SSHKeys
	// StaticIPs manages reserved public addresses.
	StaticIPs *StaticIPs
	// Disks manages data disks.
	Disks *Disks
	// VMs manages virtual machines.
	VMs *VMs
	// Catalog reads machine types and images.
	Catalog *Catalog
	// LaunchTemplates manages the recipes that auto scaling groups launch from.
	LaunchTemplates *LaunchTemplates
	// AutoScaling manages auto scaling groups.
	AutoScaling *AutoScaling
	// LoadBalancers manages load balancers and their listeners.
	LoadBalancers *LoadBalancers
	// TargetGroups manages what load balancers send traffic to.
	TargetGroups *TargetGroups
	// NetworkACLs manages firewalls for whole subnets.
	NetworkACLs *NetworkACLs
	// IPSets manages lists of networks for security group rules.
	IPSets *IPSets
	// NetworkInterfaces manages network interfaces that can move between VMs.
	NetworkInterfaces *NetworkInterfaces
	// Peerings manages connections between VPCs.
	Peerings *Peerings
	// NATGateways manages the way out for private subnets.
	NATGateways *NATGateways
	// RouteTables manages where the traffic of subnets goes.
	RouteTables *RouteTables
	// VPNs manages VPN gateways and what connects to them.
	VPNs *VPNs
	// Snapshots manages snapshots of VMs and their schedules.
	Snapshots *Snapshots
	// Domains manages the domains that an account owns.
	Domains *Domains
	// IAM manages users' groups, roles, policies and access keys.
	IAM *IAM
	// Alerts manages alarms and the channels they are sent to.
	Alerts *Alerts
	// Functions manages serverless functions, their addresses and schedules.
	Functions *Functions
	// APIs manages the API gateway.
	APIs *APIs
	// Apps manages web apps from GitHub, and their hostnames.
	Apps *Apps

	cfg       Config
	endpoint  string
	userAgent string
	http      *http.Client
	sleep     func(ctx context.Context, d time.Duration) error // replaced in tests

	tokenMu sync.Mutex
	token   Token

	accountMu sync.Mutex
	account   string
}

// New builds a client. It sends nothing.
func New(cfg Config) (*Client, error) {
	if cfg.Credential == nil {
		return nil, errors.New("a credential is required")
	}
	if cfg.Endpoint == "" {
		cfg.Endpoint = DefaultEndpoint
	}
	endpoint, err := CheckEndpoint(cfg.Endpoint)
	if err != nil {
		return nil, err
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = defaultPollInterval
	}
	c := &Client{
		cfg: cfg, endpoint: endpoint, account: cfg.AccountID, sleep: sleep,
		userAgent: strings.TrimSpace(cfg.UserAgent + " datadack-go/" + Version),
		http: &http.Client{
			Timeout: requestTimeout,
			// The API never redirects. Following one could carry a token or a
			// key exchange to another host, so none is followed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
	c.Zones, c.VPCs, c.Subnets, c.SecurityGroups = &Zones{c: c}, &VPCs{c}, &Subnets{c}, &SecurityGroups{c}
	c.SSHKeys, c.StaticIPs, c.Disks, c.VMs, c.Catalog = &SSHKeys{c}, &StaticIPs{c}, &Disks{c}, &VMs{c}, &Catalog{c: c}
	c.LaunchTemplates, c.AutoScaling, c.LoadBalancers, c.TargetGroups = &LaunchTemplates{c}, &AutoScaling{c}, &LoadBalancers{c}, &TargetGroups{c}
	c.NetworkACLs, c.IPSets, c.NetworkInterfaces, c.Peerings = &NetworkACLs{c}, &IPSets{c}, &NetworkInterfaces{c}, &Peerings{c}
	c.NATGateways, c.RouteTables, c.VPNs = &NATGateways{c}, &RouteTables{c}, &VPNs{c}
	c.Snapshots, c.Domains, c.IAM, c.Alerts, c.Functions, c.APIs, c.Apps = &Snapshots{c}, &Domains{c}, &IAM{c}, &Alerts{c}, &Functions{c}, &APIs{c}, &Apps{c}
	return c, nil
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (t Token) usable() bool { return t.Value != "" && time.Until(t.Expires) > expirySlack }

// bearer returns a valid token. stale is one the API has just refused: it is
// replaced once, however many requests it failed at the same time.
func (c *Client) bearer(ctx context.Context, stale string) (string, error) {
	c.tokenMu.Lock()
	defer c.tokenMu.Unlock()
	if c.token.usable() && c.token.Value != stale {
		return c.token.Value, nil
	}
	t, err := c.cfg.Credential.Exchange(ctx, c.post)
	if err != nil {
		return "", fmt.Errorf("could not sign in: %w", err)
	}
	c.token = t
	return t.Value, nil
}

// Account returns the account the client acts in.
func (c *Client) Account(ctx context.Context) (string, error) {
	c.accountMu.Lock()
	defer c.accountMu.Unlock()
	if c.account != "" {
		return c.account, nil
	}
	if _, err := c.bearer(ctx, ""); err != nil {
		return "", err
	}
	c.tokenMu.Lock()
	bound := c.token.BoundAccount()
	c.tokenMu.Unlock()
	if bound != "" {
		c.account = bound
		return bound, nil
	}
	resp, err := c.Do(ctx, Request{Method: http.MethodGet, Path: "/api/v1/org/accounts/me"})
	if err != nil {
		return "", err
	}
	type account struct{ ID, Name string }
	var rows []account
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(resp.Raw, &env); err != nil {
		return "", errors.New("could not read your accounts")
	}
	if json.Unmarshal(env.Data, &rows) != nil {
		var page struct{ Items []account }
		if err := json.Unmarshal(env.Data, &page); err != nil {
			return "", errors.New("could not read your accounts")
		}
		rows = page.Items
	}
	switch len(rows) {
	case 0:
		return "", errors.New("this key's owner is not a member of any DataDack account")
	case 1:
		c.account = rows[0].ID
		return c.account, nil
	}
	msg := "this key's owner belongs to several accounts; say which one to use:"
	for _, r := range rows {
		msg += "\n  " + r.ID + "  " + r.Name
	}
	return "", errors.New(msg)
}

// Request is one call.
type Request struct {
	Method, Path string
	Body         []byte
	Account      string
	// Write: the call changes something. It is retried only when SafeToRetry
	// says that repeating it changes nothing: the server honours the key, or
	// the call has the same effect twice. Then it also gets an IdempotencyKey.
	Write          bool
	SafeToRetry    bool
	IdempotencyKey string
}

// Meta is the part of the response envelope used here.
type Meta struct {
	TraceID  string   `json:"traceId"`
	Message  string   `json:"message"`
	Code     string   `json:"code"`
	Details  []any    `json:"details"`
	Warnings []string `json:"warnings"`
	Page     int      `json:"page"`
	Pages    int      `json:"pages"`
	Total    int64    `json:"total"`
}

// Response is a 2xx answer.
type Response struct {
	Status int
	Raw    []byte
	Meta   Meta
}

// Do sends a request with the client's token, retrying where that is safe.
// Use it for routes this library has no method for.
func (c *Client) Do(ctx context.Context, r Request) (*Response, error) {
	// Only where the API honours it: Go's HTTP client itself repeats a request
	// that carries this header when the connection drops.
	if r.Write && r.SafeToRetry && r.IdempotencyKey == "" {
		r.IdempotencyKey = "sdk-" + rand.Text()
	}
	canRetry := !r.Write || r.SafeToRetry
	stale, uncertain := "", false
	for attempt := 1; ; attempt++ {
		token, err := c.bearer(ctx, stale)
		if err != nil {
			return nil, err
		}
		resp, header, err := c.send(ctx, r, token)

		var ae *Error
		if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized && stale == "" {
			// Refused before anything ran, so repeating it is safe for a
			// write too. A key that was revoked fails the exchange itself.
			stale = token
			attempt--
			continue
		}
		if err == nil {
			return resp, nil
		}

		var ne *NetworkError
		if !errors.As(err, &ne) && ae == nil {
			return nil, err // not an answer from the API: nothing to retry
		}
		retryable := false
		switch {
		case ctx.Err() != nil:
			if ne != nil {
				ne.Unsure = r.Write
			}
			return nil, err
		case ne != nil:
			retryable = true
			uncertain = uncertain || r.Write
		case ae.Status == http.StatusTooManyRequests:
			retryable = true
		case ae.Code == codeInFlight:
			// The first attempt is still running on the server. Asking again
			// with the same key gets its answer once it is done.
			retryable = true
			uncertain = true
		case ae.Status == http.StatusBadGateway, ae.Status == http.StatusServiceUnavailable, ae.Status == http.StatusGatewayTimeout:
			retryable = true
			uncertain = uncertain || r.Write
		case ae.Status >= 500:
			// A plain 500 on a write came from the handler, which may have
			// stopped half way. Do not run it again unasked.
			retryable = !r.Write
			uncertain = uncertain || r.Write
		}
		if !retryable || !canRetry || attempt >= maxAttempts {
			if ne != nil {
				ne.Unsure = uncertain
			} else if ae != nil {
				// After an unanswered attempt even a 4xx does not say what the
				// first attempt did ("already in flight", "name taken").
				ae.Unsure = uncertain
			}
			return nil, err
		}
		wait := backoff(attempt)
		if ra := retryAfter(header); ra > 0 {
			wait = ra
		}
		if wait > maxRetryAfter {
			return nil, err
		}
		if c.cfg.Note != nil && wait >= 3*time.Second {
			c.cfg.Note(fmt.Sprintf("the API asked to slow down; retrying in %ds", int(wait.Seconds())))
		}
		if serr := c.sleep(ctx, wait); serr != nil {
			return nil, serr
		}
	}
}

// call sends a request in the client's account and decodes the answer's data.
func call[T any](ctx context.Context, c *Client, method, path string, body any) (out T, err error) {
	write := method != http.MethodGet
	// Its writes can be repeated: the creates are on routes that honour the
	// key, the updates send the wanted values and the deletes name one resource.
	return ask[T](ctx, c, Request{Method: method, Path: path, Write: write, SafeToRetry: write}, body)
}

// once is call for a create on a route that does not honour the key. Repeating
// it could make a second one, so an answer that is lost is an error. See
// IsUnsure.
func once[T any](ctx context.Context, c *Client, path string, body any) (T, error) {
	return ask[T](ctx, c, Request{Method: http.MethodPost, Path: path, Write: true}, body)
}

func ask[T any](ctx context.Context, c *Client, r Request, body any) (out T, err error) {
	if body != nil {
		if r.Body, err = json.Marshal(body); err != nil {
			return out, err
		}
	}
	if r.Account, err = c.Account(ctx); err != nil {
		return out, err
	}
	resp, err := c.Do(ctx, r)
	if err != nil {
		return out, err
	}
	var env struct {
		Data *T `json:"data"`
	}
	if err := json.Unmarshal(resp.Raw, &env); err != nil {
		return out, fmt.Errorf("%s %s: the answer could not be read: %w", r.Method, r.Path, err)
	}
	if env.Data == nil {
		if _, raw := any(out).(json.RawMessage); raw {
			return out, nil // the caller expects nothing
		}
		return out, fmt.Errorf("%s %s: the answer was empty", r.Method, r.Path)
	}
	return *env.Data, nil
}

// bare is for the routes that answer without an envelope. Repeat says that a
// second request has no other effect than one.
func bare[T any](ctx context.Context, c *Client, method, path string, body any, repeat bool) (out T, err error) {
	r := Request{Method: method, Path: path, Write: method != http.MethodGet}
	r.SafeToRetry = r.Write && repeat
	if body != nil {
		if r.Body, err = json.Marshal(body); err != nil {
			return out, err
		}
	}
	if r.Account, err = c.Account(ctx); err != nil {
		return out, err
	}
	resp, err := c.Do(ctx, r)
	if err != nil || len(resp.Raw) == 0 {
		return out, err
	}
	if err := json.Unmarshal(resp.Raw, &out); err != nil {
		return out, fmt.Errorf("%s %s: the answer could not be read: %w", method, path, err)
	}
	return out, nil
}

// list reads every page of a listing.
func list[T any](ctx context.Context, c *Client, path string, q url.Values) ([]T, error) {
	account, err := c.Account(ctx)
	if err != nil {
		return nil, err
	}
	q.Set("limit", "100") // the most the API gives at once
	var out []T
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		resp, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path + "?" + q.Encode(), Account: account})
		if err != nil {
			return nil, err
		}
		var env struct {
			Data []T `json:"data"`
		}
		if err := json.Unmarshal(resp.Raw, &env); err != nil {
			return nil, fmt.Errorf("GET %s: the answer could not be read: %w", path, err)
		}
		out = append(out, env.Data...)
		if page >= resp.Meta.Pages || len(env.Data) == 0 {
			return out, nil
		}
	}
}

// remove deletes one resource. One that is already gone is a success.
func (c *Client) remove(ctx context.Context, path string) error {
	_, err := call[json.RawMessage](ctx, c, http.MethodDelete, path, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// post sends the sign-in exchange: a JSON POST without a token.
func (c *Client) post(ctx context.Context, path string, body any) (json.RawMessage, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	// Repeating it is harmless: it only hands out a token.
	for attempt := 1; ; attempt++ {
		resp, header, err := c.send(ctx, Request{Method: http.MethodPost, Path: path, Body: raw}, "")
		if err == nil {
			var env struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(resp.Raw, &env); err != nil {
				return nil, errors.New("the sign-in answer was not JSON")
			}
			return env.Data, nil
		}
		var ae *Error
		if errors.As(err, &ae) && ae.Status != http.StatusTooManyRequests && ae.Status < 500 {
			return nil, err
		}
		wait := max(backoff(attempt), retryAfter(header))
		if ctx.Err() != nil || attempt >= maxAttempts || wait > maxRetryAfter {
			return nil, err
		}
		if serr := c.sleep(ctx, wait); serr != nil {
			return nil, serr
		}
	}
}

func (c *Client) send(ctx context.Context, r Request, token string) (*Response, http.Header, error) {
	var body io.Reader
	if r.Body != nil {
		body = bytes.NewReader(r.Body)
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, c.endpoint+r.Path, body)
	if err != nil {
		return nil, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
	if r.Account != "" {
		req.Header.Set("X-Account-Id", r.Account)
	}
	if r.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", r.IdempotencyKey)
	}
	if r.Body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		// url.Error repeats the full URL, whose query may hold an input.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		c.debug(r, 0, "", start)
		return nil, nil, &NetworkError{Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	c.debug(r, resp.StatusCode, resp.Header.Get("X-Request-Id"), start)
	if err != nil {
		return nil, resp.Header, &NetworkError{Err: err}
	}
	if len(raw) > maxResponse {
		return nil, resp.Header, errors.New("the answer is larger than 64 MB; narrow the request")
	}
	var env struct {
		Data json.RawMessage `json:"data"`
		Meta Meta            `json:"meta"`
	}
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return &Response{Status: resp.StatusCode, Raw: raw, Meta: env.Meta}, resp.Header, nil
	}
	e := &Error{Status: resp.StatusCode, Code: env.Meta.Code, Message: env.Meta.Message,
		TraceID: env.Meta.TraceID, Details: env.Meta.Details, Method: r.Method, Path: r.Path}
	var more struct {
		ExistingRuleID string `json:"existing_rule_id"`
	}
	if json.Unmarshal(env.Data, &more) == nil {
		e.ExistingRuleID = more.ExistingRuleID
	}
	// The routes outside /api/v1 word a refusal in another way.
	var other struct {
		Error   struct{ Code, Message string } `json:"error"`
		Message string                         `json:"message"`
	}
	if e.Code == "" && e.Message == "" && json.Unmarshal(raw, &other) == nil {
		e.Code, e.Message = other.Error.Code, cmp.Or(other.Error.Message, other.Message)
	}
	if e.TraceID == "" {
		e.TraceID = resp.Header.Get("X-Request-Id")
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		e.Message = "the endpoint answered with a redirect, which is not followed; check the endpoint"
	}
	return nil, resp.Header, e
}

func (c *Client) debug(r Request, status int, trace string, start time.Time) {
	if c.cfg.Debug == nil {
		return
	}
	p, _, hasQuery := strings.Cut(r.Path, "?")
	if hasQuery {
		p += "?…"
	}
	c.cfg.Debug(fmt.Sprintf("%s %s -> %d in %dms request=%s", r.Method, p, status, time.Since(start).Milliseconds(), trace))
}

func retryAfter(h http.Header) time.Duration {
	v := strings.TrimSpace(h.Get("Retry-After"))
	if v == "" {
		return 0
	}
	if s, err := strconv.Atoi(v); err == nil && s >= 0 {
		return time.Duration(s) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}

// backoff is 0.5s, 1s, 2s … plus up to half again, so clients spread out.
func backoff(attempt int) time.Duration {
	base := 500 * time.Millisecond << (attempt - 1)
	j, err := rand.Int(rand.Reader, big.NewInt(int64(base/2)))
	if err != nil {
		return base
	}
	return base + time.Duration(j.Int64())
}
