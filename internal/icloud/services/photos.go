package services

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
	"github.com/s8a-uk/icloud-cli/internal/icloud/cloudkit"
)

const (
	photosContainer     = "com.apple.photos.cloud"
	photosZone          = "PrimarySync"
	photosAllIndexCount = "CPLAssetByAssetDateWithoutHiddenOrDeleted"
	photosMaxPageSize   = 100
)

// PhotoAlbum summarizes a CloudKit CPLAlbum record.
type PhotoAlbum struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	AlbumType int64  `json:"album_type"`
}

// PhotoAsset summarizes a paired CPLMaster + CPLAsset photo/video record.
type PhotoAsset struct {
	ID         string  `json:"id"`
	Filename   string  `json:"filename,omitempty"`
	ItemType   string  `json:"item_type,omitempty"`
	Width      int64   `json:"width,omitempty"`
	Height     int64   `json:"height,omitempty"`
	Size       int64   `json:"size,omitempty"`
	AssetDate  string  `json:"asset_date,omitempty"`
	AddedDate  string  `json:"added_date,omitempty"`
	IsFavorite bool    `json:"is_favorite,omitempty"`
	Duration   float64 `json:"duration,omitempty"`
}

// PhotoListOptions filters Photos queries by smart album or custom album ID.
type PhotoListOptions struct {
	Limit      int
	Offset     int
	SmartAlbum string // favorites, videos, screenshots, live, panoramas, slomo, timelapse, hidden, deleted
	AlbumID    string // custom album recordName
}

// PhotosService wraps CloudKit-backed iCloud Photos queries.
type PhotosService struct {
	authClient *auth.Client
	ck         *cloudkit.Client
}

// NewPhotosService constructs a PhotosService backed by webservices.ckdatabasews.
func NewPhotosService(authClient *auth.Client) (*PhotosService, error) {
	ck, err := cloudkit.NewClient(authClient, photosContainer, "private")
	if err != nil {
		return nil, err
	}
	return &PhotosService{authClient: authClient, ck: ck}, nil
}

// ListAlbums queries CPLAlbumByPositionLive records from the PrimarySync zone.
func (s *PhotosService) ListAlbums(ctx context.Context, limit int) ([]PhotoAlbum, error) {
	records, err := s.ck.Query(ctx, photosZone, "CPLAlbumByPositionLive", limit)
	if err != nil {
		return nil, err
	}
	out := make([]PhotoAlbum, 0, len(records))
	for _, r := range records {
		name := decodeBase64IfPossible(r.StringField("albumNameEnc"))
		if name == "" {
			name = r.RecordName
		}
		out = append(out, PhotoAlbum{
			ID:        r.RecordName,
			Name:      name,
			AlbumType: r.IntField("albumType"),
		})
	}
	return out, nil
}

// Count returns the total number of assets in the Photos library (or a named smart album).
func (s *PhotosService) Count(ctx context.Context, smartAlbum string) (int64, error) {
	idx, err := smartAlbumCountIndex(smartAlbum)
	if err != nil {
		return 0, err
	}
	return s.ck.BatchIndexCount(ctx, photosZone, idx)
}

// ListAssets queries paired CPLMaster + CPLAsset records from PrimarySync,
// supporting smart albums, custom album IDs, and automatic chunked pagination.
func (s *PhotosService) ListAssets(ctx context.Context, opts PhotoListOptions) ([]PhotoAsset, error) {
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	offset := opts.Offset
	if offset < 0 {
		offset = 0
	}

	recordType, extraFilters, err := resolvePhotoListQuery(opts.SmartAlbum, opts.AlbumID)
	if err != nil {
		return nil, err
	}

	out := make([]PhotoAsset, 0, min(limit, photosMaxPageSize))
	curOffset := offset
	for len(out) < limit {
		pageSize := min(limit-len(out), photosMaxPageSize)
		filters := []map[string]any{
			{
				"fieldName":  "direction",
				"comparator": "EQUALS",
				"fieldValue": map[string]any{"type": "STRING", "value": "ASCENDING"},
			},
			{
				"fieldName":  "startRank",
				"comparator": "EQUALS",
				"fieldValue": map[string]any{"type": "INT64", "value": curOffset},
			},
		}
		filters = append(filters, extraFilters...)

		spec := cloudkit.QuerySpec{
			RecordType: recordType,
			FilterBy:   filters,
			DesiredKeys: []string{
				"filenameEnc",
				"itemType",
				"resOriginalWidth",
				"resOriginalHeight",
				"resOriginalRes",
				"resJPEGFullRes",
				"masterRef",
				"assetDate",
				"addedDate",
				"isFavorite",
				"duration",
			},
		}
		records, err := s.ck.QueryWithSpec(ctx, photosZone, spec, pageSize*2)
		if err != nil {
			return nil, err
		}

		// Pair CPLAsset metadata with CPLMaster by masterRef -> recordName.
		assetsByMaster := make(map[string]cloudkit.Record)
		var masters []cloudkit.Record
		for _, r := range records {
			switch r.RecordType {
			case "CPLAsset":
				if ref := r.RefFieldName("masterRef"); ref != "" {
					assetsByMaster[ref] = r
				}
			case "CPLMaster", "":
				masters = append(masters, r)
			}
		}

		added := 0
		for _, m := range masters {
			pa := PhotoAsset{
				ID:       m.RecordName,
				Filename: decodeBase64IfPossible(m.StringField("filenameEnc")),
				ItemType: m.StringField("itemType"),
				Width:    m.IntField("resOriginalWidth"),
				Height:   m.IntField("resOriginalHeight"),
				Size:     m.AssetFieldSize("resOriginalRes"),
			}
			if a, ok := assetsByMaster[m.RecordName]; ok {
				if ts := a.IntField("assetDate"); ts > 0 {
					pa.AssetDate = time.UnixMilli(ts).UTC().Format(time.RFC3339)
				}
				if ts := a.IntField("addedDate"); ts > 0 {
					pa.AddedDate = time.UnixMilli(ts).UTC().Format(time.RFC3339)
				}
				pa.IsFavorite = a.IntField("isFavorite") != 0
				pa.Duration = a.FloatField("duration")
			}
			out = append(out, pa)
			added++
			if len(out) >= limit {
				break
			}
		}
		if added < pageSize {
			break
		}
		curOffset += added
	}
	return out, nil
}

