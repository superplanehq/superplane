package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/factories"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/workspaceconfig"
)

func main() {
	log.SetFlags(0)
	if err := seedWorkspaceTemplates(context.Background()); err != nil {
		log.Fatal(err)
	}
}

func seedWorkspaceTemplates(ctx context.Context) error {
	if os.Getenv("DB_HOST") != "db" || os.Getenv("DB_NAME") != "superplane_dev" {
		return fmt.Errorf("seed workspace templates from the local app container against superplane_dev")
	}

	const repository = workspaceconfig.StdlibRepository
	sha, catalog, err := workspaceconfig.LoadLocalStdlibCatalog(ctx, ".local/stdlib")
	if err != nil {
		return err
	}

	templates := make([]models.WorkspaceTemplate, 0, len(catalog))
	for _, entry := range catalog {
		template, err := factories.ReviewWorkspaceTemplate(repository, sha, entry)
		if err != nil {
			return fmt.Errorf("%s: %w", entry.Name, err)
		}
		templates = append(templates, *template)
	}
	if err := models.ReplaceWorkspaceTemplateRepository(database.DB(ctx), repository, templates); err != nil {
		return fmt.Errorf("seed %s templates: %w", repository, err)
	}
	fmt.Printf("Seeded %d workspace templates from %s at %s.\n", len(templates), repository, sha)
	return nil
}
