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
	remindersContainer = "com.apple.reminders"
	remindersZone      = "Reminders"
)

// ReminderList summarizes a CloudKit Reminders List record.
type ReminderList struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Count int64  `json:"count,omitempty"`
}

// ReminderItem summarizes a CloudKit Reminder record.
type ReminderItem struct {
	ID        string `json:"id"`
	ListID    string `json:"list_id,omitempty"`
	Title     string `json:"title"`
	Notes     string `json:"notes,omitempty"`
	DueDate   string `json:"due_date,omitempty"`
	Completed bool   `json:"completed"`
	Flagged   bool   `json:"flagged,omitempty"`
	AllDay    bool   `json:"all_day,omitempty"`
	Priority  int64  `json:"priority,omitempty"`
}

// ReminderListOptions filters reminders returned by Reminders().
type ReminderListOptions struct {
	List             string
	IncludeCompleted bool
	Limit            int
}

// ReminderAddInput holds fields for creating a new reminder.
type ReminderAddInput struct {
	List     string
	Title    string
	Notes    string
	Priority int64
	DueDate  *time.Time
}

// RemindersService wraps CloudKit-backed iCloud Reminders queries and mutations.
type RemindersService struct {
	ck *cloudkit.Client
}

// NewRemindersService creates a RemindersService backed by webservices.ckdatabasews.
func NewRemindersService(authClient *auth.Client) (*RemindersService, error) {
	ck, err := cloudkit.NewClient(authClient, remindersContainer, "private")
	if err != nil {
		return nil, err
	}
	return &RemindersService{ck: ck}, nil
}

// Lists returns all Reminders lists via /changes/zone.
func (s *RemindersService) Lists(ctx context.Context, limit int) ([]ReminderList, error) {
	recs, err := s.ck.ZoneChanges(ctx, remindersZone, []string{"List"}, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ReminderList, 0, len(recs))
	for _, r := range recs {
		if r.RecordType != "" && r.RecordType != "List" {
			continue
		}
		if r.IntField("Deleted") != 0 {
			continue
		}
		name := r.StringField("Name")
		if name == "" {
			name = r.StringField("Title")
		}
		if name == "" {
			name = r.RecordName
		}
		out = append(out, ReminderList{
			ID:    r.RecordName,
			Name:  name,
			Color: r.StringField("Color"),
			Count: r.IntField("Count"),
		})
	}
	return out, nil
}

// Reminders returns Reminder records from the Reminders zone via /changes/zone.
func (s *RemindersService) Reminders(ctx context.Context, opts ReminderListOptions) ([]ReminderItem, error) {
	var targetListID string
	if l := strings.TrimSpace(opts.List); l != "" {
		targetListID = l
		if lists, err := s.Lists(ctx, 200); err == nil {
			for _, lst := range lists {
				if lst.ID == l || strings.EqualFold(lst.Name, l) {
					targetListID = lst.ID
					break
				}
			}
		}
	}

	fetchLimit := opts.Limit
	if fetchLimit <= 0 {
		fetchLimit = 50
	}
	if targetListID != "" || !opts.IncludeCompleted {
		if fetchLimit < 500 {
			fetchLimit = 500
		}
	}

	recs, err := s.ck.ZoneChanges(ctx, remindersZone, []string{"Reminder"}, fetchLimit)
	if err != nil {
		return nil, err
	}
	out := make([]ReminderItem, 0, len(recs))
	for _, r := range recs {
		if r.RecordType != "" && r.RecordType != "Reminder" {
			continue
		}
		if r.IntField("Deleted") != 0 {
			continue
		}
		item := reminderFromRecord(r)
		if !opts.IncludeCompleted && item.Completed {
			continue
		}
		if targetListID != "" && item.ListID != targetListID {
			continue
		}
		out = append(out, item)
		if opts.Limit > 0 && len(out) >= opts.Limit {
			break
		}
	}
	return out, nil
}

