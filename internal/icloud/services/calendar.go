package services

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// CalendarCollection represents a calendar in iCloud Calendar.
type CalendarCollection struct {
	GUID        string `json:"guid"`
	Title       string `json:"title"`
	Color       string `json:"color,omitempty"`
	CTag        string `json:"ctag,omitempty"`
	ETag        string `json:"etag,omitempty"`
	Order       int    `json:"order,omitempty"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	Enabled     bool   `json:"enabled,omitempty"`
	IsDefault   bool   `json:"isDefault,omitempty"`
	IsFamily    bool   `json:"isFamily,omitempty"`
	ObjectType  string `json:"objectType,omitempty"`
	Description string `json:"description,omitempty"`
	SharedURL   string `json:"sharedUrl,omitempty"`
}

// CalendarEvent represents an event returned by /ca/events or /ca/eventdetail.
type CalendarEvent struct {
	GUID                string   `json:"guid"`
	PGUID               string   `json:"pGuid"`
	Title               string   `json:"title"`
	Location            string   `json:"location,omitempty"`
	Description         string   `json:"description,omitempty"`
	URL                 string   `json:"url,omitempty"`
	AllDay              bool     `json:"allDay,omitempty"`
	StartISO            string   `json:"start_iso,omitempty"`
	EndISO              string   `json:"end_iso,omitempty"`
	StartDate           []any    `json:"startDate,omitempty"`
	EndDate             []any    `json:"endDate,omitempty"`
	Duration            int      `json:"duration,omitempty"`
	TZ                  string   `json:"tz,omitempty"`
	ETag                string   `json:"etag,omitempty"`
	Invitees            []string `json:"invitees,omitempty"`
	Alarms              []string `json:"alarms,omitempty"`
	RecurrenceMaster    bool     `json:"recurrenceMaster,omitempty"`
	RecurrenceException bool     `json:"recurrenceException,omitempty"`
	HasAttachments      bool     `json:"hasAttachments,omitempty"`
	ReadOnly            bool     `json:"readOnly,omitempty"`
}

// CalendarEventInput holds parameters for creating a calendar event.
type CalendarEventInput struct {
	CalendarGUID string
	Title        string
	Start        time.Time
	End          time.Time
	AllDay       bool
	Location     string
	Description  string
	TZ           string
	Invitees     []string
	AlarmMinutes int // > 0 adds an alarm N minutes before the event; < 0 disables
}

// CalendarService wraps Apple's /ca endpoints.
type CalendarService struct {
	authClient *auth.Client
	rootURL    string
}

// NewCalendarService creates a CalendarService using webservices.calendar.
func NewCalendarService(authClient *auth.Client) (*CalendarService, error) {
	ws, ok := authClient.Data.Webservices["calendar"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "calendar webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	return &CalendarService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/") + "/ca",
	}, nil
}

// ListCalendars fetches all calendar collections.
func (s *CalendarService) ListCalendars(ctx context.Context, now time.Time, tz string) ([]CalendarCollection, error) {
	from, to := monthBounds(now)
	q := calendarQuery(from, to, tz)
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/allcollections?"+q.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Collection []CalendarCollection `json:"Collection"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from /ca/allcollections", 200)
	}
	if resp.Collection == nil {
		return []CalendarCollection{}, nil
	}
	return resp.Collection, nil
}

// FindCalendar resolves a calendar collection by GUID or case-insensitive title.
func (s *CalendarService) FindCalendar(ctx context.Context, now time.Time, tz, query string) (*CalendarCollection, error) {
	cols, err := s.ListCalendars(ctx, now, tz)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	for i := range cols {
		if cols[i].GUID == q {
			return &cols[i], nil
		}
	}
	for i := range cols {
		if strings.EqualFold(cols[i].Title, q) {
			return &cols[i], nil
		}
	}
	return nil, apperr.NotFound("calendar_not_found", fmt.Sprintf("calendar %q not found", query)).
		WithHint("run: icloud calendar list")
}

// AddCalendar creates a new personal calendar collection.
func (s *CalendarService) AddCalendar(ctx context.Context, now time.Time, tz, title, color string) (*CalendarCollection, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		return nil, apperr.Usage("missing_title", "calendar title is required")
	}
	if color == "" {
		color = randomHexColor()
	}
	guid := newUpperUUID()
	from, to := monthBounds(now)
	q := calendarQuery(from, to, tz)

	payload := map[string]any{
		"Collection": map[string]any{
			"title":                      title,
			"guid":                       guid,
			"shareType":                  nil,
			"symbolicColor":              "__custom__",
			"supportedType":              "Event",
			"objectType":                 "personal",
			"shareTitle":                 "",
			"sharedUrl":                  "",
			"color":                      color,
			"order":                      7,
			"extendedDetailsAreIncluded": true,
			"readOnly":                   false,
			"enabled":                    true,
		},
		"ClientState": map[string]any{
			"Collection": []any{},
			"fullState":  false,
		},
	}
	_, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/collections/"+url.PathEscape(guid)+"?"+q.Encode(), payload, "")
	if err != nil {
		return nil, err
	}
	return &CalendarCollection{
		GUID:       guid,
		Title:      title,
		Color:      color,
		ObjectType: "personal",
		Enabled:    true,
	}, nil
}

