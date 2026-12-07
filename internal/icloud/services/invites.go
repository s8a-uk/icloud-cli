package services

import (
	"context"
	"encoding/json"

	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cloudkit"
)

const invitesContainer = "com.apple.icloud.events"

// InviteSummary summarizes one iCloud Invite event zone.
type InviteSummary struct {
	EventID         string         `json:"event_id"`
	Title           string         `json:"title,omitempty"`
	Notes           string         `json:"notes,omitempty"`
	HostDisplayName string         `json:"host_display_name,omitempty"`
	Owner           string         `json:"owner,omitempty"`
	IsPublished     bool           `json:"is_published,omitempty"`
	IsCancelled     bool           `json:"is_cancelled,omitempty"`
	Time            map[string]any `json:"time,omitempty"`
	Place           map[string]any `json:"place,omitempty"`
	ShareURL        string         `json:"share_url,omitempty"`
}

// InvitesService wraps CloudKit-backed iCloud Invites queries.
type InvitesService struct {
	ck *cloudkit.Client
}

// NewInvitesService creates an InvitesService backed by webservices.ckdatabasews.
func NewInvitesService(authClient *auth.Client) (*InvitesService, error) {
	ck, err := cloudkit.NewClient(authClient, invitesContainer, "private")
	if err != nil {
		return nil, err
	}
	return &InvitesService{ck: ck}, nil
}

// List enumerates Invite custom zones and looks up each event's EventDetails record.
func (s *InvitesService) List(ctx context.Context) ([]InviteSummary, error) {
	zones, err := s.ck.ListZones(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]InviteSummary, 0, len(zones))
	for _, z := range zones {
		name := z.ZoneID.ZoneName
		if name == "" || name == "_defaultZone" {
			continue
		}
		item := InviteSummary{
			EventID: name,
			Owner:   z.ZoneID.Owner,
		}
		recs, err := s.ck.Lookup(ctx, name, []string{"EventDetails:" + name})
		if err == nil && len(recs) > 0 {
			r := recs[0]
			item.Title = r.StringField("title")
			item.Notes = r.StringField("notes")
			item.HostDisplayName = r.StringField("hostDisplayName")
			item.IsPublished = r.IntField("isPublished") != 0
			item.IsCancelled = r.IntField("isCancelled") != 0
			if rawTime := decodeBase64IfPossible(r.StringField("time")); rawTime != "" {
				var m map[string]any
				if json.Unmarshal([]byte(rawTime), &m) == nil {
					item.Time = m
				}
			}
			if rawPlace := decodeBase64IfPossible(r.StringField("place")); rawPlace != "" {
				var m map[string]any
				if json.Unmarshal([]byte(rawPlace), &m) == nil {
					item.Place = m
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}
