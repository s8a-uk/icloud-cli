package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The MCPB manifest template is filled in by `make dist-local`; check it stays valid JSON
// and keeps the fields Claude Desktop needs to launch the bundled binary.
func TestMCPBManifestTemplate(t *testing.T) {
	b, err := os.ReadFile("../../packaging/mcpb/manifest.json.in")
	if err != nil {
		t.Fatal(err)
	}
	filled := strings.NewReplacer("@VERSION@", "1.2.3", "@BIN@", "icloud.exe", "@PLATFORM@", "win32").Replace(string(b))
	var m struct {
		ManifestVersion string `json:"manifest_version"`
		Name            string `json:"name"`
		Version         string `json:"version"`
		Description     string `json:"description"`
		Author          struct {
			Name string `json:"name"`
		} `json:"author"`
		Server struct {
			Type       string `json:"type"`
			EntryPoint string `json:"entry_point"`
			MCPConfig  struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
			} `json:"mcp_config"`
		} `json:"server"`
		UserConfig map[string]struct {
			Required bool `json:"required"`
		} `json:"user_config"`
		Compatibility struct {
			Platforms []string `json:"platforms"`
		} `json:"compatibility"`
	}
	if err := json.Unmarshal([]byte(filled), &m); err != nil {
		t.Fatalf("manifest is not valid JSON: %v", err)
	}
	if m.ManifestVersion == "" || m.Name == "" || m.Version != "1.2.3" || m.Description == "" || m.Author.Name == "" {
		t.Fatalf("missing required manifest fields: %+v", m)
	}
	if m.Server.Type != "binary" || m.Server.EntryPoint != "server/icloud.exe" || m.Server.MCPConfig.Command != "${__dirname}/server/icloud.exe" {
		t.Fatalf("server must launch the bundled binary: %+v", m.Server)
	}
	if got := strings.Join(m.Server.MCPConfig.Args, " "); got != "mcp --account ${user_config.account} --auth-web" {
		t.Fatalf("unexpected args: %s", got)
	}
	if !m.UserConfig["account"].Required {
		t.Fatal("user_config.account must exist and be required")
	}
	if len(m.Compatibility.Platforms) != 1 || m.Compatibility.Platforms[0] != "win32" {
		t.Fatalf("unexpected platforms: %v", m.Compatibility.Platforms)
	}
}
