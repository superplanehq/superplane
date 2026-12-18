package workspaces

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/superplanehq/superplane/pkg/automationspec"
	"github.com/superplanehq/superplane/pkg/cli/core"
	"github.com/superplanehq/superplane/pkg/openapi_client"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

type configurationExportCommand struct {
	configurationTarget
	outputDir  string
	outputFile string
	overwrite  bool
}

func newConfigurationExportCommand(options core.BindOptions) *cobra.Command {
	command := &configurationExportCommand{}
	cmd := &cobra.Command{
		Use: "export", Short: "Export the workspace name, stages, and automations",
		Long: "Export the workspace name, stages, and automations. Select repositories and integrations in settings.", Args: cobra.NoArgs,
	}
	command.bind(cmd)
	cmd.Flags().StringVar(&command.outputDir, "output-dir", ".", "destination directory for exported files")
	cmd.Flags().StringVar(&command.outputFile, "output-file", configurationManifestPath, "manifest path (.yml or .yaml) relative to --output-dir; custom files stay relative to the manifest")
	cmd.Flags().BoolVar(&command.overwrite, "overwrite", false, "replace existing exported configuration files")
	core.Bind(cmd, command, options)
	return cmd
}

func (c *configurationExportCommand) Execute(ctx core.CommandContext) error {
	if err := c.validate(); err != nil {
		return err
	}
	if strings.TrimSpace(c.outputDir) == "" {
		return fmt.Errorf("pass --output-dir with a destination directory")
	}
	if strings.TrimSpace(c.outputFile) == "" {
		return fmt.Errorf("invalid --output-file: use a relative YAML path")
	}
	outputFile, err := workspaceconfig.NormalizePath(c.outputFile)
	if err != nil {
		return fmt.Errorf("invalid --output-file: %w", err)
	}
	response, _, err := ctx.API.FactoryAPI.
		FactoriesExportFactoryConfiguration(ctx.Context, strings.TrimSpace(c.workspace)).Execute()
	if err != nil {
		return err
	}
	files, err := validateConfigurationExport(response)
	if err != nil {
		return err
	}
	if err := mapConfigurationExportPaths(files, outputFile); err != nil {
		return err
	}
	conflicts := rejectConfigurationConflicts
	if c.overwrite {
		conflicts = replaceConfigurationFiles
	}
	if err := writeConfigurationFiles(c.outputDir, files, func(string) configurationConflictPolicy { return conflicts }); err != nil {
		if errors.Is(err, os.ErrExist) {
			return fmt.Errorf("%w. Pass --overwrite to replace existing files", err)
		}
		return err
	}
	manifestPath := filepath.Join(c.outputDir, filepath.FromSlash(outputFile))
	if !ctx.Renderer.IsText() {
		return ctx.Renderer.Render(map[string]string{"coverage": response.GetCoverage(), "manifest_path": manifestPath})
	}
	return ctx.Renderer.RenderText(func(stdout io.Writer) error {
		_, err := fmt.Fprintf(stdout, "Exported %s to %s (partial workspace configuration).\n", response.GetCoverage(), manifestPath)
		return err
	})
}

func validateConfigurationExport(response *openapi_client.FactoriesExportFactoryConfigurationResponse) ([]openapi_client.FactoriesFactoryConfigurationFile, error) {
	if response == nil || response.GetCoverage() != configurationCoverage || !response.HasBundle() {
		return nil, fmt.Errorf("invalid export response: expected %s and a bundle", configurationCoverage)
	}
	bundle := response.GetBundle()
	return validateConfigurationBundle(bundle.GetManifestPath(), bundle.GetFiles())
}

func validateConfigurationBundle(manifestPath string, files []openapi_client.FactoriesFactoryConfigurationFile) ([]openapi_client.FactoriesFactoryConfigurationFile, error) {
	if manifestPath != configurationManifestPath {
		return nil, fmt.Errorf("invalid configuration bundle: expected manifest path %s", configurationManifestPath)
	}
	byPath := map[string]openapi_client.FactoriesFactoryConfigurationFile{}
	for _, file := range files {
		filePath := file.GetPath()
		normalized, err := workspaceconfig.NormalizePath(filePath)
		if err != nil || normalized != filePath || !strings.HasPrefix(filePath, ".superplane/") {
			return nil, fmt.Errorf("invalid configuration bundle: unsafe file path %q", filePath)
		}
		if _, exists := byPath[filePath]; exists || !file.HasContent() {
			return nil, fmt.Errorf("invalid configuration bundle: duplicate file or missing content for %q", filePath)
		}
		byPath[filePath] = file
	}
	manifest, exists := byPath[configurationManifestPath]
	if !exists {
		return nil, fmt.Errorf("invalid configuration bundle: missing manifest content")
	}
	references, err := workspaceconfig.ManifestReferences(manifest.GetContent(), configurationManifestPath)
	if err != nil {
		return nil, err
	}
	if len(byPath) != len(references)+1 {
		return nil, fmt.Errorf("invalid configuration bundle: files must match the manifest references")
	}
	ordered := make([]openapi_client.FactoriesFactoryConfigurationFile, 0, len(byPath))
	for _, reference := range references {
		file, exists := byPath[reference]
		if !exists {
			return nil, fmt.Errorf("invalid configuration bundle: missing custom automation %q", reference)
		}
		if _, err := automationspec.Parse(file.GetContent()); err != nil {
			return nil, fmt.Errorf("invalid configuration bundle: %s: %w", reference, err)
		}
		ordered = append(ordered, file)
	}
	// Publish the manifest after every referenced file is ready.
	return append(ordered, manifest), nil
}

