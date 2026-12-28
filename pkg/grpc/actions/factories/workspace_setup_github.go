package factories

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/bradleyfalzon/ghinstallation/v2"
	gh "github.com/google/go-github/v84/github"
	"github.com/superplanehq/superplane/pkg/githubapp"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"gorm.io/gorm"
)

func workspaceSetupDefaultBranch(ctx context.Context, db *gorm.DB, deps IntakeDependencies, repository *models.AccessibleVCSProviderRepository) (string, error) {
	app, err := githubapp.Resolve(ctx, db, deps.Encryptor)
	if err != nil {
		return "", err
	}
	if !app.Enabled() {
		return "", grpcerrors.FailedPrecondition(nil, "Connect the GitHub App before workspace setup.")
	}
	transport, err := ghinstallation.New(http.DefaultTransport, app.ID, repository.InstallationID, []byte(app.PrivateKey))
	if err != nil {
		return "", err
	}
	transport.InstallationTokenOptions = &gh.InstallationTokenOptions{
		RepositoryIDs: []int64{repository.RepositoryID},
		Permissions:   &gh.InstallationPermissions{Contents: gh.Ptr("read")},
	}
	client := gh.NewClient(&http.Client{Transport: transport, Timeout: 30 * time.Second})
	repo, _, err := client.Repositories.GetByID(ctx, repository.RepositoryID)
	if err != nil {
		return "", grpcerrors.FailedPrecondition(err, "The GitHub App could not access the repository. Check its installation and permissions.")
	}
	if repo.GetID() != repository.RepositoryID || !strings.EqualFold(repo.GetFullName(), repository.FullName) || repo.GetDefaultBranch() == "" {
		return "", grpcerrors.FailedPrecondition(nil, "The GitHub repository changed. Refresh the GitHub connection.")
	}
	return repo.GetDefaultBranch(), nil
}
