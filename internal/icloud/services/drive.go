package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
	"github.com/s8a-uk/icloud-cli/internal/icloud/auth"
)

const (
	DriveRootID   = "FOLDER::com.apple.CloudDocs::root"
	DriveTrashID  = "FOLDER::com.apple.CloudDocs::TRASH_ROOT"
	CloudDocsZone = "com.apple.CloudDocs"
)

// DriveItem represents a folder or file entry in iCloud Drive.
type DriveItem struct {
	DriveWSID    string      `json:"drivewsid"`
	DocWSID      string      `json:"docwsid,omitempty"`
	Zone         string      `json:"zone,omitempty"`
	Name         string      `json:"name"`
	Extension    string      `json:"extension,omitempty"`
	Type         string      `json:"type"`
	ETag         string      `json:"etag,omitempty"`
	Size         int64       `json:"size,omitempty"`
	DateModified string      `json:"dateModified,omitempty"`
	DateChanged  string      `json:"dateChanged,omitempty"`
	Items        []DriveItem `json:"items,omitempty"`
}

// FullName returns the file name including extension when present.
func (d DriveItem) FullName() string {
	if d.Extension != "" && !strings.HasSuffix(strings.ToLower(d.Name), "."+strings.ToLower(d.Extension)) {
		return d.Name + "." + d.Extension
	}
	return d.Name
}

// DriveService wraps Apple's drivews and docws endpoints.
type DriveService struct {
	authClient *auth.Client
	driveRoot  string
	docRoot    string
}

// NewDriveService creates a DriveService from the session's webservices map.
func NewDriveService(authClient *auth.Client) (*DriveService, error) {
	driveWS, ok := authClient.Data.Webservices["drivews"]
	if !ok || driveWS.URL == "" {
		return nil, apperr.NotFound("webservice_unavailable", "drivews webservice URL is not available in session").
			WithHint("run: icloud auth status --check")
	}
	docWS := authClient.Data.Webservices["docws"]
	return &DriveService{
		authClient: authClient,
		driveRoot:  strings.TrimRight(driveWS.URL, "/"),
		docRoot:    strings.TrimRight(docWS.URL, "/"),
	}, nil
}

