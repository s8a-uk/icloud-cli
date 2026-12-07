package output

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

// Format controls how command results are rendered to stdout.
type Format string

const (
	FormatJSON   Format = "json"
	FormatNDJSON Format = "ndjson"
	FormatTable  Format = "table"
)

// Result is returned by every command's Run function.
type Result struct {
	Data    any      // map, struct, or slice of maps/structs
	Columns []string // optional default columns for table rendering
	RawText string   // optional verbatim stdout (used by completion)
}

// Render writes res to w according to format and optional field projection.
func Render(w io.Writer, res *Result, format Format, fields []string) error {
	if res == nil {
		return nil
	}
	if res.RawText != "" {
		_, err := io.WriteString(w, res.RawText)
		return err
	}

	normalized, err := toGeneric(res.Data)
	if err != nil {
		return apperr.Internal(err)
	}
	if len(fields) > 0 {
		normalized = project(normalized, fields)
	}

	switch format {
	case FormatJSON:
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		return enc.Encode(normalized)

	case FormatNDJSON:
		enc := json.NewEncoder(w)
		enc.SetEscapeHTML(false)
		if arr, ok := normalized.([]any); ok {
			for _, item := range arr {
				if err := enc.Encode(item); err != nil {
					return err
				}
			}
			return nil
		}
		return enc.Encode(normalized)

	case FormatTable:
		return renderTable(w, normalized, res.Columns, fields)

	default:
		return apperr.Usage("invalid_format", fmt.Sprintf("unsupported output format %q", format))
	}
}

func toGeneric(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func project(v any, fields []string) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = project(item, fields)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(fields))
		for _, f := range fields {
			if val, ok := lookupField(x, strings.Split(f, ".")); ok {
				out[f] = val
			}
		}
		return out
	default:
		return v
	}
}

func lookupField(m map[string]any, path []string) (any, bool) {
	cur := any(m)
	for _, seg := range path {
		cm, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := cm[seg]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func renderTable(w io.Writer, v any, defaultCols, fields []string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	defer tw.Flush()

	switch x := v.(type) {
	case []any:
		if len(x) == 0 {
			return nil
		}
		cols := pickColumns(x, defaultCols, fields)
		fmt.Fprintln(tw, strings.Join(upperSlice(cols), "\t"))
		for _, row := range x {
			m, ok := row.(map[string]any)
			if !ok {
				fmt.Fprintln(tw, Clean(formatScalar(row), false))
				continue
			}
			vals := make([]string, len(cols))
			for i, c := range cols {
				if val, exists := lookupField(m, strings.Split(c, ".")); exists {
					vals[i] = formatScalar(val)
				} else if val, exists := m[c]; exists {
					vals[i] = formatScalar(val)
				} else {
					vals[i] = "-"
				}
			}
			for i := range vals {
				vals[i] = Clean(vals[i], false)
			}
			fmt.Fprintln(tw, strings.Join(vals, "\t"))
		}
		return nil

	case map[string]any:
		keys := defaultCols
		if len(fields) > 0 {
			keys = fields
		}
		if len(keys) == 0 {
			keys = make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
		}
		for _, k := range keys {
			val, ok := x[k]
			if !ok {
				val, ok = lookupField(x, strings.Split(k, "."))
			}
			if !ok {
				continue
			}
			fmt.Fprintf(tw, "%s\t%s\n", Clean(k, false), Clean(formatScalar(val), true))
		}
		return nil

	default:
		fmt.Fprintln(tw, Clean(formatScalar(v), true))
		return nil
	}
}

func pickColumns(rows []any, defaultCols, fields []string) []string {
	if len(fields) > 0 {
		return fields
	}
	if len(defaultCols) > 0 {
		return defaultCols
	}
	seen := map[string]struct{}{}
	for _, r := range rows {
		if m, ok := r.(map[string]any); ok {
			for k := range m {
				seen[k] = struct{}{}
			}
		}
	}
	cols := make([]string, 0, len(seen))
	for k := range seen {
		cols = append(cols, k)
	}
	sort.Strings(cols)
	return cols
}

func upperSlice(in []string) []string {
	out := make([]string, len(in))
	for i, s := range in {
		out[i] = strings.ToUpper(Clean(s, false))
	}
	return out
}

// Clean replaces control characters, which could drive the terminal, in text that may come from
// other people (mail subjects, file names). multiline keeps newlines and tabs, for message bodies.
func Clean(s string, multiline bool) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			if multiline {
				return r
			}
			return ' '
		case r == '\r':
			if multiline {
				return -1
			}
			return ' '
		case unicode.IsControl(r):
			return unicode.ReplacementChar
		}
		return r
	}, s)
}

func formatScalar(v any) string {
	switch x := v.(type) {
	case nil:
		return "-"
	case string:
		return x
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprintf("%d", int64(x))
		}
		return fmt.Sprintf("%g", x)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Sprint(x)
		}
		return string(b)
	}
}