func mapConfigurationExportPaths(files []openapi_client.FactoriesFactoryConfigurationFile, manifestPath string) error {
	manifestDir := path.Dir(manifestPath)
	canonicalPrefix := path.Dir(configurationManifestPath) + "/"
	destinations := make(map[string]bool, len(files))
	for i := range files {
		source := files[i].GetPath()
		destination := manifestPath
		if source != configurationManifestPath {
			destination = path.Join(manifestDir, strings.TrimPrefix(source, canonicalPrefix))
		}
		if destinations[destination] {
			return fmt.Errorf("conflicting export paths: multiple files map to %q", destination)
		}
		files[i].SetPath(destination)
		destinations[destination] = true
	}
	for _, file := range files {
		for parent := path.Dir(file.GetPath()); parent != "."; parent = path.Dir(parent) {
			if destinations[parent] {
				return fmt.Errorf("conflicting export paths: %q must be both a file and a directory", parent)
			}
		}
	}
	return nil
}

type stagedConfigurationFile struct {
	directory *os.Root
	name      string
	temporary string
	content   string
	conflicts configurationConflictPolicy
}

type configurationConflictPolicy int

const (
	rejectConfigurationConflicts configurationConflictPolicy = iota
	replaceConfigurationFiles
	preserveConfigurationFiles
)

func writeConfigurationFiles(outputDir string, files []openapi_client.FactoriesFactoryConfigurationFile, conflictPolicy func(string) configurationConflictPolicy) error {
	directory, err := openConfigurationOutputDirectory(outputDir)
	if err != nil {
		return err
	}
	defer directory.Close()
	staged := make([]stagedConfigurationFile, 0, len(files))
	defer func() {
		for _, file := range staged {
			if file.temporary != "" {
				_ = file.directory.Remove(file.temporary)
			}
			_ = file.directory.Close()
		}
	}()
	// Check every destination before writing any file content.
	for _, file := range files {
		parent, err := openConfigurationFileDirectory(directory, path.Dir(file.GetPath()))
		if err != nil {
			return err
		}
		name := path.Base(file.GetPath())
		conflicts := conflictPolicy(file.GetPath())
		skip, err := checkConfigurationFile(parent, name, file.GetPath(), conflicts)
		if err != nil {
			parent.Close()
			return err
		}
		if skip {
			parent.Close()
			continue
		}
		staged = append(staged, stagedConfigurationFile{directory: parent, name: name, content: file.GetContent(), conflicts: conflicts})
	}
	for index := range staged {
		staged[index].temporary = ".factory-" + rand.Text() + ".yaml"
		if err := stageConfigurationFile(staged[index], staged[index].content); err != nil {
			return err
		}
	}
	for _, file := range staged {
		if file.conflicts == replaceConfigurationFiles {
			if err := file.directory.Rename(file.temporary, file.name); err != nil {
				return err
			}
			continue
		}
		// Link publishes a complete file without replacing a concurrent write.
		if err := file.directory.Link(file.temporary, file.name); err != nil {
			if errors.Is(err, os.ErrExist) {
				skip, checkErr := checkConfigurationFile(file.directory, file.name, file.name, file.conflicts)
				if checkErr != nil {
					return checkErr
				}
				if skip {
					continue
				}
			}
			return err
		}
	}
	return nil
}

func checkConfigurationFile(directory *os.Root, name, displayPath string, conflicts configurationConflictPolicy) (bool, error) {
	info, err := directory.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("unsafe export path: %s must be a regular file", displayPath)
	}
	if conflicts == rejectConfigurationConflicts {
		return false, fmt.Errorf("%s: %w", displayPath, os.ErrExist)
	}
	return conflicts == preserveConfigurationFiles, nil
}

func stageConfigurationFile(file stagedConfigurationFile, content string) error {
	temporary, err := file.directory.OpenFile(file.temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := io.WriteString(temporary, content)
	if writeErr == nil {
		writeErr = temporary.Sync()
	}
	closeErr := temporary.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func openConfigurationFileDirectory(directory *os.Root, relative string) (*os.Root, error) {
	parts := strings.Split(relative, "/")
	for index := range parts {
		current := strings.Join(parts[:index+1], "/")
		if err := directory.Mkdir(current, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err := directory.Lstat(current)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, fmt.Errorf("unsafe export directory: %s must be a directory without symbolic links", current)
		}
	}
	return directory.OpenRoot(relative)
}

func openConfigurationOutputDirectory(path string) (*os.Root, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	rootPath := filepath.VolumeName(absolute) + string(filepath.Separator)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(absolute, rootPath), string(filepath.Separator)) {
		if part == "" {
			continue
		}
		if err := root.Mkdir(part, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			root.Close()
			return nil, err
		}
		info, err := root.Lstat(part)
		if err != nil {
			root.Close()
			return nil, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, fmt.Errorf("unsafe export directory: %s must be a directory without symbolic links", part)
		}
		next, err := root.OpenRoot(part)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}
