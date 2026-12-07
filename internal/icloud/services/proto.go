package services

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"io"
	"strings"
	"unicode/utf16"
)

// NoteAttachment identifies an attachment embedded inside an Apple Note's protobuf body.
type NoteAttachment struct {
	Identifier string `json:"identifier"`
	TypeUTI    string `json:"type_uti,omitempty"`
}

// decompressBlob tries gzip, zlib, and raw deflate, returning the original bytes if uncompressed.
func decompressBlob(raw []byte) []byte {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		if r, err := gzip.NewReader(bytes.NewReader(raw)); err == nil {
			defer r.Close()
			if out, err := io.ReadAll(io.LimitReader(r, 8<<20)); err == nil {
				return out
			}
		}
	}
	if r, err := zlib.NewReader(bytes.NewReader(raw)); err == nil {
		defer r.Close()
		if out, err := io.ReadAll(io.LimitReader(r, 8<<20)); err == nil {
			return out
		}
	}
	fr := flate.NewReader(bytes.NewReader(raw))
	defer fr.Close()
	if out, err := io.ReadAll(io.LimitReader(fr, 8<<20)); err == nil && len(out) > 0 {
		return out
	}
	return raw
}

func decodeBase64Flexible(s string) ([]byte, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, true
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, true
	}
	return nil, false
}

// walkProto invokes fn for each protobuf field (fieldNum, wireType, rawValueBytes) in data.
// For wireType 2 (length-delimited), val is the payload slice; for others it is nil.
func walkProto(data []byte, fn func(fieldNum uint64, wireType uint64, val []byte)) {
	pos := 0
	n := len(data)
	for pos < n {
		tag, read := binary.Uvarint(data[pos:])
		if read <= 0 {
			return
		}
		pos += read
		fieldNum := tag >> 3
		wireType := tag & 0x7
		switch wireType {
		case 0: // varint
			_, vr := binary.Uvarint(data[pos:])
			if vr <= 0 {
				return
			}
			pos += vr
			fn(fieldNum, wireType, nil)
		case 1: // 64-bit
			if pos+8 > n {
				return
			}
			pos += 8
			fn(fieldNum, wireType, nil)
		case 2: // length-delimited
			l, lr := binary.Uvarint(data[pos:])
			if lr <= 0 || pos+lr+int(l) > n {
				return
			}
			pos += lr
			val := data[pos : pos+int(l)]
			pos += int(l)
			fn(fieldNum, wireType, val)
		case 5: // 32-bit
			if pos+4 > n {
				return
			}
			pos += 4
			fn(fieldNum, wireType, nil)
		default:
			return
		}
	}
}

// decodeNoteBody decodes Apple Notes' base64+gzip NoteStoreProto (TextDataEncrypted)
// into plain text and embedded attachment metadata.
func decodeNoteBody(b64 string) (string, []NoteAttachment) {
	raw, ok := decodeBase64Flexible(b64)
	if !ok || len(raw) == 0 {
		return "", nil
	}
	docBytes := decompressBlob(raw)

	var text string
	var attachments []NoteAttachment
	seen := map[string]bool{}

	// NoteStoreProto.document (field 2) -> Document.note (field 3) -> Note.note_text (field 2), attribute_run (field 5)
	walkProto(docBytes, func(fn, wt uint64, val []byte) {
		if fn != 2 || wt != 2 {
			return
		}
		walkProto(val, func(fn2, wt2 uint64, val2 []byte) {
			if fn2 != 3 || wt2 != 2 {
				return
			}
			walkProto(val2, func(fn3, wt3 uint64, val3 []byte) {
				if wt3 != 2 {
					return
				}
				switch fn3 {
				case 2:
					if text == "" {
						text = string(val3)
					}
				case 5:
					// AttributeRun.attachment_info (field 12)
					walkProto(val3, func(fn4, wt4 uint64, val4 []byte) {
						if fn4 != 12 || wt4 != 2 {
							return
						}
						var ident, uti string
						walkProto(val4, func(fn5, wt5 uint64, val5 []byte) {
							if wt5 != 2 {
								return
							}
							if fn5 == 1 {
								ident = string(val5)
							} else if fn5 == 2 {
								uti = string(val5)
							}
						})
						if ident != "" || uti != "" {
							key := ident + "\x00" + uti
							if !seen[key] {
								seen[key] = true
								attachments = append(attachments, NoteAttachment{Identifier: ident, TypeUTI: uti})
							}
						}
					})
				}
			})
		})
	})
	return text, attachments
}

