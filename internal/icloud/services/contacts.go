package services

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// Contact represents a contact record from /co/contacts.
type Contact struct {
	ContactID       string           `json:"contactId"`
	FirstName       string           `json:"firstName,omitempty"`
	MiddleName      string           `json:"middleName,omitempty"`
	LastName        string           `json:"lastName,omitempty"`
	NickName        string           `json:"nickName,omitempty"`
	CompanyName     string           `json:"companyName,omitempty"`
	JobTitle        string           `json:"jobTitle,omitempty"`
	Department      string           `json:"department,omitempty"`
	Birthday        string           `json:"birthday,omitempty"`
	Notes           string           `json:"notes,omitempty"`
	IsCompany       bool             `json:"isCompany,omitempty"`
	EmailAddresses  []map[string]any `json:"emailAddresses,omitempty"`
	Phones          []map[string]any `json:"phones,omitempty"`
	StreetAddresses []map[string]any `json:"streetAddresses,omitempty"`
	URLs            []map[string]any `json:"urls,omitempty"`
	Groups          []string         `json:"groups,omitempty"`
}

// ContactsService wraps Apple's /co endpoints.
type ContactsService struct {
	authClient *auth.Client
	rootURL    string
}

// NewContactsService creates a ContactsService using webservices.contacts.
func NewContactsService(authClient *auth.Client) (*ContactsService, error) {
	ws, ok := authClient.Data.Webservices["contacts"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "contacts webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	return &ContactsService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/") + "/co",
	}, nil
}

// List fetches all contacts using the /co/startup -> /co/contacts sequence.
func (s *ContactsService) List(ctx context.Context) ([]Contact, error) {
	q := url.Values{
		"locale":              {"en_US"},
		"order":               {"last,first"},
		"includePhoneNumbers": {"true"},
		"includePhotos":       {"false"},
	}
	startBody, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/startup?"+q.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	var startResp struct {
		PrefToken string `json:"prefToken"`
		SyncToken string `json:"syncToken"`
	}
	if err := json.Unmarshal(startBody, &startResp); err != nil {
		return nil, apperr.Server("invalid JSON response from /co/startup", 200)
	}

	q.Set("prefToken", startResp.PrefToken)
	q.Set("syncToken", startResp.SyncToken)
	q.Set("limit", "0")
	q.Set("offset", "0")

	listBody, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/contacts?"+q.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	var listResp struct {
		Contacts []Contact `json:"contacts"`
	}
	if err := json.Unmarshal(listBody, &listResp); err != nil {
		return nil, apperr.Server("invalid JSON response from /co/contacts", 200)
	}
	if listResp.Contacts == nil {
		return []Contact{}, nil
	}
	return listResp.Contacts, nil
}

// Search returns contacts matching query (case-insensitive) across name, company, notes, email, and phone fields.
func (s *ContactsService) Search(ctx context.Context, query string) ([]Contact, error) {
	all, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return all, nil
	}
	out := make([]Contact, 0)
	for _, c := range all {
		if contactMatches(c, needle) {
			out = append(out, c)
		}
	}
	return out, nil
}

func contactMatches(c Contact, needle string) bool {
	fields := []string{
		c.FirstName, c.MiddleName, c.LastName, c.NickName,
		c.CompanyName, c.JobTitle, c.Department, c.Notes, c.Birthday,
		strings.TrimSpace(c.FirstName + " " + c.LastName),
		strings.TrimSpace(c.LastName + " " + c.FirstName),
	}
	for _, f := range fields {
		if f != "" && strings.Contains(strings.ToLower(f), needle) {
			return true
		}
	}
	for _, m := range c.EmailAddresses {
		if v, ok := m["field"].(string); ok && strings.Contains(strings.ToLower(v), needle) {
			return true
		}
	}
	for _, m := range c.Phones {
		if v, ok := m["field"].(string); ok && strings.Contains(strings.ToLower(v), needle) {
			return true
		}
	}
	return false
}

// MeCard fetches the account owner's Me card from /co/mecard.
func (s *ContactsService) MeCard(ctx context.Context) (map[string]any, error) {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodGet, s.rootURL+"/mecard?"+url.Values{"locale": {"en_US"}, "order": {"last,first"}}.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, apperr.Server("invalid JSON response from /co/mecard", 200)
	}
	return out, nil
}
