package services

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cloudkit"
)

const (
	notesContainer = "com.apple.notes"
	notesZone      = "Notes"
)

// NoteFolder summarizes a CloudKit Notes Folder record.
type NoteFolder struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// NoteSummary summarizes a CloudKit Note record.
type NoteSummary struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Snippet    string `json:"snippet,omitempty"`
	FolderID   string `json:"folder_id,omitempty"`
	ModifiedAt string `json:"modified_at,omitempty"`
	Locked     bool   `json:"locked,omitempty"`
}

// NoteDetail contains the full decoded body and metadata of an Apple Note.
type NoteDetail struct {
	ID          string           `json:"id"`
	Title       string           `json:"title"`
	Snippet     string           `json:"snippet,omitempty"`
	Body        string           `json:"body,omitempty"`
	FolderID    string           `json:"folder_id,omitempty"`
	ModifiedAt  string           `json:"modified_at,omitempty"`
	Locked      bool             `json:"locked,omitempty"`
	Attachments []NoteAttachment `json:"attachments,omitempty"`
}

// NotesService wraps CloudKit-backed iCloud Notes queries.
type NotesService struct {
	ck *cloudkit.Client
}

// NewNotesService creates a NotesService backed by webservices.ckdatabasews.
func NewNotesService(authClient *auth.Client) (*NotesService, error) {
	ck, err := cloudkit.NewClient(authClient, notesContainer, "private")
	if err != nil {
		return nil, err
	}
	return &NotesService{ck: ck}, nil
}

// Folders returns Notes folder records via /changes/zone.
func (s *NotesService) Folders(ctx context.Context, limit int) ([]NoteFolder, error) {
	recs, err := s.ck.ZoneChanges(ctx, notesZone, []string{"Folder"}, limit)
	if err != nil {
		return nil, err
	}
	out := make([]NoteFolder, 0, len(recs))
	for _, r := range recs {
		if r.RecordType != "" && r.RecordType != "Folder" {
			continue
		}
		title := decodeBase64IfPossible(r.StringField("TitleEncrypted"))
		if title == "" {
			title = r.StringField("Title")
		}
		if title == "" {
			title = r.RecordName
		}
		out = append(out, NoteFolder{ID: r.RecordName, Title: title})
	}
	return out, nil
}

// Notes returns recent Note records via the SearchIndexes recents index, optionally filtered by folder ID or title.
func (s *NotesService) Notes(ctx context.Context, folderFilter string, limit int) ([]NoteSummary, error) {
	var targetFolderID string
	if f := strings.TrimSpace(folderFilter); f != "" {
		targetFolderID = f
		if folders, err := s.Folders(ctx, 200); err == nil {
			for _, fld := range folders {
				if fld.ID == f || strings.EqualFold(fld.Title, f) {
					targetFolderID = fld.ID
					break
				}
			}
		}
	}

	queryLimit := limit
	if queryLimit <= 0 {
		queryLimit = 50
	}
	if targetFolderID != "" && queryLimit < 200 {
		queryLimit = 200
	}

	spec := cloudkit.QuerySpec{
		RecordType: "SearchIndexes",
		FilterBy: []map[string]any{
			{
				"comparator": "EQUALS",
				"fieldName":  "indexName",
				"fieldValue": map[string]any{"type": "STRING", "value": "recents"},
			},
		},
		SortBy: []map[string]any{
			{"fieldName": "modTime", "ascending": false},
		},
	}
	recs, err := s.ck.QueryWithSpec(ctx, notesZone, spec, queryLimit)
	if err != nil {
		return nil, err
	}
	out := make([]NoteSummary, 0, len(recs))
	for _, r := range recs {
		folderID := extractNoteFolderID(r)
		if targetFolderID != "" && folderID != targetFolderID {
			continue
		}
		out = append(out, noteSummaryFromRecord(r))
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

// GetNote fetches a single Note record by recordName and decodes its gzip+protobuf body text.
func (s *NotesService) GetNote(ctx context.Context, recordName string) (*NoteDetail, error) {
	recordName = strings.TrimSpace(recordName)
	if recordName == "" {
		return nil, apperr.Usage("missing_note_id", "note ID is required")
	}
	recs, err := s.ck.Lookup(ctx, notesZone, []string{recordName})
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 || recs[0].ServerErrorCode != "" {
		return nil, apperr.NotFound("note_not_found", fmt.Sprintf("note %q not found", recordName)).
			WithHint("run: icloud notes list")
	}
	r := recs[0]
	sum := noteSummaryFromRecord(r)
	bodyText, attachments := decodeNoteBody(r.StringField("TextDataEncrypted"))
	if bodyText == "" {
		bodyText = decodeBase64IfPossible(r.StringField("TextData"))
	}
	return &NoteDetail{
		ID:          sum.ID,
		Title:       sum.Title,
		Snippet:     sum.Snippet,
		Body:        bodyText,
		FolderID:    sum.FolderID,
		ModifiedAt:  sum.ModifiedAt,
		Locked:      sum.Locked,
		Attachments: attachments,
	}, nil
}

func noteSummaryFromRecord(r cloudkit.Record) NoteSummary {
	title := decodeBase64IfPossible(r.StringField("TitleEncrypted"))
	if title == "" {
		title = r.StringField("Title")
	}
	if title == "" {
		title = r.RecordName
	}
	snippet := decodeBase64IfPossible(r.StringField("SnippetEncrypted"))
	locked := r.IntField("IsPasswordProtected") != 0 || r.IntField("PasswordProtected") != 0 || r.StringField("CryptoInitializationVector") != ""
	var modISO string
	if ts := r.IntField("modTime"); ts > 0 {
		modISO = time.UnixMilli(ts).UTC().Format(time.RFC3339)
	} else if r.Modified != nil && r.Modified.Timestamp > 0 {
		modISO = time.UnixMilli(r.Modified.Timestamp).UTC().Format(time.RFC3339)
	}
	return NoteSummary{
		ID:         r.RecordName,
		Title:      title,
		Snippet:    snippet,
		FolderID:   extractNoteFolderID(r),
		ModifiedAt: modISO,
		Locked:     locked,
	}
}

func extractNoteFolderID(r cloudkit.Record) string {
	if id := r.RefFieldName("Folders"); id != "" {
		return id
	}
	if id := r.RefFieldName("Folder"); id != "" {
		return id
	}
	// Folders can also be a REFERENCE_LIST
	if f, ok := r.Fields["Folders"]; ok {
		if arr, ok := f["value"].([]any); ok && len(arr) > 0 {
			if m, ok := arr[0].(map[string]any); ok {
				if rn, ok := m["recordName"].(string); ok {
					return rn
				}
			}
		}
	}
	return ""
}