// DownloadAsset looks up a CPLMaster record by ID and downloads its original (or JPEG) asset into dst.
func (s *PhotosService) DownloadAsset(ctx context.Context, recordName string, dst io.Writer) (filename string, written int64, err error) {
	recs, err := s.ck.Lookup(ctx, photosZone, []string{recordName})
	if err != nil {
		return "", 0, err
	}
	if len(recs) == 0 {
		return "", 0, apperr.NotFound("photo_not_found", fmt.Sprintf("photo asset %q not found", recordName))
	}
	rec := recs[0]
	filename = decodeBase64IfPossible(rec.StringField("filenameEnc"))
	if filename == "" {
		filename = recordName
	}
	dlURL := rec.AssetFieldURL("resOriginalRes")
	if dlURL == "" {
		dlURL = rec.AssetFieldURL("resJPEGFullRes")
	}
	if dlURL == "" {
		return filename, 0, apperr.NotFound("photo_url_missing", fmt.Sprintf("no download URL found on photo asset %q", recordName))
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return filename, 0, apperr.Internal(err)
	}
	resp, err := s.authClient.TransferHTTP().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return filename, 0, &apperr.Error{Code: "interrupted", Message: "photo download interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return filename, 0, apperr.Network("photo download failed", err)
	}
	defer resp.Body.Close()
	if err := mapServiceStatus(resp.StatusCode); err != nil {
		return filename, 0, err
	}
	n, err := io.Copy(dst, resp.Body)
	if err != nil {
		return filename, n, apperr.Network("failed writing photo file", err)
	}
	return filename, n, nil
}

func smartAlbumCountIndex(smart string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(smart)) {
	case "", "all", "library":
		return photosAllIndexCount, nil
	case "favorites":
		return "CPLAssetInSmartAlbumByAssetDate:Favorite", nil
	case "videos":
		return "CPLAssetInSmartAlbumByAssetDate:Video", nil
	case "screenshots":
		return "CPLAssetInSmartAlbumByAssetDate:Screenshot", nil
	case "live":
		return "CPLAssetInSmartAlbumByAssetDate:Live", nil
	case "panoramas":
		return "CPLAssetInSmartAlbumByAssetDate:Panorama", nil
	case "slomo", "slo-mo":
		return "CPLAssetInSmartAlbumByAssetDate:Slomo", nil
	case "timelapse", "time-lapse":
		return "CPLAssetInSmartAlbumByAssetDate:Timelapse", nil
	case "hidden":
		return "CPLAssetHiddenByAssetDate", nil
	case "deleted", "recently-deleted":
		return "CPLAssetDeletedByExpungedDate", nil
	default:
		return "", apperr.Usage("invalid_smart_album", fmt.Sprintf("unknown smart album %q (supported: favorites, videos, screenshots, live, panoramas, slomo, timelapse, hidden, deleted)", smart))
	}
}

func resolvePhotoListQuery(smart, albumID string) (string, []map[string]any, error) {
	if albumID != "" {
		return "CPLContainerRelationLiveByAssetDate", []map[string]any{
			{
				"fieldName":  "parentId",
				"comparator": "EQUALS",
				"fieldValue": map[string]any{"type": "STRING", "value": albumID},
			},
		}, nil
	}
	switch strings.ToLower(strings.TrimSpace(smart)) {
	case "", "all", "library":
		return "CPLAssetAndMasterByAssetDateWithoutHiddenOrDeleted", nil, nil
	case "favorites":
		return smartAlbumQuery("FAVORITE"), smartAlbumFilter("FAVORITE"), nil
	case "videos":
		return smartAlbumQuery("VIDEO"), smartAlbumFilter("VIDEO"), nil
	case "screenshots":
		return smartAlbumQuery("SCREENSHOT"), smartAlbumFilter("SCREENSHOT"), nil
	case "live":
		return smartAlbumQuery("LIVE"), smartAlbumFilter("LIVE"), nil
	case "panoramas":
		return smartAlbumQuery("PANORAMA"), smartAlbumFilter("PANORAMA"), nil
	case "slomo", "slo-mo":
		return smartAlbumQuery("SLOMO"), smartAlbumFilter("SLOMO"), nil
	case "timelapse", "time-lapse":
		return smartAlbumQuery("TIMELAPSE"), smartAlbumFilter("TIMELAPSE"), nil
	case "hidden":
		return "CPLAssetAndMasterHiddenByAssetDate", nil, nil
	case "deleted", "recently-deleted":
		return "CPLAssetAndMasterDeletedByExpungedDate", nil, nil
	default:
		return "", nil, apperr.Usage("invalid_smart_album", fmt.Sprintf("unknown smart album %q", smart))
	}
}

func smartAlbumQuery(_ string) string {
	return "CPLAssetAndMasterInSmartAlbumByAssetDate"
}

func smartAlbumFilter(name string) []map[string]any {
	return []map[string]any{
		{
			"fieldName":  "smartAlbum",
			"comparator": "EQUALS",
			"fieldValue": map[string]any{"type": "STRING", "value": name},
		},
	}
}

func decodeBase64IfPossible(s string) string {
	if s == "" {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return s
	}
	return string(b)
}