// RemoveCalendar deletes a calendar collection by GUID.
func (s *CalendarService) RemoveCalendar(ctx context.Context, now time.Time, tz, calGUID string) error {
	from, to := monthBounds(now)
	q := calendarQuery(from, to, tz)
	q.Set("methodOverride", "DELETE")
	_, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/collections/"+url.PathEscape(calGUID)+"?"+q.Encode(), map[string]any{}, "")
	return err
}

// ListEvents fetches events in [from, to] (inclusive).
func (s *CalendarService) ListEvents(ctx context.Context, from, to time.Time, tz string) ([]CalendarEvent, error) {
	q := calendarQuery(from, to, tz)
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/events?"+q.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Event []CalendarEvent `json:"Event"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from /ca/events", 200)
	}
	if resp.Event == nil {
		return []CalendarEvent{}, nil
	}
	for i := range resp.Event {
		resp.Event[i].StartISO = formatAppleDateISO(resp.Event[i].StartDate)
		resp.Event[i].EndISO = formatAppleDateISO(resp.Event[i].EndDate)
	}
	return resp.Event, nil
}

// GetEventDetail fetches a single event's full details (including etag, description, invitees, alarms).
func (s *CalendarService) GetEventDetail(ctx context.Context, pguid, guid, tz string) (*CalendarEvent, error) {
	if tz == "" {
		tz = "UTC"
	}
	q := url.Values{
		"lang":   {"en-us"},
		"usertz": {tz},
	}
	u := fmt.Sprintf("%s/eventdetail/%s/%s?%s", s.rootURL, url.PathEscape(pguid), url.PathEscape(guid), q.Encode())
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, u, nil, "")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Event []CalendarEvent `json:"Event"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, apperr.Server("invalid JSON response from /ca/eventdetail", 200)
	}
	if len(resp.Event) == 0 {
		return nil, apperr.NotFound("event_not_found", fmt.Sprintf("event %q not found in calendar %q", guid, pguid))
	}
	ev := resp.Event[0]
	ev.StartISO = formatAppleDateISO(ev.StartDate)
	ev.EndISO = formatAppleDateISO(ev.EndDate)
	return &ev, nil
}

// AddEvent creates a new calendar event.
func (s *CalendarService) AddEvent(ctx context.Context, now time.Time, in CalendarEventInput) (*CalendarEvent, error) {
	if strings.TrimSpace(in.CalendarGUID) == "" {
		return nil, apperr.Usage("missing_calendar", "calendar GUID is required")
	}
	if strings.TrimSpace(in.Title) == "" {
		return nil, apperr.Usage("missing_title", "event title is required")
	}
	if !in.End.After(in.Start) {
		return nil, apperr.Usage("invalid_time_range", "event end time must be after start time")
	}
	tz := in.TZ
	if tz == "" {
		tz = "UTC"
	}
	cal, err := s.FindCalendar(ctx, now, tz, in.CalendarGUID)
	if err != nil {
		return nil, err
	}
	guid := newUpperUUID()
	duration := int(in.End.Sub(in.Start).Minutes())
	startList := toAppleDateArray(in.Start, true)
	endList := toAppleDateArray(in.End, false)
	nowList := toAppleDateArray(now, true)

	inviteeIDs := make([]string, 0, len(in.Invitees))
	payloadInvitees := make([]map[string]any, 0, len(in.Invitees))
	for _, email := range in.Invitees {
		email = strings.TrimSpace(email)
		if email == "" {
			continue
		}
		iguid := guid + ":" + email
		inviteeIDs = append(inviteeIDs, iguid)
		payloadInvitees = append(payloadInvitees, map[string]any{
			"guid":          iguid,
			"pGuid":         guid,
			"role":          "REQ-PARTICIPANT",
			"isOrganizer":   false,
			"email":         email,
			"inviteeStatus": "NEEDS-ACTION",
			"commonName":    "",
			"isMe":          false,
		})
	}

	alarmIDs := make([]string, 0, 1)
	payloadAlarms := make([]map[string]any, 0, 1)
	if in.AlarmMinutes > 0 {
		aguid := guid + ":" + strings.ToLower(newUpperUUID())
		alarmIDs = append(alarmIDs, aguid)
		payloadAlarms = append(payloadAlarms, map[string]any{
			"guid":            aguid,
			"pGuid":           guid,
			"messageType":     "message",
			"isLocationBased": false,
			"measurement": map[string]any{
				"before":  true,
				"weeks":   0,
				"days":    0,
				"hours":   0,
				"minutes": in.AlarmMinutes,
				"seconds": 0,
			},
		})
	}

	eventObj := map[string]any{
		"title":                           in.Title,
		"tz":                              tz,
		"icon":                            0,
		"duration":                        duration,
		"allDay":                          in.AllDay,
		"pGuid":                           cal.GUID,
		"guid":                            guid,
		"startDate":                       startList,
		"endDate":                         endList,
		"localStartDate":                  startList,
		"localEndDate":                    endList,
		"createdDate":                     nowList,
		"lastModifiedDate":                nowList,
		"extendedDetailsAreIncluded":      true,
		"recurrenceException":             false,
		"recurrenceMaster":                false,
		"hasAttachments":                  false,
		"readOnly":                        false,
		"transparent":                     false,
		"birthdayIsYearlessBday":          false,
		"birthdayShowAsCompany":           false,
		"shouldShowJunkUIWhenAppropriate": false,
		"location":                        in.Location,
		"url":                             "",
		"description":                     in.Description,
		"etag":                            "",
		"alarms":                          alarmIDs,
		"attachments":                     []any{},
		"invitees":                        inviteeIDs,
		"changeRecurring":                 nil,
	}

	payload := map[string]any{
		"Event":   eventObj,
		"Invitee": payloadInvitees,
		"Alarm":   payloadAlarms,
		"ClientState": map[string]any{
			"Collection": []map[string]any{{"guid": cal.GUID, "ctag": cal.CTag}},
		},
	}

	from, to := monthBounds(in.Start)
	q := calendarQuery(from, to, tz)
	u := fmt.Sprintf("%s/events/%s/%s?%s", s.rootURL, url.PathEscape(cal.GUID), url.PathEscape(guid), q.Encode())
	if _, err := doServiceRequest(ctx, s.authClient, http.MethodPost, u, payload, ""); err != nil {
		return nil, err
	}

	return &CalendarEvent{
		GUID:        guid,
		PGUID:       cal.GUID,
		Title:       in.Title,
		Location:    in.Location,
		Description: in.Description,
		AllDay:      in.AllDay,
		StartISO:    formatAppleDateISO(startList),
		EndISO:      formatAppleDateISO(endList),
		StartDate:   startList,
		EndDate:     endList,
		Duration:    duration,
		TZ:          tz,
		Invitees:    inviteeIDs,
		Alarms:      alarmIDs,
	}, nil
}

// RemoveEvent deletes an event from a calendar.
func (s *CalendarService) RemoveEvent(ctx context.Context, now time.Time, pguid, guid, tz string) error {
	if tz == "" {
		tz = "UTC"
	}
	cal, err := s.FindCalendar(ctx, now, tz, pguid)
	if err != nil {
		return err
	}
	detail, err := s.GetEventDetail(ctx, cal.GUID, guid, tz)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"Event":   map[string]any{},
		"Invitee": []any{},
		"Alarm":   []any{},
		"ClientState": map[string]any{
			"Collection": []map[string]any{{"guid": cal.GUID, "ctag": cal.CTag}},
		},
	}
	from, to := monthBounds(now)
	q := calendarQuery(from, to, tz)
	q.Set("methodOverride", "DELETE")
	if detail.ETag != "" {
		q.Set("ifMatch", detail.ETag)
	}
	u := fmt.Sprintf("%s/events/%s/%s?%s", s.rootURL, url.PathEscape(cal.GUID), url.PathEscape(guid), q.Encode())
	_, err = doServiceRequest(ctx, s.authClient, http.MethodPost, u, payload, "")
	return err
}

func monthBounds(t time.Time) (time.Time, time.Time) {
	first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	return first, last
}

func calendarQuery(from, to time.Time, tz string) url.Values {
	if tz == "" {
		tz = "UTC"
	}
	return url.Values{
		"lang":      {"en-us"},
		"usertz":    {tz},
		"startDate": {from.Format("2006-01-02")},
		"endDate":   {to.Format("2006-01-02")},
	}
}

// formatAppleDateISO converts Apple's [YYYYMMDD, Y, M, D, H, Min, ...] array to YYYY-MM-DDTHH:MM:00.
func formatAppleDateISO(arr []any) string {
	if len(arr) < 6 {
		return ""
	}
	y, ok1 := toInt(arr[1])
	m, ok2 := toInt(arr[2])
	d, ok3 := toInt(arr[3])
	h, ok4 := toInt(arr[4])
	min, ok5 := toInt(arr[5])
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || y == 0 || m == 0 || d == 0 {
		return ""
	}
	return fmt.Sprintf("%04d-%02d-%02dT%02d:%02d:00", y, m, d, h, min)
}

func toInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		return int(x), true
	case int:
		return x, true
	case int64:
		return int(x), true
	default:
		return 0, false
	}
}

func toAppleDateArray(dt time.Time, isStart bool) []any {
	elapsed := dt.Hour()*60 + dt.Minute()
	mins := elapsed
	if !isStart {
		mins = (1440 - elapsed) % 1440
	}
	return []any{
		dt.Format("20060102"),
		dt.Year(),
		int(dt.Month()),
		dt.Day(),
		dt.Hour(),
		dt.Minute(),
		mins,
	}
}

func newUpperUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08X-%04X-%04X-%04X-%012X",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func randomHexColor() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("#%02x%02x%02x", b[0], b[1], b[2])
}