// GetNode fetches metadata and child items for a drivewsid.
func (s *DriveService) GetNode(ctx context.Context, drivewsID string) (*DriveItem, error) {
	payload := []map[string]any{
		{
			"drivewsid":   drivewsID,
			"partialData": false,
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/retrieveItemDetailsInFolders", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var list []DriveItem
	if err := json.Unmarshal(body, &list); err != nil || len(list) == 0 {
		return nil, apperr.Server("invalid JSON response from retrieveItemDetailsInFolders", 200)
	}
	return &list[0], nil
}

// ResolvePath walks slash-separated path segments starting at DriveRootID.
func (s *DriveService) ResolvePath(ctx context.Context, rawPath string) (*DriveItem, error) {
	trimmed := strings.Trim(strings.TrimSpace(rawPath), "/")
	cur, err := s.GetNode(ctx, DriveRootID)
	if err != nil {
		return nil, err
	}
	if trimmed == "" {
		return cur, nil
	}

	parts := strings.Split(trimmed, "/")
	for i, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		var found *DriveItem
		for j := range cur.Items {
			it := &cur.Items[j]
			if it.FullName() == seg || it.Name == seg {
				found = it
				break
			}
		}
		if found == nil {
			return nil, apperr.NotFound("drive_not_found", fmt.Sprintf("iCloud Drive path %q not found (missing %q)", rawPath, seg))
		}
		if i < len(parts)-1 || strings.EqualFold(found.Type, "FOLDER") {
			next, err := s.GetNode(ctx, found.DriveWSID)
			if err != nil {
				return nil, err
			}
			cur = next
		} else {
			cur = found
		}
	}
	return cur, nil
}

// Download streams a Drive file's bytes into dst and returns the number of bytes written.
func (s *DriveService) Download(ctx context.Context, item *DriveItem, dst io.Writer) (int64, error) {
	if s.docRoot == "" {
		return 0, apperr.NotFound("webservice_unavailable", "docws webservice URL is not available in session")
	}
	if item.DocWSID == "" {
		return 0, apperr.Usage("not_a_file", fmt.Sprintf("%q does not have a downloadable document ID", item.FullName()))
	}
	zone := item.Zone
	if zone == "" {
		zone = CloudDocsZone
	}
	q := url.Values{"document_id": {item.DocWSID}}
	metaURL := fmt.Sprintf("%s/ws/%s/download/by_id?%s", s.docRoot, url.PathEscape(zone), q.Encode())
	metaBody, err := doServiceRequest(ctx, s.authClient, http.MethodGet, metaURL, nil, "")
	if err != nil {
		return 0, err
	}

	var meta struct {
		DataToken *struct {
			URL string `json:"url"`
		} `json:"data_token"`
		PackageToken *struct {
			URL string `json:"url"`
		} `json:"package_token"`
	}
	if err := json.Unmarshal(metaBody, &meta); err != nil {
		return 0, apperr.Server("invalid JSON response from docws download", 200)
	}
	dlURL := ""
	if meta.DataToken != nil && meta.DataToken.URL != "" {
		dlURL = meta.DataToken.URL
	} else if meta.PackageToken != nil && meta.PackageToken.URL != "" {
		dlURL = meta.PackageToken.URL
	}
	if dlURL == "" {
		return 0, apperr.Server("download URL missing in docws response", 200)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, dlURL, nil)
	if err != nil {
		return 0, apperr.Internal(err)
	}
	resp, err := s.authClient.TransferHTTP().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return 0, &apperr.Error{Code: "interrupted", Message: "download interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return 0, apperr.Network("iCloud Drive download failed", err)
	}
	defer resp.Body.Close()
	if err := mapServiceStatus(resp.StatusCode); err != nil {
		return 0, err
	}
	n, err := io.Copy(dst, resp.Body)
	if err != nil {
		return n, apperr.Network("failed writing downloaded file", err)
	}
	return n, nil
}

// Upload uploads a file into parentFolder in iCloud Drive.
// content is streamed, never buffered; size must be its exact length.
func (s *DriveService) Upload(ctx context.Context, parentFolder *DriveItem, filename string, content io.Reader, size int64) (map[string]any, error) {
	if s.docRoot == "" {
		return nil, apperr.NotFound("webservice_unavailable", "docws webservice URL is not available in session")
	}
	zone := parentFolder.Zone
	if zone == "" {
		zone = CloudDocsZone
	}
	contentType := mime.TypeByExtension(filepath.Ext(filename))
	if idx := strings.IndexByte(contentType, ';'); idx >= 0 {
		contentType = strings.TrimSpace(contentType[:idx])
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	tokenQuery := ""
	if tok := s.authClient.Jar.WebAuthValidateToken(); tok != "" {
		tokenQuery = "?" + url.Values{"token": {tok}}.Encode()
	}

	// Step 1: request upload URL & document_id
	initPayload := map[string]any{
		"filename":     filename,
		"type":         "FILE",
		"content_type": contentType,
		"size":         size,
	}
	initURL := fmt.Sprintf("%s/ws/%s/upload/web%s", s.docRoot, url.PathEscape(zone), tokenQuery)
	initBody, err := doServiceRequest(ctx, s.authClient, http.MethodPost, initURL, initPayload, "text/plain")
	if err != nil {
		return nil, err
	}
	var initResp []struct {
		DocumentID string `json:"document_id"`
		URL        string `json:"url"`
	}
	if err := json.Unmarshal(initBody, &initResp); err != nil || len(initResp) == 0 || initResp[0].URL == "" {
		return nil, apperr.Server("invalid JSON response from docws upload/web", 200)
	}
	docID := initResp[0].DocumentID
	uploadURL := initResp[0].URL

	// Step 2: multipart POST file bytes to uploadURL, streaming the file between the
	// pre-rendered part header and closing boundary so Content-Length stays exact.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	if _, err := mw.CreateFormFile(filename, filename); err != nil {
		return nil, apperr.Internal(err)
	}
	headLen := mpBuf.Len()
	if err := mw.Close(); err != nil {
		return nil, apperr.Internal(err)
	}
	head, tail := mpBuf.Bytes()[:headLen], mpBuf.Bytes()[headLen:]
	body := io.MultiReader(bytes.NewReader(head), io.LimitReader(content, size), bytes.NewReader(tail))

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, uploadURL, body)
	if err != nil {
		return nil, apperr.Internal(err)
	}
	req.ContentLength = int64(len(head)) + size + int64(len(tail))
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", s.authClient.Endpoints.Home)
	req.Header.Set("Referer", s.authClient.Endpoints.Home+"/")

	resp, err := s.authClient.TransferHTTP().Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, &apperr.Error{Code: "interrupted", Message: "upload interrupted", ExitCode: apperr.ExitInterrupted, Err: err}
		}
		return nil, apperr.Network("iCloud Drive file upload failed", err)
	}
	defer resp.Body.Close()
	upBody, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, apperr.Network("failed to read upload response", err)
	}
	if err := mapServiceStatus(resp.StatusCode); err != nil {
		return nil, err
	}
	var upResp struct {
		SingleFile map[string]any `json:"singleFile"`
	}
	_ = json.Unmarshal(upBody, &upResp)

	// Step 3: commit document metadata
	nowMS := time.Now().UnixMilli()
	fileData := map[string]any{
		"signature":           upResp.SingleFile["fileChecksum"],
		"wrapping_key":        upResp.SingleFile["wrappingKey"],
		"reference_signature": upResp.SingleFile["referenceChecksum"],
		"size":                size,
	}
	if receipt, ok := upResp.SingleFile["receipt"].(string); ok && receipt != "" {
		fileData["receipt"] = receipt
	}
	updatePayload := map[string]any{
		"data":              fileData,
		"command":           "add_file",
		"create_short_guid": true,
		"document_id":       docID,
		"path": map[string]any{
			"starting_document_id": parentFolder.DocWSID,
			"path":                 filename,
		},
		"allow_conflict": true,
		"file_flags": map[string]any{
			"is_writable":   true,
			"is_executable": false,
			"is_hidden":     false,
		},
		"mtime": nowMS,
		"btime": nowMS,
	}
	updateURL := fmt.Sprintf("%s/ws/%s/update/documents%s", s.docRoot, url.PathEscape(zone), tokenQuery)
	commitBody, err := doServiceRequest(ctx, s.authClient, http.MethodPost, updateURL, updatePayload, "text/plain")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(commitBody, &out)
	if out == nil {
		out = map[string]any{}
	}
	out["document_id"] = docID
	return out, nil
}

