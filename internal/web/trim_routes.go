package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"pademelon/internal/schedule"
	"pademelon/internal/trimloop"
)

// TrimControl is the trim loop, as the web layer sees it.
// *trimloop.Loop is one.
type TrimControl interface {
	Current() trimloop.State
	CanSave() bool
	Save(ctx context.Context, on bool, s schedule.Schedule) (trimloop.State, error)
}

// trimText gives the trim schedule in words, or "" when it is off.
func (s *Server) trimText() string {
	if s.trim == nil {
		return ""
	}
	return s.trim.Current().Text
}

// trimSchedule gives the fields of the global trim schedule, or nil when
// the schedule is off. The page writes them in words in the chosen
// language; trimText is the English text.
func (s *Server) trimSchedule() any {
	if s.trim == nil {
		return nil
	}
	cur := s.trim.Current()
	if cur.Text == "" {
		return nil
	}
	return cur.Schedule
}

// containerZone gives the time zone of the container. The trim loop and
// the freeze snapshot tasks run on this clock.
func containerZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return tz
	}
	return "UTC"
}

// registerTrimRoutes adds the trim schedule routes. They exist only with
// a trim loop, so only with actions on, and thus with a token. A save
// writes a cron job in TrueNAS, so it needs tier 3.
func (s *Server) registerTrimRoutes(mux *http.ServeMux) {
	if s.trim == nil || s.auth.token == "" {
		return
	}
	mux.Handle("GET /api/trim-schedule", s.requireToken(http.HandlerFunc(s.handleTrimGet)))
	mux.Handle("POST /api/trim-schedule", s.requireToken(csrfGuard(s.tier3(http.HandlerFunc(s.handleTrimSave)))))
}

// trimReply is the trim state for the page.
func (s *Server) trimReply(st trimloop.State) map[string]any {
	return map[string]any{
		"on":       st.On,
		"schedule": st.Schedule,
		"text":     st.Text,
		"source":   st.Source,
		"canSave":  s.trim.CanSave(),
		"timezone": containerZone(),
	}
}

func (s *Server) handleTrimGet(w http.ResponseWriter, _ *http.Request) {
	s.actionJSON(w, http.StatusOK, s.trimReply(s.trim.Current()))
}

func (s *Server) handleTrimSave(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On       bool              `json:"on"`
		Schedule schedule.Schedule `json:"schedule"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": "a trim schedule needs a JSON body: {on, schedule}"})
		return
	}
	st, err := s.trim.Save(r.Context(), body.On, body.Schedule)
	switch {
	case errors.Is(err, trimloop.ErrBadSchedule):
		s.actionJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case err != nil:
		s.log.Error("trim schedule save failed", "err", err)
		s.actionJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
	default:
		s.actionJSON(w, http.StatusOK, s.trimReply(st))
	}
}
