package services

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

// Request shapes follow what icloud.com Mail sends to mccgateway (as documented by pyicloud):
// JSON queries POSTed to /mailws2/v1/{geqs/query,message/list,message/get}.

// MailFolder is a mailbox or label.
type MailFolder struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	UIDValidity  int64  `json:"uid_validity,omitempty"`
	MessageCount int64  `json:"message_count"`
}

// MailMessage is a message's metadata (no body).
type MailMessage struct {
	ID            string `json:"id"`
	UID           int64  `json:"uid"`
	FolderID      string `json:"folder_id"`
	Subject       string `json:"subject"`
	From          string `json:"from,omitempty"`
	To            string `json:"to,omitempty"`
	Cc            string `json:"cc,omitempty"`
	Date          string `json:"date,omitempty"`
	Size          int64  `json:"size,omitempty"`
	HasAttachment bool   `json:"has_attachment"`
	parts         []mailPart
}

// MailBodyPart is one decoded text/plain or text/html part.
type MailBodyPart struct {
	ID      string `json:"id"`
	Content string `json:"content"`
}

// MailMessageDetail is a message with its headers and text parts.
type MailMessageDetail struct {
	MailMessage
	ContentType string         `json:"content_type"`
	Headers     string         `json:"headers"`
	Parts       []MailBodyPart `json:"parts"`
}

type mailPart struct {
	PartID      string `json:"partId"`
	ContentType string `json:"contentType"`
	Attach      bool   `json:"attach"`
}

// MailService wraps read-only Apple Mail (mccgateway) endpoints.
type MailService struct {
	authClient *auth.Client
	rootURL    string
}

// NewMailService creates a MailService from webservices.mccgateway.
func NewMailService(authClient *auth.Client) (*MailService, error) {
	ws, ok := authClient.Data.Webservices["mccgateway"]
	if !ok || ws.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "mccgateway webservice URL is not available in session").
			WithHint("iCloud Mail must be set up (an @icloud.com address); then run: icloud auth status --check")
	}
	return &MailService{
		authClient: authClient,
		rootURL:    strings.TrimRight(ws.URL, "/") + "/mailws2/v1",
	}, nil
}

var mailHeaderProperties = []any{
	"uid", "identifier", "mboxRef", "flags", "stateInternalDate", "rfc822Size", "hasAttachment", "parts",
	mailHeaderField("From"), mailHeaderField("To"), mailHeaderField("Cc"), mailHeaderField("Subject"),
}

func mailHeaderField(name string) map[string]any {
	return map[string]any{"type": "fieldOf", "property": "rfc822HeaderBytes", "value": name, "alias": strings.ToLower(name), "decoder": "encodedWords"}
}

func (s *MailService) post(ctx context.Context, path string, payload any, out any) error {
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.rootURL+"/"+path, payload, "")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return apperr.Server("invalid JSON response from mail "+path, 200)
	}
	return nil
}

// Folders lists active mailboxes and labels.
func (s *MailService) Folders(ctx context.Context) ([]MailFolder, error) {
	var resp struct {
		DomainObjects []struct {
			Identifier   string `json:"identifier"`
			Name         string `json:"name"`
			UIDValidity  int64  `json:"uidValidity"`
			MessageCount int64  `json:"messageCount"`
		} `json:"domainObjects"`
	}
	err := s.post(ctx, "geqs/query", map[string]any{
		"domain":        "mailbox",
		"includeLabels": true,
		"properties":    []string{"identifier", "name", "uidValidity", "messageCount"},
		"predicate":     map[string]any{"type": "eq", "expression": map[string]any{"type": "property", "property": "isMboxDeleted"}, "value": false},
	}, &resp)
	if err != nil {
		return nil, err
	}
	out := make([]MailFolder, 0, len(resp.DomainObjects))
	for _, f := range resp.DomainObjects {
		out = append(out, MailFolder{ID: f.Identifier, Name: f.Name, UIDValidity: f.UIDValidity, MessageCount: f.MessageCount})
	}
	return out, nil
}

// resolveFolder matches a folder by ID, or by name case-insensitively ("INBOX" matches "Inbox").
func (s *MailService) resolveFolder(ctx context.Context, query string) (MailFolder, error) {
	if query == "" {
		query = "INBOX"
	}
	folders, err := s.Folders(ctx)
	if err != nil {
		return MailFolder{}, err
	}
	for _, f := range folders {
		if f.ID == query {
			return f, nil
		}
	}
	for _, f := range folders {
		if strings.EqualFold(f.Name, query) {
			return f, nil
		}
	}
	return MailFolder{}, apperr.NotFound("mail_folder_not_found", fmt.Sprintf("mail folder %q not found", query)).
		WithHint("run: icloud mail folders")
}

