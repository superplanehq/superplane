package factories

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
	"gopkg.in/yaml.v3"
)

const (
	workspaceSetupDirectory    = ".superplane/"
	workspaceSetupManifestPath = workspaceconfig.ManifestPath
)

func WorkspaceTemplateName(template *models.WorkspaceTemplate) string {
	name, _ := setupTemplateName(template)
	return name
}

func setupTemplateName(template *models.WorkspaceTemplate) (string, error) {
	var metadata struct {
		Name string `yaml:"name"`
	}
	if err := yaml.Unmarshal([]byte(template.Files[template.ManifestPath]), &metadata); err != nil {
		return "", err
	}
	name := strings.TrimSpace(metadata.Name)
	if name == "" {
		return "", invalidArgument("The template must name its workspace.")
	}
	return name, nil
}

func setupLocalBundle(template *models.WorkspaceTemplate, name string) ([]*pb.WorkspaceSetupFile, error) {
	manifest, diagnostic := parseFactoryConfigurationBundle(WorkspaceTemplateBundle(template))
	if diagnostic != nil {
		return nil, invalidArgument(diagnostic.Path + " " + diagnostic.Message)
	}
	sourceFiles := setupLocalAutomationPaths(manifest)
	root := manifest.root
	changed := false
	if field := configurationYAMLChild(root, "name"); field.Value != name {
		field.SetString(name)
		changed = true
	}
	stages := configurationYAMLChild(root, "stages").Content
	for i, stage := range manifest.Stages {
		automations := configurationYAMLChild(stages[i], "automations").Content
		for j, automation := range stage.Automations {
			if strings.HasPrefix(automation.Uses, "@superplane/") {
				continue
			}
			source, err := workspaceconfig.ResolveAutomationPath(manifest.ManifestPath, automation.Uses)
			if err != nil {
				return nil, err
			}
			destination := sourceFiles[source]
			fromNewManifest, err := workspaceconfig.ResolveAutomationPath(workspaceSetupManifestPath, automation.Uses)
			if err == nil && fromNewManifest == destination {
				continue
			}
			configurationYAMLChild(automations[j], "uses").SetString(strings.TrimPrefix(destination, workspaceSetupDirectory))
			changed = true
		}
	}

	content := template.Files[template.ManifestPath]
	if changed {
		encoded, err := yaml.Marshal(root)
		if err != nil {
			return nil, err
		}
		content = string(encoded)
	}
	files := []*pb.WorkspaceSetupFile{{Path: workspaceSetupManifestPath, Content: content}}
	for source, destination := range sourceFiles {
		files = append(files, &pb.WorkspaceSetupFile{Path: destination, Content: template.Files[source]})
	}
	slices.SortFunc(files, func(a, b *pb.WorkspaceSetupFile) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// Keep references within the manifest folder relative. Move references to
// shared files elsewhere in the catalog under an unused download directory.
func setupLocalAutomationPaths(manifest *factoryConfigurationManifest) map[string]string {
	destinations := make(map[string]string, len(manifest.Sources))
	var shared []string
	originalDirectory := path.Dir(manifest.ManifestPath)
	for source := range manifest.Sources {
		relative := source
		if originalDirectory != "." {
			var inside bool
			relative, inside = strings.CutPrefix(source, originalDirectory+"/")
			if !inside {
				shared = append(shared, source)
				continue
			}
		}
		if relative == "main.yml" || strings.HasPrefix(relative, "main.yml/") {
			shared = append(shared, source)
			continue
		}
		destinations[source] = workspaceSetupDirectory + relative
	}

	folder := workspaceSetupDirectory + "template-files/"
	for suffix := 2; setupLocalDirectoryUsed(destinations, folder); suffix++ {
		folder = fmt.Sprintf("%stemplate-files-%d/", workspaceSetupDirectory, suffix)
	}
	for _, source := range shared {
		destinations[source] = folder + source
	}
	return destinations
}

func setupLocalDirectoryUsed(paths map[string]string, directory string) bool {
	for _, name := range paths {
		if strings.HasPrefix(name, directory) {
			return true
		}
	}
	return false
}
