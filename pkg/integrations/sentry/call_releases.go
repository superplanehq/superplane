package sentry

import (
	"strings"
	"unicode"

	"github.com/superplanehq/superplane/pkg/core"
)

func (*CreateRelease) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeCreateReleaseConfiguration(ctx.Configuration)
	if err != nil {
		return nil, inputError("Enter a valid release configuration.")
	}
	if err := validateCreateReleaseConfiguration(config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if !validReleaseVersion(config.Version) {
		return nil, inputError("Enter a valid Sentry release version.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	if _, err := checkedProject(client, config.Project); err != nil {
		return nil, err
	}
	return createRelease(client, config)
}

func (*CreateDeploy) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeCreateDeployConfiguration(ctx.Configuration)
	if err != nil {
		return nil, inputError("Enter a valid deploy configuration.")
	}
	if err := validateCreateDeployConfiguration(config); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if !validReleaseVersion(config.ReleaseVersion) {
		return nil, inputError("Enter a valid Sentry release version.")
	}
	client, err := newCallClient(ctx)
	if err != nil {
		return nil, err
	}
	if config.Project != "" {
		if _, err := checkedProject(client, config.Project); err != nil {
			return nil, err
		}
		release, err := client.getRelease(config.ReleaseVersion)
		if err != nil {
			return nil, err
		}
		if release.Version != config.ReleaseVersion || !releaseIncludesProject(release, config.Project) {
			return nil, inputError("The release does not belong to the requested project.")
		}
	}
	return createDeploy(client, config)
}

func validReleaseVersion(version string) bool {
	return version != "" && version != "." && version != ".." && len(version) <= 200 &&
		!strings.ContainsAny(version, "/\\%") && strings.IndexFunc(version, unicode.IsControl) < 0
}
