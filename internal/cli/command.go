package cli

import (
	"context"

	"github.com/s8a-uk/icloud-cli/internal/output"
)

// SchemaVersion is bumped on breaking changes to the public CLI contract.
const SchemaVersion = 1

// FlagType identifies a flag's value type.
type FlagType string

const (
	FlagString FlagType = "string"
	FlagBool   FlagType = "bool"
)

// Flag defines a CLI flag on a command or globally.
type Flag struct {
	Name        string   `json:"name"`
	Short       string   `json:"short,omitempty"`
	Type        FlagType `json:"type"`
	Default     string   `json:"default,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	Description string   `json:"description"`
}

// Arg defines a positional argument.
type Arg struct {
	Name        string   `json:"name"`
	Required    bool     `json:"required"`
	Variadic    bool     `json:"variadic,omitempty"`
	Values      []string `json:"values,omitempty"`
	Description string   `json:"description"`
}

// Command defines a node in the CLI command tree.
type Command struct {
	Name        string                                                             `json:"name"`
	Summary     string                                                             `json:"summary"`
	Description string                                                             `json:"description,omitempty"`
	Args        []Arg                                                              `json:"args,omitempty"`
	Flags       []Flag                                                             `json:"flags,omitempty"`
	Fields      []string                                                           `json:"fields,omitempty"`
	Subcommands []*Command                                                         `json:"subcommands,omitempty"`
	Run         func(ctx context.Context, inv *Invocation) (*output.Result, error) `json:"-"`
}

// Invocation holds parsed flags, positional arguments, and runtime hooks.
type Invocation struct {
	Command     *Command
	Path        []string
	Flags       map[string]string
	BoolFlags   map[string]bool
	Args        []string
	GlobalFlags map[string]string
	GlobalBools map[string]bool
	Env         any // injected *app.Runtime
}

func (inv *Invocation) String(name string) string {
	if v, ok := inv.Flags[name]; ok {
		return v
	}
	if v, ok := inv.GlobalFlags[name]; ok {
		return v
	}
	return ""
}

func (inv *Invocation) Bool(name string) bool {
	if v, ok := inv.BoolFlags[name]; ok {
		return v
	}
	if v, ok := inv.GlobalBools[name]; ok {
		return v
	}
	return false
}

// GlobalFlags returns the standard global flags accepted by all commands.
func GlobalFlags() []Flag {
	return []Flag{
		{Name: "account", Type: FlagString, Description: "Apple ID account (overrides ICLOUD_ACCOUNT and config)"},
		{Name: "china-mainland", Type: FlagBool, Description: "Use China mainland (.cn) iCloud endpoints"},
		{Name: "format", Type: FlagString, Enum: []string{"json", "ndjson", "table"}, Description: "Output format (default: table on TTY, json otherwise)"},
		{Name: "json", Type: FlagBool, Description: "Shorthand for --format json"},
		{Name: "fields", Type: FlagString, Description: "Comma-separated list of fields to include in output"},
		{Name: "no-prompt", Type: FlagBool, Description: "Disable interactive prompts and automatic 2FA code delivery"},
		{Name: "timeout", Type: FlagString, Default: "30s", Description: "HTTP request timeout"},
		{Name: "config-dir", Type: FlagString, Description: "Override config directory"},
		{Name: "state-dir", Type: FlagString, Description: "Override state directory"},
		{Name: "help", Short: "h", Type: FlagBool, Description: "Show help for command"},
	}
}
