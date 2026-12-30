package datadack

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
)

const (
	alertPath   = "/api/v1/monitoring/alerts"
	alarmPath   = alertPath + "/alarms"
	channelPath = alertPath + "/channels"
)

// States of an Alarm.
const (
	AlarmFiring = "ALARM"
	AlarmOK     = "OK"
	AlarmNoData = "INSUFFICIENT_DATA"
)

// Types of a Channel.
const (
	ChannelDiscord = "discord"
	ChannelWebhook = "webhook"
	ChannelJira    = "jira"
)

// Alarm watches one metric and tells its channels when its state changes.
type Alarm struct {
	ID string `json:"id"`
	AlarmInput
	Enabled     bool   `json:"enabled"`
	State       string `json:"state"`
	StateReason string `json:"state_reason"`
}

// AlarmInput is a whole alarm. It fires when DatapointsToAlarm of the last
// EvaluationPeriods values are beyond Threshold.
type AlarmInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Namespace, Metric and Dimensions name the metric. Dimensions must be
	// exactly those that it is stored with.
	Namespace  string            `json:"metric_namespace"`
	Metric     string            `json:"metric_name"`
	Dimensions map[string]string `json:"dimensions"`
	// Statistic is avg, sum, min, max, p95 or p99.
	Statistic string `json:"statistic"`
	// PeriodSeconds is a multiple of 60.
	PeriodSeconds     int `json:"period_seconds"`
	EvaluationPeriods int `json:"evaluation_periods"`
	DatapointsToAlarm int `json:"datapoints_to_alarm"`
	// Comparison is gt, gte, lt or lte.
	Comparison string  `json:"comparison_operator"`
	Threshold  float64 `json:"threshold"`
	// MissingData is missing, ignore, breaching or not_breaching.
	MissingData string `json:"treat_missing_data"`
	// Severity is info, warning or critical.
	Severity string         `json:"severity"`
	Channels []AlarmChannel `json:"channels"`
}

// AlarmChannel is a channel of an alarm, and the states it is told about.
type AlarmChannel struct {
	ID string   `json:"channel_id"`
	On []string `json:"on_transitions"`
}

// Channel is where alarms are sent. The API keeps its secrets to itself.
type Channel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
	// Summary describes the target without its secrets.
	Summary     string `json:"config_summary"`
	MinSeverity string `json:"min_severity"`
	Enabled     bool   `json:"enabled"`
	// LastDelivery is "sent", or "failed: " and why.
	LastDelivery string `json:"last_delivery_status"`
}

// ChannelTarget is where a channel sends to: one of the three.
type ChannelTarget struct {
	Discord *DiscordTarget `json:"discord,omitempty"`
	Webhook *WebhookTarget `json:"webhook,omitempty"`
	Jira    *JiraTarget    `json:"jira,omitempty"`
}

// DiscordTarget is a webhook of a Discord channel.
type DiscordTarget struct {
	WebhookURL string `json:"webhook_url"`
}

// WebhookTarget gets a POST request, signed when there is a Secret.
type WebhookTarget struct {
	URL    string `json:"url"`
	Secret string `json:"secret,omitempty"`
}

// JiraTarget opens an issue, with an API token.
type JiraTarget struct {
	BaseURL    string   `json:"base_url"`
	Email      string   `json:"email"`
	APIToken   string   `json:"api_token"`
	ProjectKey string   `json:"project_key"`
	IssueType  string   `json:"issue_type,omitempty"`
	Labels     []string `json:"labels,omitempty"`
}

func (t ChannelTarget) kind() string {
	switch {
	case t.Jira != nil:
		return ChannelJira
	case t.Webhook != nil:
		return ChannelWebhook
	}
	return ChannelDiscord
}

// ChannelCreate is a new channel.
type ChannelCreate struct {
	Name string
	// MinSeverity leaves out less severe alarms.
	MinSeverity string
	Target      ChannelTarget
}

// ChannelUpdate changes the fields that are set. A target must be of the type
// that the channel has.
type ChannelUpdate struct {
	Name        string `json:"name,omitempty"`
	MinSeverity string `json:"min_severity,omitempty"`
	Enabled     *bool  `json:"enabled,omitempty"`
	ChannelTarget
}

// Alerts manages alarms and the channels they are sent to.
type Alerts struct{ c *Client }

func alarm(id string) string   { return alarmPath + "/" + url.PathEscape(id) }
func channel(id string) string { return channelPath + "/" + url.PathEscape(id) }

// GetAlarm reads one alarm.
func (s *Alerts) GetAlarm(ctx context.Context, id string) (*Alarm, error) {
	return call[*Alarm](ctx, s.c, http.MethodGet, alarm(id), nil)
}

// Alarms reads all alarms of the account.
func (s *Alerts) Alarms(ctx context.Context) ([]Alarm, error) {
	return call[[]Alarm](ctx, s.c, http.MethodGet, alarmPath, nil)
}

// CreateAlarm makes an alarm that is enabled.
func (s *Alerts) CreateAlarm(ctx context.Context, in AlarmInput) (*Alarm, error) {
	return call[*Alarm](ctx, s.c, http.MethodPost, alarmPath, in)
}

// UpdateAlarm changes an alarm, which then starts without a state.
func (s *Alerts) UpdateAlarm(ctx context.Context, id string, in AlarmInput) (*Alarm, error) {
	return call[*Alarm](ctx, s.c, http.MethodPut, alarm(id), in)
}

// EnableAlarm turns an alarm on or off.
func (s *Alerts) EnableAlarm(ctx context.Context, id string, on bool) error {
	action := "/disable"
	if on {
		action = "/enable"
	}
	_, err := call[json.RawMessage](ctx, s.c, http.MethodPut, alarm(id)+action, nil)
	return err
}

// DeleteAlarm deletes an alarm.
func (s *Alerts) DeleteAlarm(ctx context.Context, id string) error {
	return s.c.remove(ctx, alarm(id))
}

// Channels reads all channels of the account.
func (s *Alerts) Channels(ctx context.Context) ([]Channel, error) {
	return call[[]Channel](ctx, s.c, http.MethodGet, channelPath, nil)
}

// GetChannel reads one channel. It is nil when there is none with this id.
func (s *Alerts) GetChannel(ctx context.Context, id string) (*Channel, error) {
	rows, err := s.Channels(ctx)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(rows, func(v Channel) bool { return v.ID == id }); i >= 0 {
		return &rows[i], nil
	}
	return nil, nil
}

// CreateChannel makes a channel and sends it a test message. The channel exists
// also when that did not arrive: LastDelivery says so.
func (s *Alerts) CreateChannel(ctx context.Context, in ChannelCreate) (*Channel, error) {
	v, err := call[struct {
		Channel *Channel `json:"channel"`
	}](ctx, s.c, http.MethodPost, channelPath, struct {
		Name        string `json:"name"`
		Type        string `json:"type"`
		MinSeverity string `json:"min_severity,omitempty"`
		ChannelTarget
	}{in.Name, in.Target.kind(), in.MinSeverity, in.Target})
	return v.Channel, err
}

// UpdateChannel changes a channel. It sends no test message.
func (s *Alerts) UpdateChannel(ctx context.Context, id string, in ChannelUpdate) (*Channel, error) {
	return call[*Channel](ctx, s.c, http.MethodPut, channel(id), in)
}

// DeleteChannel deletes a channel, also from the alarms that use it.
func (s *Alerts) DeleteChannel(ctx context.Context, id string) error {
	return s.c.remove(ctx, channel(id))
}
