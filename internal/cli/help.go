package cli

import (
	"fmt"
	"strings"
)

// RenderHelp generates help text from the command definition.
func RenderHelp(path []string, cmd *Command) string {
	var b strings.Builder
	fullPath := strings.Join(path, " ")

	fmt.Fprintf(&b, "%s - %s\n", fullPath, cmd.Summary)
	if cmd.Description != "" {
		fmt.Fprintf(&b, "\n%s\n", cmd.Description)
	}

	fmt.Fprintf(&b, "\nUsage:\n  %s", fullPath)
	if len(cmd.Subcommands) > 0 {
		b.WriteString(" <command>")
	}
	for _, a := range cmd.Args {
		if a.Required {
			fmt.Fprintf(&b, " <%s>", a.Name)
		} else {
			fmt.Fprintf(&b, " [%s]", a.Name)
		}
		if a.Variadic {
			b.WriteString("...")
		}
	}
	b.WriteString(" [flags]\n")

	if len(cmd.Subcommands) > 0 {
		b.WriteString("\nCommands:\n")
		for _, sub := range cmd.Subcommands {
			fmt.Fprintf(&b, "  %-16s %s\n", sub.Name, sub.Summary)
		}
	}

	if len(cmd.Flags) > 0 {
		b.WriteString("\nFlags:\n")
		writeFlags(&b, cmd.Flags)
	}

	b.WriteString("\nGlobal Flags:\n")
	writeFlags(&b, GlobalFlags())

	return b.String()
}

func writeFlags(b *strings.Builder, flags []Flag) {
	for _, f := range flags {
		label := "--" + f.Name
		if f.Short != "" {
			label = fmt.Sprintf("-%s, %s", f.Short, label)
		}
		if f.Type == FlagString {
			label += " <value>"
		}
		desc := f.Description
		if f.Default != "" {
			desc += fmt.Sprintf(" (default %s)", f.Default)
		}
		if len(f.Enum) > 0 {
			desc += fmt.Sprintf(" [%s]", strings.Join(f.Enum, "|"))
		}
		fmt.Fprintf(b, "  %-28s %s\n", label, desc)
	}
}
