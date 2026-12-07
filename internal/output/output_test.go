package output

import (
	"bytes"
	"strings"
	"testing"
)

func render(t *testing.T, data any, format Format) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Render(&buf, &Result{Data: data}, format, nil); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestTableRemovesControlCharacters(t *testing.T) {
	evil := "a\x1b]0;title\x07b\r\nfake\trow\u009b2J\x7f"

	list := render(t, []map[string]string{{"subject": evil}}, FormatTable)
	if strings.ContainsAny(list, "\x1b\x07\r\t\u009b\x7f") || strings.Count(list, "\n") != 2 {
		t.Errorf("list must be a header and one clean row: %q", list)
	}

	one := render(t, map[string]string{"body": "l1\r\nl2\x1b[2J"}, FormatTable)
	if want := "body  l1\nl2�[2J\n"; one != want {
		t.Errorf("single record = %q, want %q", one, want)
	}

	// A raw 0x9b byte is an 8-bit CSI on some terminals.
	if got := Clean("\x9b2J", true); got != "�2J" {
		t.Errorf("invalid UTF-8 = %q", got)
	}
}

func TestJSONKeepsControlCharactersEscaped(t *testing.T) {
	if got, want := render(t, map[string]string{"s": "a\x1b\r\n\tb"}, FormatNDJSON), `{"s":"a\u001b\r\n\tb"}`+"\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
