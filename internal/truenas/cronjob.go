package truenas

// cronjob.go keeps the trim schedule of Pademelon in TrueNAS, as a cron
// job that stays disabled. This is the pattern of the freeze snapshot
// tasks: TrueNAS keeps the setting, so the setting survives a new
// container, and Pademelon runs it. The job never runs in TrueNAS,
// because it stays disabled, and its command does nothing.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"pademelon/internal/schedule"
)

// The description marks the cron job of the trim schedule. The part in
// brackets tells if the schedule is on. A disabled TrueNAS job cannot
// carry that state, because the job is disabled in both cases.
const (
	trimJobMarker = "Pademelon VM trim schedule"
	trimJobOn     = trimJobMarker + " (on)"
	trimJobOff    = trimJobMarker + " (off)"
	// trimJobCommand does nothing. A person who enables the job in
	// TrueNAS by mistake gets no trim from TrueNAS.
	trimJobCommand = "true # Pademelon runs this schedule. Keep this job disabled."
)

// TrimSetting is the trim schedule that TrueNAS keeps. Found is false if
// TrueNAS has no such job.
type TrimSetting struct {
	Found    bool
	ID       int
	On       bool
	Schedule schedule.Schedule
}

type cronJobRow struct {
	ID          int    `json:"id"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Schedule    struct {
		Minute string `json:"minute"`
		Hour   string `json:"hour"`
		Dom    string `json:"dom"`
		Month  string `json:"month"`
		Dow    string `json:"dow"`
	} `json:"schedule"`
}

// TrimSchedule reads the trim schedule from TrueNAS.
func (c *Client) TrimSchedule(ctx context.Context) (TrimSetting, error) {
	res, err := c.Call(ctx, "cronjob.query")
	if err != nil {
		return TrimSetting{}, err
	}
	var rows []cronJobRow
	if err := json.Unmarshal(res, &rows); err != nil {
		return TrimSetting{}, fmt.Errorf("decode cronjob.query: %w", err)
	}
	for _, r := range rows {
		if !strings.HasPrefix(r.Description, trimJobMarker) {
			continue
		}
		return TrimSetting{
			Found: true,
			ID:    r.ID,
			On:    r.Description == trimJobOn,
			Schedule: schedule.Schedule{Minute: r.Schedule.Minute, Hour: r.Schedule.Hour,
				Dom: r.Schedule.Dom, Month: r.Schedule.Month, Dow: r.Schedule.Dow},
		}, nil
	}
	return TrimSetting{}, nil
}

// SaveTrimSchedule writes the trim schedule to TrueNAS. It makes the
// cron job if TrueNAS has none, and it keeps the job disabled.
func (c *Client) SaveTrimSchedule(ctx context.Context, on bool, s schedule.Schedule) error {
	cur, err := c.TrimSchedule(ctx)
	if err != nil {
		return err
	}
	desc := trimJobOff
	if on {
		desc = trimJobOn
	}
	body := map[string]any{
		"description": desc,
		"enabled":     false,
		"command":     trimJobCommand,
		"user":        "root",
		"stdout":      true,
		"stderr":      true,
		"schedule": map[string]string{
			"minute": orAny(s.Minute), "hour": orAny(s.Hour), "dom": orAny(s.Dom),
			"month": orAny(s.Month), "dow": orAny(s.Dow),
		},
	}
	if cur.Found {
		_, err = c.Call(ctx, "cronjob.update", cur.ID, body)
	} else {
		_, err = c.Call(ctx, "cronjob.create", body)
	}
	if err != nil {
		return fmt.Errorf("save the trim schedule in TrueNAS: %w", err)
	}
	return nil
}

func orAny(v string) string {
	if strings.TrimSpace(v) == "" {
		return "*"
	}
	return strings.TrimSpace(v)
}

// SystemTimezone gives the time zone of the NAS, for example
// "Australia/Sydney". TrueNAS runs its snapshot tasks in this zone.
func (c *Client) SystemTimezone(ctx context.Context) (string, error) {
	res, err := c.Call(ctx, "system.general.config")
	if err != nil {
		return "", err
	}
	var cfg struct {
		Timezone string `json:"timezone"`
	}
	if err := json.Unmarshal(res, &cfg); err != nil {
		return "", fmt.Errorf("decode system.general.config: %w", err)
	}
	return cfg.Timezone, nil
}