// decodeCRDTString decodes an Apple Reminders topotext CRDT document (TitleDocument / NotesDocument).
func decodeCRDTString(b64 string) string {
	raw, ok := decodeBase64Flexible(b64)
	if !ok || len(raw) == 0 {
		return ""
	}
	data := decompressBlob(raw)

	// Path 1: versioned_document.Document (field 2: Version) -> Version (field 3: data) -> topotext.String (field 2: string)
	var out string
	walkProto(data, func(fn, wt uint64, val []byte) {
		if out != "" || fn != 2 || wt != 2 {
			return
		}
		walkProto(val, func(fn2, wt2 uint64, val2 []byte) {
			if out != "" || fn2 != 3 || wt2 != 2 {
				return
			}
			walkProto(val2, func(fn3, wt3 uint64, val3 []byte) {
				if out == "" && fn3 == 2 && wt3 == 2 {
					out = string(val3)
				}
			})
		})
	})
	if out != "" {
		return out
	}

	// Path 2: Version directly (field 3: data) -> topotext.String (field 2)
	walkProto(data, func(fn, wt uint64, val []byte) {
		if out != "" || fn != 3 || wt != 2 {
			return
		}
		walkProto(val, func(fn2, wt2 uint64, val2 []byte) {
			if out == "" && fn2 == 2 && wt2 == 2 {
				out = string(val2)
			}
		})
	})
	if out != "" {
		return out
	}

	// Path 3: topotext.String directly (field 2)
	walkProto(data, func(fn, wt uint64, val []byte) {
		if out == "" && fn == 2 && wt == 2 {
			out = string(val)
		}
	})
	return out
}

func appendProtoVarint(dst []byte, fieldNum uint64, v uint64) []byte {
	dst = binary.AppendUvarint(dst, fieldNum<<3)
	dst = binary.AppendUvarint(dst, v)
	return dst
}

func appendProtoBytes(dst []byte, fieldNum uint64, b []byte) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(b)))
	return append(dst, b...)
}

// encodeCRDTString builds a gzip-compressed base64 versioned_document.Document wrapping a topotext.String.
func encodeCRDTString(text string) string {
	utf16Len := uint64(len(utf16.Encode([]rune(text))))

	var strMsg []byte
	strMsg = appendProtoBytes(strMsg, 2, []byte(text))

	// Minimal sentinel substring + content substring + terminal substring
	var sentinel []byte
	var zeroID []byte
	zeroID = appendProtoVarint(zeroID, 1, 0)
	zeroID = appendProtoVarint(zeroID, 2, 0)
	sentinel = appendProtoBytes(sentinel, 1, zeroID)
	sentinel = appendProtoVarint(sentinel, 2, 0)
	sentinel = appendProtoBytes(sentinel, 3, zeroID)
	sentinel = appendProtoVarint(sentinel, 5, 1)
	strMsg = appendProtoBytes(strMsg, 3, sentinel)

	if utf16Len > 0 {
		var contentID []byte
		contentID = appendProtoVarint(contentID, 1, 1)
		contentID = appendProtoVarint(contentID, 2, 0)
		var content []byte
		content = appendProtoBytes(content, 1, contentID)
		content = appendProtoVarint(content, 2, utf16Len)
		content = appendProtoBytes(content, 3, contentID)
		content = appendProtoVarint(content, 5, 2)
		strMsg = appendProtoBytes(strMsg, 3, content)
	}

	var termID []byte
	termID = appendProtoVarint(termID, 1, 0)
	termID = appendProtoVarint(termID, 2, 0xFFFFFFFF)
	var term []byte
	term = appendProtoBytes(term, 1, termID)
	term = appendProtoVarint(term, 2, 0)
	term = appendProtoBytes(term, 3, termID)
	strMsg = appendProtoBytes(strMsg, 3, term)

	var verMsg []byte
	verMsg = appendProtoVarint(verMsg, 1, 0)
	verMsg = appendProtoVarint(verMsg, 2, 0)
	verMsg = appendProtoBytes(verMsg, 3, strMsg)

	var docMsg []byte
	docMsg = appendProtoVarint(docMsg, 1, 0)
	docMsg = appendProtoBytes(docMsg, 2, verMsg)

	var gzBuf bytes.Buffer
	gz := gzip.NewWriter(&gzBuf)
	_, _ = gz.Write(docMsg)
	_ = gz.Close()
	return base64.StdEncoding.EncodeToString(gzBuf.Bytes())
}