// AddReminder creates a new CloudKit Reminder record.
func (s *RemindersService) AddReminder(ctx context.Context, in ReminderAddInput) (*ReminderItem, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return nil, apperr.Usage("missing_title", "reminder title is required")
	}
	var listID string
	if l := strings.TrimSpace(in.List); l != "" {
		listID = l
		if lists, err := s.Lists(ctx, 200); err == nil {
			for _, lst := range lists {
				if lst.ID == l || strings.EqualFold(lst.Name, l) {
					listID = lst.ID
					break
				}
			}
		}
	}

	nowMs := time.Now().UTC().UnixMilli()
	recName := "Reminder/" + newUpperUUID()
	fields := map[string]any{
		"TitleDocument":    map[string]any{"type": "ENCRYPTED_BYTES", "value": encodeCRDTString(title)},
		"Completed":        map[string]any{"type": "INT64", "value": 0},
		"Deleted":          map[string]any{"type": "INT64", "value": 0},
		"Priority":         map[string]any{"type": "INT64", "value": in.Priority},
		"Flagged":          map[string]any{"type": "INT64", "value": 0},
		"CreationDate":     map[string]any{"type": "TIMESTAMP", "value": nowMs},
		"LastModifiedDate": map[string]any{"type": "TIMESTAMP", "value": nowMs},
	}
	if strings.TrimSpace(in.Notes) != "" {
		fields["NotesDocument"] = map[string]any{"type": "ENCRYPTED_BYTES", "value": encodeCRDTString(in.Notes)}
	}
	if listID != "" {
		fields["List"] = map[string]any{
			"type": "REFERENCE",
			"value": map[string]any{
				"recordName": listID,
				"action":     "NONE",
			},
		}
	}
	var dueISO string
	if in.DueDate != nil {
		fields["DueDate"] = map[string]any{"type": "TIMESTAMP", "value": in.DueDate.UTC().UnixMilli()}
		fields["TimeZone"] = map[string]any{"type": "STRING", "value": "UTC"}
		dueISO = in.DueDate.UTC().Format(time.RFC3339)
	}

	ops := []map[string]any{
		{
			"operationType": "create",
			"record": map[string]any{
				"recordName": recName,
				"recordType": "Reminder",
				"fields":     fields,
			},
		},
	}
	if _, err := s.ck.Modify(ctx, remindersZone, ops); err != nil {
		return nil, err
	}
	return &ReminderItem{
		ID:        recName,
		ListID:    listID,
		Title:     title,
		Notes:     in.Notes,
		DueDate:   dueISO,
		Completed: false,
		Priority:  in.Priority,
	}, nil
}

// CompleteReminder marks a reminder as completed (or uncompleted).
func (s *RemindersService) CompleteReminder(ctx context.Context, reminderID string, completed bool) (*ReminderItem, error) {
	rec, err := s.lookupReminder(ctx, reminderID)
	if err != nil {
		return nil, err
	}
	nowMs := time.Now().UTC().UnixMilli()
	compVal := int64(0)
	if completed {
		compVal = 1
	}
	fields := map[string]any{
		"Completed":        map[string]any{"type": "INT64", "value": compVal},
		"LastModifiedDate": map[string]any{"type": "TIMESTAMP", "value": nowMs},
	}
	if completed {
		fields["CompletionDate"] = map[string]any{"type": "TIMESTAMP", "value": nowMs}
	}
	ops := []map[string]any{
		{
			"operationType": "update",
			"record": map[string]any{
				"recordName":      rec.RecordName,
				"recordType":      "Reminder",
				"recordChangeTag": rec.RecordTag,
				"fields":          fields,
			},
		},
	}
	if _, err := s.ck.Modify(ctx, remindersZone, ops); err != nil {
		return nil, err
	}
	item := reminderFromRecord(*rec)
	item.Completed = completed
	return &item, nil
}

// DeleteReminder soft-deletes a CloudKit Reminder record.
func (s *RemindersService) DeleteReminder(ctx context.Context, reminderID string) error {
	rec, err := s.lookupReminder(ctx, reminderID)
	if err != nil {
		return err
	}
	nowMs := time.Now().UTC().UnixMilli()
	ops := []map[string]any{
		{
			"operationType": "update",
			"record": map[string]any{
				"recordName":      rec.RecordName,
				"recordType":      "Reminder",
				"recordChangeTag": rec.RecordTag,
				"fields": map[string]any{
					"Deleted":          map[string]any{"type": "INT64", "value": 1},
					"LastModifiedDate": map[string]any{"type": "TIMESTAMP", "value": nowMs},
				},
			},
		},
	}
	_, err = s.ck.Modify(ctx, remindersZone, ops)
	return err
}

func (s *RemindersService) lookupReminder(ctx context.Context, reminderID string) (*cloudkit.Record, error) {
	id := strings.TrimSpace(reminderID)
	if id == "" {
		return nil, apperr.Usage("missing_reminder_id", "reminder ID is required")
	}
	if !strings.HasPrefix(id, "Reminder/") {
		id = "Reminder/" + id
	}
	recs, err := s.ck.Lookup(ctx, remindersZone, []string{id})
	if err != nil {
		return nil, err
	}
	if len(recs) == 0 || recs[0].ServerErrorCode != "" {
		return nil, apperr.NotFound("reminder_not_found", fmt.Sprintf("reminder %q not found", reminderID)).
			WithHint("run: icloud reminders list")
	}
	return &recs[0], nil
}

func reminderFromRecord(r cloudkit.Record) ReminderItem {
	title := decodeCRDTString(r.StringField("TitleDocument"))
	if title == "" {
		title = r.StringField("Title")
	}
	if title == "" {
		title = r.RecordName
	}
	notes := decodeCRDTString(r.StringField("NotesDocument"))
	if notes == "" {
		notes = r.StringField("Notes")
	}
	var dueISO string
	if dueMs := r.IntField("DueDate"); dueMs > 0 {
		dueISO = time.UnixMilli(dueMs).UTC().Format(time.RFC3339)
	}
	return ReminderItem{
		ID:        r.RecordName,
		ListID:    r.RefFieldName("List"),
		Title:     title,
		Notes:     notes,
		DueDate:   dueISO,
		Completed: r.IntField("Completed") != 0,
		Flagged:   r.IntField("Flagged") != 0,
		AllDay:    r.IntField("AllDay") != 0,
		Priority:  r.IntField("Priority"),
	}
}
