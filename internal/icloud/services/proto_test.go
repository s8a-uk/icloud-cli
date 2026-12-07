package services

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"testing"
	"time"
)

func TestEncodeDecodeCRDTString(t *testing.T) {
	cases := []string{
		"Buy milk",
		"牛乳を買う🥛",
		"Multi\nline\tnote",
	}
	for _, tc := range cases {
		enc := encodeCRDTString(tc)
		got := decodeCRDTString(enc)
		if got != tc {
			t.Fatalf("decodeCRDTString(encodeCRDTString(%q)) = %q", tc, got)
		}
	}
}

func TestDecodeNoteBody(t *testing.T) {
	// Build a minimal NoteStoreProto -> Document (field 2) -> Note (field 3) -> note_text (field 2) + AttributeRun (field 5) -> AttachmentInfo (field 12)
	var attInfo []byte
	attInfo = appendProtoBytes(attInfo, 1, []byte("ATT-UUID-123"))
	attInfo = appendProtoBytes(attInfo, 2, []byte("public.jpeg"))

	var attrRun []byte
	attrRun = appendProtoVarint(attrRun, 1, 1)
	attrRun = appendProtoBytes(attrRun, 12, attInfo)

	var noteMsg []byte
	noteMsg = appendProtoBytes(noteMsg, 2, []byte("Hello Notes\n本文テスト"))
	noteMsg = appendProtoBytes(noteMsg, 5, attrRun)

	var docMsg []byte
	docMsg = appendProtoBytes(docMsg, 3, noteMsg)

	var storeMsg []byte
	storeMsg = appendProtoBytes(storeMsg, 2, docMsg)

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(storeMsg)
	_ = gz.Close()

	b64 := base64.StdEncoding.EncodeToString(gzBuf.Bytes())
	text, atts := decodeNoteBody(b64)
	if text != "Hello Notes\n本文テスト" {
		t.Fatalf("unexpected note text: %q", text)
	}
	if len(atts) != 1 || atts[0].Identifier != "ATT-UUID-123" || atts[0].TypeUTI != "public.jpeg" {
		t.Fatalf("unexpected attachments: %+v", atts)
	}
}

func TestAppleDateISO(t *testing.T) {
	dt := time.Date(2026, 12, 20, 10, 30, 0, 0, time.UTC)
	arr := toAppleDateArray(dt, true)
	got := formatAppleDateISO(arr)
	if got != "2026-12-20T10:30:00" {
		t.Fatalf("formatAppleDateISO = %q, want 2026-12-20T10:30:00", got)
	}
}
