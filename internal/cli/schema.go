package cli

import (
	"fmt"
	"strings"

	"github.com/s8a-uk/icloud-cli/internal/apperr"
)

// SchemaDocument is the machine-readable command specification returned by `icloud schema`.
type SchemaDocument struct {
	SchemaVersion int      `json:"schema_version"`
	GlobalFlags   []Flag   `json:"global_flags"`
	Command       *Command `json:"command"`
}

// ResolvePath walks the command tree for `icloud schema [cmd...]`.
func ResolvePath(root *Command, path []string) (*Command, error) {
	cur := root
	for _, seg := range path {
		sub := findSubcommand(cur, seg)
		if sub == nil {
			return nil, apperr.NotFound("command_not_found", fmt.Sprintf("unknown command path %q", strings.Join(path, " ")))
		}
		cur = sub
	}
	return cur, nil
}

// RenderCompletion generates a static shell completion script from the command tree.
func RenderCompletion(root *Command, shell string) (string, error) {
	topNames := make([]string, 0, len(root.Subcommands))
	for _, sub := range root.Subcommands {
		topNames = append(topNames, sub.Name)
	}
	joined := strings.Join(topNames, " ")

	switch shell {
	case "bash":
		return fmt.Sprintf(`# bash completion for %s
_%s_completions() {
  local cur="${COMP_WORDS[COMP_CWORD]}"
  if [[ ${COMP_CWORD} -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "%s" -- "${cur}") )
  fi
}
complete -F _%s_completions %s
`, root.Name, root.Name, joined, root.Name, root.Name), nil

	case "zsh":
		var lines []string
		for _, sub := range root.Subcommands {
			lines = append(lines, fmt.Sprintf("    '%s:%s'", sub.Name, strings.ReplaceAll(sub.Summary, "'", "'\\''")))
		}
		return fmt.Sprintf(`#compdef %s
_%s() {
  local -a commands
  commands=(
%s
  )
  _describe 'command' commands
}
compdef _%s %s
`, root.Name, root.Name, strings.Join(lines, "\n"), root.Name, root.Name), nil

	case "fish":
		var b strings.Builder
		for _, sub := range root.Subcommands {
			fmt.Fprintf(&b, "complete -c %s -n '__fish_use_subcommand' -a '%s' -d '%s'\n",
				root.Name, sub.Name, strings.ReplaceAll(sub.Summary, "'", "\\'"))
		}
		return b.String(), nil

	case "powershell":
		quoted := make([]string, len(topNames))
		for i, n := range topNames {
			quoted[i] = "'" + n + "'"
		}
		return fmt.Sprintf(`Register-ArgumentCompleter -Native -CommandName '%s' -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  @(%s) | Where-Object { $_ -like "$wordToComplete*" } | ForEach-Object {
    [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
  }
}
`, root.Name, strings.Join(quoted, ", ")), nil

	default:
		return "", apperr.Usage("unsupported_shell", fmt.Sprintf("unsupported shell %q (supported: bash, zsh, fish, powershell)", shell))
	}
}
