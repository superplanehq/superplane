package workspaceconfig

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadLocalStdlibCatalogReadsCommittedFiles(t *testing.T) {
	checkout := t.TempDir()
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = checkout
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return strings.TrimSpace(string(output))
	}

	const manifest = "apiVersion: v2\nkind: Factory\nname: Review\nstages:\n- id: backlog\n  name: Backlog\n  automations:\n  - id: review\n    uses: review.yml\n"
	const automation = "apiVersion: v2\nkind: Automation\nname: Review\n"
	require.NoError(t, os.Mkdir(filepath.Join(checkout, "review"), 0755))
	manifestPath := filepath.Join(checkout, "review", "main.yml")
	require.NoError(t, os.WriteFile(manifestPath, []byte(manifest), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(checkout, "review", "review.yml"), []byte(automation), 0644))
	git("init", "-q")
	git("add", ".")
	git("-c", "user.name=SuperPlane Test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "commit", "-qm", "Add template")
	commit := git("rev-parse", "HEAD")
	require.NoError(t, os.WriteFile(manifestPath, []byte("uncommitted edit"), 0644))

	sha, catalog, err := LoadLocalStdlibCatalog(t.Context(), checkout)
	require.NoError(t, err)
	require.Equal(t, commit, sha)
	require.Len(t, catalog, 1)
	require.Equal(t, "review", catalog[0].Name)
	require.Equal(t, []File{
		{Path: "review/main.yml", Content: manifest},
		{Path: "review/review.yml", Content: automation},
	}, catalog[0].Bundle.Files)

	// The remote can serve the missing blobs, but an offline seed must fail instead.
	git("config", "uploadpack.allowFilter", "true")
	partial := filepath.Join(t.TempDir(), "partial")
	git("clone", "-q", "--no-local", "--no-checkout", "--filter=blob:none", checkout, partial)
	_, _, err = LoadLocalStdlibCatalog(t.Context(), partial)
	require.Error(t, err)
}