// CreateFolder creates a folder under parentDriveWSID.
func (s *DriveService) CreateFolder(ctx context.Context, parentDriveWSID, name string) (map[string]any, error) {
	payload := map[string]any{
		"destinationDrivewsId": parentDriveWSID,
		"folders": []map[string]any{
			{
				"clientId": "FOLDER::UNKNOWN_ZONE::TempId-" + randomUUIDv4(),
				"name":     name,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/createFolders", payload, "text/plain")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

// Rename renames a Drive item.
func (s *DriveService) Rename(ctx context.Context, nodeID, etag, newName string) (map[string]any, error) {
	payload := map[string]any{
		"items": []map[string]any{
			{
				"drivewsid": nodeID,
				"etag":      etag,
				"name":      newName,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/renameItems", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

// Move moves a Drive item into destFolderDriveWSID.
func (s *DriveService) Move(ctx context.Context, nodeID, etag, destFolderDriveWSID string) (map[string]any, error) {
	payload := map[string]any{
		"destinationDrivewsId": destFolderDriveWSID,
		"items": []map[string]any{
			{
				"drivewsid": nodeID,
				"etag":      etag,
				"clientId":  nodeID,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/moveItems", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

// ListTrash returns items currently in iCloud Drive Trash.
func (s *DriveService) ListTrash(ctx context.Context) ([]DriveItem, error) {
	node, err := s.GetNode(ctx, DriveTrashID)
	if err != nil {
		return nil, err
	}
	if node.Items == nil {
		return []DriveItem{}, nil
	}
	return node.Items, nil
}

// FindTrashItem finds an item in Trash by exact drivewsid or name.
func (s *DriveService) FindTrashItem(ctx context.Context, query string) (*DriveItem, error) {
	items, err := s.ListTrash(ctx)
	if err != nil {
		return nil, err
	}
	for i := range items {
		if items[i].DriveWSID == query || items[i].FullName() == query || items[i].Name == query {
			return &items[i], nil
		}
	}
	return nil, apperr.NotFound("trash_item_not_found", fmt.Sprintf("iCloud Drive trash item %q not found", query))
}

// RecoverFromTrash restores a Drive item from Trash.
func (s *DriveService) RecoverFromTrash(ctx context.Context, nodeID, etag string) (map[string]any, error) {
	payload := map[string]any{
		"items": []map[string]any{
			{
				"drivewsid": nodeID,
				"etag":      etag,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/putBackItemsFromTrash", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

// DeleteForeverFromTrash permanently deletes an item from Trash.
func (s *DriveService) DeleteForeverFromTrash(ctx context.Context, nodeID, etag string) (map[string]any, error) {
	payload := map[string]any{
		"items": []map[string]any{
			{
				"drivewsid": nodeID,
				"etag":      etag,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/deleteItems", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

// MoveToTrash moves a Drive item to the Trash.
func (s *DriveService) MoveToTrash(ctx context.Context, nodeID, etag string) (map[string]any, error) {
	payload := map[string]any{
		"items": []map[string]any{
			{
				"drivewsid": nodeID,
				"etag":      etag,
				"clientId":  nodeID,
			},
		},
	}
	body, err := doServiceRequest(ctx, s.authClient, http.MethodPost, s.driveRoot+"/moveItemsToTrash", payload, "application/json")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	_ = json.Unmarshal(body, &out)
	return out, nil
}

func randomUUIDv4() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