// listQuery returns messages in folder, newest first, optionally narrowed to one message ID.
func (s *MailService) listQuery(ctx context.Context, folder MailFolder, limit int, messageID string) ([]MailMessage, error) {
	and := []any{map[string]any{"type": "eq", "expression": map[string]any{"type": "fieldOf", "property": "flags", "value": "DELETED"}, "value": false}}
	if messageID != "" {
		and = append(and, map[string]any{"type": "eq", "expression": map[string]any{"type": "property", "property": "identifier"}, "value": messageID})
	}
	var resp struct {
		DomainObjects []struct {
			Identifier string `json:"identifier"`
			UID        int64  `json:"uid"`
			MboxRef    struct {
				ID string `json:"id"`
			} `json:"mboxRef"`
			Subject           string     `json:"subject"`
			From              string     `json:"from"`
			To                string     `json:"to"`
			Cc                string     `json:"cc"`
			StateInternalDate float64    `json:"stateInternalDate"`
			RFC822Size        int64      `json:"rfc822Size"`
			HasAttachment     bool       `json:"hasAttachment"`
			Parts             []mailPart `json:"parts"`
		} `json:"domainObjects"`
	}
	err := s.post(ctx, "message/list", map[string]any{
		"domain":     "email",
		"properties": mailHeaderProperties,
		"predicate":  map[string]any{"type": "eq", "expression": map[string]any{"property": "mboxRef"}, "value": folder.ID, "and": and},
		"limit":      limit,
		"orderby":    map[string]any{"expressions": []any{map[string]any{"type": "property", "property": "stateInternalDate"}}, "ascending": false},
	}, &resp)
	if err != nil {
		return nil, err
	}
	out := make([]MailMessage, 0, len(resp.DomainObjects))
	for _, r := range resp.DomainObjects {
		if r.MboxRef.ID != folder.ID {
			return nil, apperr.Server("mail returned a message from another folder", 200)
		}
		m := MailMessage{
			ID: r.Identifier, UID: r.UID, FolderID: r.MboxRef.ID,
			Subject: r.Subject, From: r.From, To: r.To, Cc: r.Cc,
			Size: r.RFC822Size, HasAttachment: r.HasAttachment, parts: r.Parts,
		}
		if r.StateInternalDate > 0 {
			m.Date = time.Unix(int64(r.StateInternalDate), 0).UTC().Format(time.RFC3339)
		}
		out = append(out, m)
	}
	return out, nil
}

// ListMessages lists up to limit messages in a folder (ID or name, default INBOX), newest first.
func (s *MailService) ListMessages(ctx context.Context, folderQuery string, limit int) ([]MailMessage, error) {
	if limit <= 0 {
		limit = 25
	}
	folder, err := s.resolveFolder(ctx, folderQuery)
	if err != nil {
		return nil, err
	}
	return s.listQuery(ctx, folder, limit, "")
}

// GetMessage reads one message's headers and text parts without marking it read.
func (s *MailService) GetMessage(ctx context.Context, folderQuery, messageID string) (*MailMessageDetail, error) {
	folder, err := s.resolveFolder(ctx, folderQuery)
	if err != nil {
		return nil, err
	}
	msgs, err := s.listQuery(ctx, folder, 2, messageID)
	if err != nil {
		return nil, err
	}
	if len(msgs) != 1 || msgs[0].ID != messageID {
		return nil, apperr.NotFound("mail_message_not_found", fmt.Sprintf("message %q not found in folder %q", messageID, folder.Name))
	}
	msg := msgs[0]
	var partIDs []string
	for _, p := range msg.parts {
		ct := strings.ToLower(strings.TrimSpace(strings.SplitN(p.ContentType, ";", 2)[0]))
		if !p.Attach && (ct == "text/plain" || ct == "text/html") {
			partIDs = append(partIDs, p.PartID)
		}
	}
	detail := &MailMessageDetail{MailMessage: msg, Parts: []MailBodyPart{}}
	if len(partIDs) == 0 {
		return detail, nil
	}
	var resp struct {
		LongHeader  string `json:"longHeader"`
		ContentType string `json:"contentType"`
		Parts       []struct {
			GUID    string `json:"guid"`
			Content string `json:"content"`
		} `json:"parts"`
	}
	err = s.post(ctx, "message/get", map[string]any{
		"uid":            fmt.Sprintf("%d", msg.UID),
		"parts":          partIDs,
		"dontMarkAsRead": true,
		"sessionHeaders": map[string]any{"folder": folder.Name, "modseq": nil, "threadmodseq": nil, "condstore": 1, "qresync": 1, "threadmode": 1},
	}, &resp)
	if err != nil {
		return nil, err
	}
	detail.ContentType = resp.ContentType
	detail.Headers = resp.LongHeader
	for _, p := range resp.Parts {
		detail.Parts = append(detail.Parts, MailBodyPart{ID: p.GUID, Content: p.Content})
	}
	return detail, nil
}
