package runner

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/features"
	githubcommon "github.com/superplanehq/superplane/pkg/integrations/github/common"
	"github.com/superplanehq/superplane/pkg/mcp"
	"github.com/superplanehq/superplane/pkg/models"
	runnerapi "github.com/superplanehq/superplane/pkg/runners/api"
	"gorm.io/gorm"
)

const (
	WorkspaceMCPConfigPath          = runnerapi.WorkspaceMCPConfigPath
	EnvSuperplaneWorkspaceMCPConfig = "SUPERPLANE_WORKSPACE_MCP_CONFIG"
	workspaceMCPConfigEnvValue      = "$SUPERPLANE_TASK_DIR/" + WorkspaceMCPConfigPath
	workspaceClaudeSkillPath        = ".claude/skills/%s/SKILL.md"
	workspaceAgentsSkillPath        = ".agents/skills/%s/SKILL.md"
	WorkspaceSetupConfigPath        = "workspace_setup.json"
	WorkspaceContextConfigPath      = "workspace_context.json"
	// WorkspaceCheckoutScriptPath is the checkout command shipped on
	// factory tasks. It lives in bin/ so the injected step finds it on
	// PATH. The main repo lands in repo/ and every context repo in its
	// directory. The runner inserts the command. Stored canvases that
	// already clone are left unchanged.
	WorkspaceCheckoutScriptPath = "bin/checkout"
	// WorkspaceCheckoutCommitSetupEnv opts a checkout into the factory
	// commit setup (agent git identity, trailer hook, branch handling).
	// Implement sets it on the node environment. Pull request checkouts
	// leave it off so the helper never pushes an initial commit.
	WorkspaceCheckoutCommitSetupEnv = "CHECKOUT_COMMIT_SETUP"
	// GitHubContextTokenEnv is the read-only installation token used to
	// clone read-access workspace repositories. The GitHub integration sets
	// it. GITHUB_TOKEN writes to the other workspace repositories.
	GitHubContextTokenEnv = "SUPERPLANE_GITHUB_CONTEXT_TOKEN"
)

type workspaceMCPServer struct {
	Name          string            `json:"name"`
	URL           string            `json:"url"`
	Headers       map[string]string `json:"headers,omitempty"`
	DisabledTools []string          `json:"disabledTools,omitempty"`
}

type workspaceMCPFile struct {
	Servers []workspaceMCPServer `json:"servers"`
}

type workspaceSetupFile struct {
	Commands []string `json:"commands"`
}

type workspaceContextRepository struct {
	Name       string `json:"name"`
	Repository string `json:"repository"`
	URL        string `json:"url"`
	Directory  string `json:"directory"`
	Branch     string `json:"branch,omitempty"`
	ReadOnly   bool   `json:"readOnly,omitempty"`
	// PushBlocked removes the push URL of a read-only clone. A Bitbucket
	// token reaches every repository of its workspace, so the token cannot
	// keep the repository read-only.
	PushBlocked bool `json:"pushBlocked,omitempty"`
}

type workspaceContextFile struct {
	Repositories []workspaceContextRepository `json:"repositories"`
}

// AttachWorkspaceAgentResources ships enabled workspace MCP connections,
// inline skills, setup commands, and context repositories on the broker
// task. Every factory-owned task also ships the checkout helper, so
// factory Clone steps stay a single line with no inline fallback. It is a
// no-op when the canvas is not factory-owned.
func AttachWorkspaceAgentResources(
	ctx core.ExecutionContext,
	environment []TaskEnvironmentVariable,
	files []TaskFile,
) ([]TaskEnvironmentVariable, []TaskFile) {
	return attachWorkspaceAgentResources(ctx, environment, files, true)
}

// AttachWorkspaceCheckoutResources adds checkout files without sending workspace MCP credentials.
func AttachWorkspaceCheckoutResources(ctx core.ExecutionContext, environment []TaskEnvironmentVariable, files []TaskFile) ([]TaskEnvironmentVariable, []TaskFile) {
	return attachWorkspaceAgentResources(ctx, environment, files, false)
}

func attachWorkspaceAgentResources(ctx core.ExecutionContext, environment []TaskEnvironmentVariable, files []TaskFile, includeMCP bool) ([]TaskEnvironmentVariable, []TaskFile) {
	logger := workspaceAgentResourcesLogger(ctx)
	orgID, err := uuid.Parse(strings.TrimSpace(ctx.OrganizationID))
	if err != nil {
		return environment, files
	}
	canvasID, err := uuid.Parse(strings.TrimSpace(ctx.WorkflowID))
	if err != nil {
		return environment, files
	}

	db := database.DB(context.Background())
	factoryID, err := models.FindFactoryIDForCanvas(db, orgID, canvasID)
	if err != nil || factoryID == nil {
		return environment, files
	}

	factory, err := models.FindFactory(db, orgID, *factoryID)
	if err != nil {
		logger.WithError(err).Warn("skip workspace agent resources: factory not found")
		return environment, files
	}

	// The checkout helper needs no configured resources. Ship it on every
	// factory task. The runner inserts the command before the canvas steps
	// when those steps do not already clone.
	files = appendWorkspaceCheckoutFile(files)

	skillsEnabled, err := models.HasExperimentalFeature(orgID, features.FeatureWorkspaceSkills)
	if err != nil {
		logger.WithError(err).Warn("skip workspace skills: skills feature check failed")
		skillsEnabled = false
	}

	var skills []models.FactoryAgentResource
	if skillsEnabled {
		skills, err = factory.ListEnabledSkills(db)
		if err != nil {
			logger.WithError(err).Warn("skip workspace skills: list failed")
			skills = nil
		}
	}
	setupCommands, contextRepos, err := loadWorkspaceSetupAndContext(db, factory)
	if err != nil {
		logger.WithError(err).Warn("skip workspace setup and context: list failed")
		setupCommands = nil
		contextRepos = nil
	}

	disabled := disabledAgentResourceIDs(ctx.Configuration)
	skills = rejectDisabledAgentResources(skills, disabled)
	contextRepos = rejectDisabledAgentResources(contextRepos, disabled)
	setupCommands = rejectDisabledSetupCommands(db, factory, setupCommands, disabled)
	if skipSetupCommands(ctx.Configuration) || taskTargetsOtherRepository(environment, factory) {
		setupCommands = nil
	}

	var mcpNames []string
	if includeMCP {
		mcpServers, err := factory.ListEnabledMCPServers(db)
		if err != nil {
			logger.WithError(err).Warn("skip workspace MCP: list failed")
		} else {
			mcpServers = rejectDisabledAgentResources(mcpServers, disabled)
			environment, files, mcpNames = attachWorkspaceMCPServers(ctx, db, mcpServers,
				disabledAgentResourceTools(ctx.Configuration), enabledAgentResourceTools(ctx.Configuration), environment, files)
		}
	}
	files = appendWorkspaceSkillFiles(skills, files)
	files = appendWorkspaceSetupFiles(setupCommands, files)
	files = appendWorkspaceContextFiles(db, factory, contextRepos, files)
	files = appendWorkspaceAgentResourcesHint(files, mcpNames, setupCommands, contextRepos)
	return environment, files
}

func loadWorkspaceSetupAndContext(db *gorm.DB, factory *models.Factory) ([]string, []models.FactoryAgentResource, error) {
	commands, err := factory.ListEnabledSetupCommands(db)
	if err != nil {
		return nil, nil, err
	}
	repos, err := factory.ListEnabledContextRepos(db)
	if err != nil {
		return nil, nil, err
	}
	return commands, repos, nil
}

func rejectDisabledSetupCommands(db *gorm.DB, factory *models.Factory, commands []string, disabled map[string]struct{}) []string {
	if len(disabled) == 0 || len(commands) == 0 {
		return commands
	}
	setup, err := factory.FindSetupCommands(db)
	if err != nil {
		return commands
	}
	if _, skip := disabled[setup.ID.String()]; skip {
		return nil
	}
	return commands
}

func attachWorkspaceMCPServers(
	ctx core.ExecutionContext,
	db *gorm.DB,
	resources []models.FactoryAgentResource,
	disabledTools map[string][]string,
	enabledTools map[string][]string,
	environment []TaskEnvironmentVariable,
	files []TaskFile,
) ([]TaskEnvironmentVariable, []TaskFile, []string) {
	if len(resources) == 0 {
		return environment, files, nil
	}
	logger := workspaceAgentResourcesLogger(ctx)
	encryptor, err := crypto.ProcessEncryptor()
	if err != nil {
		logger.WithError(err).Warn("skip workspace MCP: encryptor unavailable")
		return environment, files, nil
	}
	httpClient := mcp.DoerFromCore(ctx.HTTP)
	tokenLifetime := workspaceMCPAccessTokenLifetime(ctx.Configuration)
	servers := make([]workspaceMCPServer, 0, len(resources))
	for i := range resources {
		server, ok := assembleWorkspaceMCPServer(
			ctx,
			encryptor,
			httpClient,
			db,
			&resources[i],
			disabledTools[resources[i].ID.String()],
			enabledTools[resources[i].ID.String()],
			tokenLifetime,
		)
		if !ok {
			continue
		}
		servers = append(servers, server)
	}
	if len(servers) == 0 {
		return environment, files, nil
	}

	payload, err := json.Marshal(workspaceMCPFile{Servers: servers})
	if err != nil {
		logger.WithError(err).Warn("skip workspace agent resources: encode failed")
		return environment, files, nil
	}

	names := make([]string, 0, len(servers))
	for _, server := range servers {
		names = append(names, server.Name)
	}
	files = append(files, TaskFile{
		Path:    WorkspaceMCPConfigPath,
		Content: string(payload) + "\n",
		Mode:    "0644",
	})
	environment = append(environment, TaskEnvironmentVariable{
		Name:  EnvSuperplaneWorkspaceMCPConfig,
		Value: workspaceMCPConfigEnvValue,
	})
	return environment, files, names
}

func appendWorkspaceSkillFiles(resources []models.FactoryAgentResource, files []TaskFile) []TaskFile {
	for i := range resources {
		markdown := strings.TrimSpace(resources[i].Config.Data().Markdown)
		if markdown == "" || resources[i].Name == models.ReservedFactoryAgentResourceName {
			continue
		}
		if err := resources[i].Config.Data().ValidateSkill(); err != nil {
			continue
		}
		content := markdown + "\n"
		files = append(files,
			TaskFile{Path: fmt.Sprintf(workspaceClaudeSkillPath, resources[i].Name), Content: content, Mode: "0644"},
			TaskFile{Path: fmt.Sprintf(workspaceAgentsSkillPath, resources[i].Name), Content: content, Mode: "0644"},
		)
	}
	return files
}

func appendWorkspaceSetupFiles(commands []string, files []TaskFile) []TaskFile {
	commands = models.NormalizeSetupCommands(commands)
	if len(commands) == 0 {
		return files
	}
	payload, err := json.Marshal(workspaceSetupFile{Commands: commands})
	if err != nil {
		return files
	}
	return append(files, TaskFile{
		Path:    WorkspaceSetupConfigPath,
		Content: string(payload) + "\n",
		Mode:    "0644",
	})
}

func WorkspaceContextRepoURL(provider, repository, githubHost string) string {
	repository = strings.TrimSpace(repository)
	if strings.HasPrefix(repository, "https://") {
		return repository
	}
	if strings.EqualFold(strings.TrimSpace(provider), models.ProviderBitbucket) {
		return "https://bitbucket.org/" + repository + ".git"
	}
	host, err := githubcommon.ParseHost(githubHost)
	if err != nil {
		host = githubcommon.DotCom()
	}
	return host.CloneURL(repository)
}

func WorkspaceContextRepoDirectory(repository string) string {
	repository = strings.TrimSpace(strings.Trim(repository, "/"))
	if repository == "" {
		return "context/repo"
	}
	return "context/" + repository
}

func appendWorkspaceContextFiles(db *gorm.DB, factory *models.Factory, resources []models.FactoryAgentResource, files []TaskFile) []TaskFile {
	if len(resources) == 0 {
		return files
	}
	factoryProvider := ""
	githubHost := ""
	if factory != nil {
		onboarding := factory.OnboardingConfigValue()
		factoryProvider = onboarding.EffectiveVCSProvider()
		if host, err := githubcommon.HostFromFactoryOnboarding(db, factory.OrganizationID, onboarding); err == nil {
			githubHost = host.WebHostname()
		}
	}
	repos := make([]workspaceContextRepository, 0, len(resources)+1)
	for i := range resources {
		config := resources[i].Config.Data()
		repository := strings.TrimSpace(config.Repository)
		if repository == "" {
			continue
		}
		if err := config.ValidateContextRepo(); err != nil {
			continue
		}
		provider := strings.TrimSpace(config.VCSProvider)
		if provider == "" {
			provider = factoryProvider
		}
		readOnly := !config.ContextRepoWritable()
		repos = append(repos, workspaceContextRepository{
			Name:        resources[i].Name,
			Repository:  repository,
			URL:         WorkspaceContextRepoURL(provider, repository, githubHost),
			Directory:   WorkspaceContextRepoDirectory(repository),
			Branch:      strings.TrimSpace(config.Ref),
			ReadOnly:    readOnly,
			PushBlocked: readOnly && strings.EqualFold(provider, models.ProviderBitbucket),
		})
	}
	if len(repos) == 0 {
		return files
	}
	if primary, ok := workspacePrimaryContextRepository(factory, factoryProvider, githubHost); ok {
		repos = append([]workspaceContextRepository{primary}, repos...)
	}
	payload, err := json.Marshal(workspaceContextFile{Repositories: repos})
	if err != nil {
		return files
	}
	return append(files, TaskFile{
		Path:    WorkspaceContextConfigPath,
		Content: string(payload) + "\n",
		Mode:    "0644",
	})
}

// workspacePrimaryContextRepository lists the primary repository next to the
// context repositories. A pull request run in another workspace repository
// checks that repository out in repo/, so the primary still needs a clone.
func workspacePrimaryContextRepository(factory *models.Factory, provider, githubHost string) (workspaceContextRepository, bool) {
	if factory == nil {
		return workspaceContextRepository{}, false
	}
	onboarding := factory.OnboardingConfigValue()
	repository := strings.TrimSpace(onboarding.AppRepository)
	if repository == "" {
		return workspaceContextRepository{}, false
	}
	return workspaceContextRepository{
		Name:       models.NormalizeContextRepoName(repository),
		Repository: repository,
		URL:        WorkspaceContextRepoURL(provider, repository, githubHost),
		Directory:  WorkspaceContextRepoDirectory(repository),
		Branch:     strings.TrimSpace(onboarding.DefaultBranch),
	}, true
}

// WorkspaceCheckoutScript is the checkout command the runner inserts before
// factory agent steps. It checks out the main repo to repo/, positions a
// pull request when the task environment describes one, then clones every
// workspace_context.json entry. Setup commands are separate steps.
// Authentication for every repository comes from the VCS integration
// setup that already ran (gh auth setup-git / Bitbucket credential
// helper), so the agent can push to each workspace repository. Read-only
// GitHub entries use the read-only token from SUPERPLANE_GITHUB_CONTEXT_TOKEN
// and skip the write credential helper. An entry with a branch clones that
// branch and makes it origin/HEAD. The entry for the repository already
// checked out in repo/ is skipped.
// The script uses plain HTTPS URLs and never embeds tokens. It is idempotent: directories
// that already contain a checkout are reused, never wiped. The factory
// commit setup (agent git identity, trailer hook, branch handling) runs
// only for a default-branch checkout when CHECKOUT_COMMIT_SETUP=1.
func WorkspaceCheckoutScript() string {
	return `#!/bin/bash
set -euo pipefail
: "${SUPERPLANE_TASK_DIR:?SUPERPLANE_TASK_DIR is required}"
# Later steps resolve repo/ from the launch directory in task_cwd. Clone
# there. Without that file, use the task directory so a helper started in
# another directory does not nest the clone.
if [ -f "$SUPERPLANE_TASK_DIR/task_cwd" ]; then
  _sp_root=$(cat "$SUPERPLANE_TASK_DIR/task_cwd")
else
  _sp_root="$SUPERPLANE_TASK_DIR"
fi
cd "$_sp_root" || exit 1

if [ -z "${REPO_URL:-}" ] && [ -n "${REPO:-}" ]; then
  # An extra Bitbucket credential on a GitHub run must not change the host.
  # Bitbucket is selected from the source repository, or from its token when
  # the GitHub token is absent.
  if [ -n "${SOURCE_REPO:-}" ] || { [ -n "${BITBUCKET_TOKEN:-}" ] && [ -z "${GITHUB_TOKEN:-}" ]; }; then
    REPO_URL="https://bitbucket.org/${REPO}.git"
  else
    REPO_URL="${GITHUB_SERVER_URL:-` + githubcommon.DotCom().WebURL() + `}/${REPO}.git"
  fi
fi
if [ -z "${REPO_URL:-}" ] && [ -z "${SOURCE_REPO:-}" ]; then
  echo "No repository to check out."
  exit 0
fi
if ! command -v git >/dev/null 2>&1; then
  echo "git not found on PATH; required for checkout" >&2
  exit 1
fi
requested_branch="${BASE:-}"
branch="$requested_branch"
# Pull request checkouts stay read-only even when the task also sets
# CHECKOUT_COMMIT_SETUP. Only the default-branch path below opts in.
checkout_mode=readonly

repository_label() {
  if [ -n "${REPO:-}" ]; then
    printf '%s\n' "${REPO}"
    return
  fi
  printf '%s\n' "${REPO_URL}"
}

remote_head_branch() {
  symref="$(git ls-remote --symref "${REPO_URL}" HEAD 2>/dev/null || true)"
  printf '%s\n' "$symref" | awk '$1 == "ref:" && index($2, "refs/heads/") == 1 { sub(/^refs\/heads\//, "", $2); print $2; exit }'
}

read_checked_out_branch() {
  name="$(git -C repo rev-parse --abbrev-ref HEAD 2>/dev/null || true)"
  if [ -n "$name" ] && [ "$name" != "HEAD" ]; then
    printf '%s\n' "$name"
    return 0
  fi
  # An empty clone has no commit, so rev-parse reports HEAD. The branch
  # name is still stored in .git/HEAD.
  if [ -f repo/.git/HEAD ]; then
    name="$(sed -n 's#^ref: refs/heads/##p' repo/.git/HEAD)"
    if [ -n "$name" ]; then
      printf '%s\n' "$name"
      return 0
    fi
  fi
  name="$(git -C repo symbolic-ref --short refs/remotes/origin/HEAD 2>/dev/null || true)"
  printf '%s\n' "${name#origin/}"
}

clone_remote_default() {
  git clone --depth 1 "${REPO_URL}" repo
  branch="$(read_checked_out_branch)"
}

clone_default_branch() {
  if [ -d repo/.git ]; then
    echo "repo/ already checked out, reusing."
    if [ -z "$branch" ]; then
      branch="$(read_checked_out_branch)"
    fi
    return 0
  fi
  rm -rf repo
  heads="$(git ls-remote --heads "${REPO_URL}")" || exit 1
  # Read all heads so an early match cannot cause SIGPIPE under pipefail.
  if [ -n "$requested_branch" ] && printf '%s\n' "$heads" | awk -v ref="refs/heads/${requested_branch}" '$2 == ref {found=1} END {exit !found}'; then
    git clone --depth 1 --branch "${requested_branch}" "${REPO_URL}" repo
    branch="$requested_branch"
    return 0
  fi
  if [ -z "$heads" ]; then
    git clone "${REPO_URL}" repo
    if [ -z "$branch" ]; then
      branch="$(read_checked_out_branch)"
    fi
    return 0
  fi
  label="$(repository_label)"
  remote_default="$(remote_head_branch)"
  if [ -n "$requested_branch" ] && [ "$checkout_mode" = "commit" ]; then
    if [ -n "$remote_default" ]; then
      echo "The workspace default branch \"${requested_branch}\" does not exist in ${label}. The repository's default branch is \"${remote_default}\". Update it in Workspace settings → Repository." >&2
    else
      echo "The workspace default branch \"${requested_branch}\" does not exist in ${label}. Update it in Workspace settings → Repository." >&2
    fi
    exit 1
  fi
  if [ -n "$requested_branch" ]; then
    echo "Warning: The workspace default branch \"${requested_branch}\" does not exist in ${label}. Checking out \"${remote_default}\"." >&2
  fi
  clone_remote_default
}

revision_matches() {
  expected="$(git rev-parse --verify "${PR_REVISION}^{commit}")"
  [ "$(git rev-parse HEAD)" = "${expected}" ]
}

checkout_github_revision() {
  clone_default_branch
  cd repo || exit 1
  if [ -n "${PR_NUMBER:-}" ]; then
    git fetch --depth 1 origin "pull/${PR_NUMBER}/head" || true
  fi
  if ! git cat-file -e "${PR_REVISION}^{commit}" >/dev/null 2>&1; then
    git fetch origin "${PR_REVISION}"
  fi
  git checkout --detach "${PR_REVISION}"
  if ! revision_matches; then
    echo "Checked out $(git rev-parse HEAD). Expected ${PR_REVISION}." >&2
    exit 1
  fi
  compare_base="${branch:-${BASE:-}}"
  if [ -n "${REPO:-}" ] && [ -n "${compare_base}" ]; then
    revision="$(git rev-parse HEAD)"
    base_ref="$(printf '%s' "${compare_base}" | sed 's#/#%2F#g')"
    gh api -H "Accept: application/vnd.github.v3.diff" "/repos/${REPO}/compare/${base_ref}...${revision}" > /tmp/pr.diff
  fi
  cd "$_sp_root" || exit 1
}

checkout_bitbucket_revision() {
  if [ ! -d repo/.git ]; then
    rm -rf repo
    git clone --no-checkout "${REPO_URL}" repo
  fi
  cd repo || exit 1
  if [ -n "${BASE:-}" ]; then
    git fetch origin "${BASE}:${BASE}" || true
  fi
  if [ -n "${PR_SOURCE:-}" ]; then
    if [ "${SOURCE_REPO}" != "${REPO:-}" ]; then
      git fetch "https://bitbucket.org/${SOURCE_REPO}.git" "${PR_SOURCE}"
    else
      git fetch origin "${PR_SOURCE}"
    fi
  fi
  git cat-file -e "${PR_REVISION}^{commit}"
  git checkout --detach "${PR_REVISION}"
  if ! revision_matches; then
    echo "Checked out the wrong revision." >&2
    exit 1
  fi
  if [ -n "${BASE:-}" ]; then
    git diff "$(git merge-base "${BASE}" HEAD)" HEAD > /tmp/pr.diff
  fi
  cd "$_sp_root" || exit 1
}

checkout_github_branch() {
  if [ ! -d repo/.git ]; then
    rm -rf repo
    git clone --depth 1 "${REPO_URL}" repo
  fi
  cd repo || exit 1
  if [ -z "${PR_HEAD:-}" ] || [ "${PR_HEAD}" = "null" ]; then
    if [ -z "${GITHUB_TOKEN:-}" ] || [ -z "${REPO:-}" ] || [ -z "${PR_NUMBER:-}" ]; then
      echo "Could not resolve the pull request head branch." >&2
      exit 1
    fi
    PR_HEAD=$(curl -fsSL -H "Authorization: Bearer ${GITHUB_TOKEN}" -H "Accept: application/vnd.github+json" "${GITHUB_API_URL:-` + githubcommon.DotCom().APIURLEnv() + `}/repos/${REPO}/pulls/${PR_NUMBER}" | jq -r .head.ref)
  fi
  if [ -z "${PR_HEAD}" ] || [ "${PR_HEAD}" = "null" ]; then
    echo "Could not resolve the pull request head branch." >&2
    exit 1
  fi
  if [ -z "${PR_NUMBER:-}" ]; then
    echo "The pull request number is missing." >&2
    exit 1
  fi
  git fetch origin "pull/${PR_NUMBER}/head:${PR_HEAD}"
  git checkout "${PR_HEAD}"
  cd "$_sp_root" || exit 1
}

checkout_bitbucket_pull_request() {
  if [ -n "${BITBUCKET_EMAIL:-}" ]; then
    AUTH_HEADER="Authorization: Basic $(printf '%s:%s' "${BITBUCKET_EMAIL}" "${BITBUCKET_TOKEN}" | base64 | tr -d '\n')"
  else
    AUTH_HEADER="Authorization: Bearer ${BITBUCKET_TOKEN}"
  fi
  PR_JSON=$(curl -fsSL -H "${AUTH_HEADER}" "https://api.bitbucket.org/2.0/repositories/${REPO}/pullrequests/${PR_NUMBER}")
  SOURCE_REPO=$(printf '%s' "${PR_JSON}" | jq -r '.source.repository.full_name // empty')
  SOURCE_BRANCH=$(printf '%s' "${PR_JSON}" | jq -r '.source.branch.name // empty')
  SOURCE_HASH=$(printf '%s' "${PR_JSON}" | jq -r '.source.commit.hash // empty')
  if [ -z "${SOURCE_REPO}" ] || [ "${SOURCE_REPO}" = "null" ]; then
    SOURCE_REPO="${REPO}"
  fi
  if [ -z "${SOURCE_BRANCH}" ] || [ "${SOURCE_BRANCH}" = "null" ] || [ -z "${SOURCE_HASH}" ] || [ "${SOURCE_HASH}" = "null" ]; then
    echo "Could not resolve the pull request source repository." >&2
    exit 1
  fi
  if ! printf '%s' "${SOURCE_REPO}" | grep -Eq '^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'; then
    echo "Invalid pull request source repository." >&2
    exit 1
  fi
  if ! git check-ref-format --branch "${SOURCE_BRANCH}" >/dev/null 2>&1; then
    echo "Invalid pull request source branch." >&2
    exit 1
  fi
  if ! printf '%s' "${SOURCE_HASH}" | grep -Eq '^[0-9a-fA-F]{7,64}$'; then
    echo "Invalid pull request source commit." >&2
    exit 1
  fi
  mkdir -p .superplane
  printf '%s' "${SOURCE_REPO}" > .superplane/source-repo
  printf '%s' "${SOURCE_BRANCH}" > .superplane/source-branch
  if [ ! -d repo/.git ]; then
    rm -rf repo
    git clone "https://bitbucket.org/${SOURCE_REPO}.git" repo
  fi
  cd repo || exit 1
  git fetch origin -- "${SOURCE_BRANCH}"
  SOURCE_HASH=$(git rev-parse --verify --end-of-options "${SOURCE_HASH}^{commit}")
  if [ -n "${PR_REVISION:-}" ]; then
    if ! printf '%s' "${PR_REVISION}" | grep -Eq '^[0-9a-fA-F]{7,64}$'; then
      echo "Invalid pull request revision." >&2
      exit 1
    fi
    PR_REVISION=$(git rev-parse --verify --end-of-options "${PR_REVISION}^{commit}")
  fi
  if [ -n "${PR_REVISION:-}" ] && [ "${SOURCE_HASH}" != "${PR_REVISION}" ]; then
    echo "Remote pull request head changed. Stop without checking out." >&2
    exit 1
  fi
  FETCHED=$(git rev-parse FETCH_HEAD)
  if [ "${FETCHED}" != "${SOURCE_HASH}" ]; then
    echo "Source branch tip does not match the pull request commit. Stop without changing it." >&2
    exit 1
  fi
  printf '%s' "${SOURCE_HASH}" > ../.superplane/source-hash
  git checkout -B "${SOURCE_BRANCH}" "${SOURCE_HASH}"
  if [ "$(git rev-parse HEAD)" != "${SOURCE_HASH}" ]; then
    echo "Local checkout does not match the pull request source commit." >&2
    exit 1
  fi
  cd "$_sp_root" || exit 1
}

if [ -n "${SOURCE_REPO:-}" ] && [ -n "${PR_REVISION:-}" ]; then
  checkout_bitbucket_revision
elif [ -n "${PR_HEAD:-}" ] && [ "${PR_HEAD}" != "null" ] && { [ -z "${BITBUCKET_TOKEN:-}" ] || [ -n "${GITHUB_TOKEN:-}" ]; }; then
  checkout_github_branch
elif [ -n "${BITBUCKET_TOKEN:-}" ] && [ -n "${PR_NUMBER:-}" ]; then
  checkout_bitbucket_pull_request
elif [ -n "${PR_NUMBER:-}" ] && [ -z "${PR_REVISION:-}" ]; then
  checkout_github_branch
elif [ -n "${PR_REVISION:-}" ]; then
  checkout_github_revision
else
  if [ "${` + WorkspaceCheckoutCommitSetupEnv + `:-0}" = "1" ]; then
    checkout_mode=commit
  fi
  clone_default_branch
` + workspaceCheckoutCommitSetup() + `
fi

ctx="$SUPERPLANE_TASK_DIR/workspace_context.json"
if [ -f "$ctx" ]; then
  if ! command -v node >/dev/null 2>&1; then
    echo "node not found on PATH; skipping context repositories" >&2
  else
    _sp_tab="$(printf '\t')"
    _sp_ctx_list="$(node -e 'const fs=require("fs");try{const d=JSON.parse(fs.readFileSync(process.argv[1],"utf8"));const r=Array.isArray(d.repositories)?d.repositories:[];const url=(process.argv[3]||"").trim().replace(/\.git$/,"").match(/[\/:]([^\/:]+\/[^\/:]+)$/);const main=((process.argv[2]||"").trim()||(url?url[1]:"")).toLowerCase();for(const e of r){const u=((e&&e.url)||"").trim();const dir=((e&&e.directory)||"").trim();const repo=((e&&e.repository)||"").trim().toLowerCase();const b=((e&&e.branch)||"").trim()||"-";const ro=e&&e.readOnly?"1":"0";const np=e&&e.pushBlocked?"1":"0";if(main&&repo===main){continue;}if(u&&dir){console.log(u+"\t"+dir+"\t"+ro+"\t"+b+"\t"+np);}}}catch(e){console.error("workspace_context.json parse failed: "+e.message);process.exit(1);}' "$ctx" "${REPO:-}" "${REPO_URL:-}")" || exit 1
    if [ -n "$_sp_ctx_list" ]; then
      clone_context_repository() {
        _sp_branch="$4"
        if [ "$_sp_branch" = "-" ]; then
          _sp_branch=""
        fi
        if [ "$3" = "1" ] && [ -n "${` + GitHubContextTokenEnv + `:-}" ]; then
          case "$1" in
            ` + githubcommon.DotCom().WebURL() + `/*|https://www.` + githubcommon.DotCom().WebHostname() + `/*)
              git -c credential.helper= -c 'credential.helper=!f() { echo username=superplane; echo "password=$` + GitHubContextTokenEnv + `"; }; f' clone --depth 1 ${_sp_branch:+--branch "$_sp_branch"} "$1" "$2" || return 1
              ;;
            *)
              git clone --depth 1 ${_sp_branch:+--branch "$_sp_branch"} "$1" "$2" || return 1
              ;;
          esac
        else
          git clone --depth 1 ${_sp_branch:+--branch "$_sp_branch"} "$1" "$2" || return 1
        fi
        if [ -n "$_sp_branch" ]; then
          git -C "$2" remote set-head origin "$_sp_branch" || return 1
        fi
      }
      printf '%s\n' "$_sp_ctx_list" | while IFS="$_sp_tab" read -r url dir readonly branch pushblocked; do
        case "$dir" in
          ""|"."|"/"|*..*)
            echo "Skipping context repository with unsafe directory: $dir" >&2
            continue
            ;;
        esac
        case "$url" in
          "")
            echo "Skipping context repository with missing URL: $dir" >&2
            continue
            ;;
        esac
        if [ -d "$dir/.git" ]; then
          echo "$dir already checked out, reusing."
        else
          mkdir -p "$(dirname "$dir")"
          rm -rf "$dir"
          clone_context_repository "$url" "$dir" "$readonly" "$branch" || exit 1
        fi
        if [ "$pushblocked" = "1" ]; then
          git -C "$dir" remote set-url --push origin read-only-repository || exit 1
        fi
        if [ "$readonly" = "0" ] && [ "${` + WorkspaceCheckoutCommitSetupEnv + `:-0}" = "1" ]; then
          (cd "$dir" && bash -c ` + shellSingleQuoted(FactoryRepoCommitSetup()) + `) || exit 1
        fi
      done
    fi
    unset _sp_tab _sp_ctx_list
  fi
fi
echo "Checkout complete: repo/ and context repositories (if any)."
`
}

// workspaceCheckoutCommitSetup runs the factory commit identity and branch
// handling inside repo/. Implement sets CHECKOUT_COMMIT_SETUP=1 on the node
// environment. The script is sourced, so it saves and restores the working
// directory instead of a subshell: the exports below must persist in the
// caller, and the context clones after this block use paths relative to
// the checkout root. Pull request checkouts skip this block.
func workspaceCheckoutCommitSetup() string {
	return `if [ "${` + WorkspaceCheckoutCommitSetupEnv + `:-0}" = "1" ]; then
git config --global user.email "` + FactoryAgentEmail + `"
git config --global user.name "` + FactoryAgentName + `"
_sp_cwd="$(pwd)"
cd repo || exit 1
if [ -z "${branch}" ]; then
  echo "Could not determine the repository default branch. Set it in Workspace settings → Repository." >&2
  exit 1
fi
` + FactoryRepoCommitSetup() + `
use_existing_branch() {
  echo "Another run created ${branch}. Using that branch." >&2
  git fetch origin "${branch}"
  git checkout -B "${branch}" "origin/${branch}"
}

if ! git rev-parse --verify --quiet "refs/remotes/origin/${branch}" >/dev/null && ! git rev-parse --verify --quiet HEAD >/dev/null; then
  remote_head="$(git ls-remote --heads origin "refs/heads/${branch}")" || exit 1
  if [ -n "$remote_head" ]; then
    use_existing_branch
  else
    echo "Remote has no branches. Creating ${branch}." >&2
    git checkout -B "${branch}"
    git commit --allow-empty -s -m "chore: Initialize repository"
    if ! git push -u origin "HEAD:refs/heads/${branch}"; then
      remote_head="$(git ls-remote --heads origin "refs/heads/${branch}")" || exit 1
      if [ -z "$remote_head" ]; then
        echo "Failed to create ${branch}." >&2
        exit 1
      fi
      use_existing_branch
    fi
  fi
fi
cd "$_sp_cwd" || exit 1
unset _sp_cwd
fi
`
}

// shellSingleQuoted quotes script as one shell word. Context repositories
// run the commit setup with bash -c, because a subshell in an "|| exit 1"
// list ignores set -e.
func shellSingleQuoted(script string) string {
	return "'" + strings.ReplaceAll(script, "'", `'\''`) + "'"
}

func appendWorkspaceCheckoutFile(files []TaskFile) []TaskFile {
	for i := range files {
		if files[i].Path == WorkspaceCheckoutScriptPath {
			return files
		}
	}
	return append(files, TaskFile{
		Path:    WorkspaceCheckoutScriptPath,
		Content: WorkspaceCheckoutScript(),
		Mode:    "0755",
	})
}

func taskShipsCheckout(files []TaskFile) bool {
	for i := range files {
		if files[i].Path == WorkspaceCheckoutScriptPath {
			return true
		}
	}
	return false
}

const (
	setupHintPending   = "\nSetup commands (run in repo/ after clone, in order): "
	setupHintDone      = "\nSetup commands already ran in repo/ after checkout, in order: "
	contextHintPending = "\nCheckout: run `checkout` to check out repo/ and the other workspace repositories. From repo/, they are at: "
	contextHintDone    = "\nThe other workspace repositories are already checked out next to repo/. From repo/, they are at: "
)

// ApplyFactoryCheckout inserts the checkout command after setup and before
// the canvas steps. Factory tasks ship the helper file. A canvas that
// already clones keeps that step and does not get a second checkout.
// Prompt hints stay on the saved-clone instructions unless this inserts
// the command, because only then have setup and context checkout run.
func ApplyFactoryCheckout(files []TaskFile, commands []TaskCommand, steps []AgentStep, skipCheckout bool) []TaskCommand {
	if !taskShipsCheckout(files) {
		return commands
	}
	return InsertFactoryCheckoutCommand(commands, steps, files, skipCheckout)
}

// InsertFactoryCheckoutCommand inserts checkout before the first canvas
// step, then one Setup step for every workspace setup command. Both are
// regular commands so the task log shows them apart. Steps that already
// run git clone, or the checkout helper, are left unchanged so saved
// automations keep their own clone and run setup themselves.
func InsertFactoryCheckoutCommand(commands []TaskCommand, steps []AgentStep, files []TaskFile, skipCheckout bool) []TaskCommand {
	if stepsAlreadyCheckout(steps) {
		return commands
	}
	inserted := factoryCheckoutCommands(files, skipCheckout)
	if len(inserted) == 0 {
		return commands
	}
	if !skipCheckout {
		markCheckoutHintsComplete(files)
	}
	for i, command := range commands {
		if command.Kind == LiveLogKindSetup {
			continue
		}
		out := make([]TaskCommand, 0, len(commands)+len(inserted))
		out = append(out, commands[:i]...)
		out = append(out, inserted...)
		return append(out, commands[i:]...)
	}
	return append(commands, inserted...)
}

func factoryCheckoutCommands(files []TaskFile, skipCheckout bool) []TaskCommand {
	commands := make([]TaskCommand, 0, 2)
	if !skipCheckout {
		commands = append(commands, TaskCommand{
			Name:         "Checkout",
			Command:      WrapAgentStepCommand("checkout"),
			Kind:         LiveLogKindBash,
			Preview:      LiveLogText("Checkout"),
			CheckoutOnly: true,
		})
	}
	setup := setupCommandsFromFiles(files)
	if len(setup) == 0 {
		return commands
	}
	return append(commands, TaskCommand{
		Name:    "Setup",
		Command: WrapAgentStepCommand(WrapCommandInWorkingDirectory("repo", setupCommandBody(setup))),
		Kind:    LiveLogKindBash,
		Preview: LiveLogText(setupCommandScript(setup)),
	})
}

func setupCommandScript(commands []string) string {
	return strings.Join(commands, "\n")
}

// setupCommandBody runs each command in its own shell. The checkout step
// wraps this body in a status handler that ignores set -e, so a failing
// command must be a separate process.
func setupCommandBody(commands []string) string {
	lines := make([]string, 0, len(commands))
	for _, command := range commands {
		lines = append(lines, "bash -e -c "+ShellSingleQuote(command)+" || exit 1")
	}
	return strings.Join(lines, "\n")
}

func setupCommandsFromFiles(files []TaskFile) []string {
	for i := range files {
		if files[i].Path != WorkspaceSetupConfigPath {
			continue
		}
		var setup workspaceSetupFile
		if err := json.Unmarshal([]byte(files[i].Content), &setup); err != nil {
			return nil
		}
		return models.NormalizeSetupCommands(setup.Commands)
	}
	return nil
}

func markCheckoutHintsComplete(files []TaskFile) {
	for i := range files {
		if !strings.HasPrefix(files[i].Path, "prompts/") || !strings.HasSuffix(files[i].Path, ".txt") {
			continue
		}
		content := files[i].Content
		content = strings.ReplaceAll(content, setupHintPending, setupHintDone)
		content = strings.ReplaceAll(content, contextHintPending, contextHintDone)
		files[i].Content = content
	}
}

func stepsAlreadyCheckout(steps []AgentStep) bool {
	for _, step := range steps {
		if NormalizeAgentStepType(step.Type) != AgentStepBash {
			continue
		}
		if commandChecksOutRepository(stringPtrValue(step.Command)) {
			return true
		}
	}
	return false
}

func commandChecksOutRepository(command string) bool {
	if strings.Contains(command, "git clone") {
		return true
	}
	for _, line := range strings.Split(command, "\n") {
		line = strings.TrimSpace(line)
		if line == "checkout" || strings.HasPrefix(line, "checkout ") {
			return true
		}
	}
	return false
}

func skipSetupCommands(configuration any) bool {
	config, ok := configuration.(map[string]any)
	if !ok {
		return false
	}
	enabled, ok := config[SkipSetupCommandsField].(bool)
	return ok && enabled
}

// taskTargetsOtherRepository reports whether repo/ holds a workspace
// repository other than the primary. Setup steps are written for the
// primary repository, so they must not run in another repository.
func taskTargetsOtherRepository(environment []TaskEnvironmentVariable, factory *models.Factory) bool {
	primary := models.CanonicalContextRepo(factory.OnboardingConfigValue().AppRepository)
	repository, _ := environmentValue(environment, "REPO")
	repository = models.CanonicalContextRepo(repository)
	if repository == "" {
		url, _ := environmentValue(environment, "REPO_URL")
		repository = repositoryFromCloneURL(url)
	}
	return primary != "" && repository != "" && repository != primary
}

// repositoryFromCloneURL returns the owner/name of a clone URL in lower case.
func repositoryFromCloneURL(url string) string {
	parts := strings.FieldsFunc(strings.TrimSuffix(strings.TrimSpace(url), ".git"), func(r rune) bool {
		return r == '/' || r == ':'
	})
	if len(parts) < 2 {
		return ""
	}
	return models.CanonicalContextRepo(parts[len(parts)-2] + "/" + parts[len(parts)-1])
}

func workspaceMCPAccessTokenLifetime(configuration any) time.Duration {
	seconds := DefaultExecutionTimeoutSeconds
	config, ok := configuration.(map[string]any)
	if ok {
		if value, ok := asInt(config["executionTimeoutSeconds"]); ok && value > 0 {
			seconds = int(value)
		}
	}
	if seconds > maxExecutionTimeoutSecondsRequest {
		seconds = maxExecutionTimeoutSecondsRequest
	}
	return time.Duration(seconds) * time.Second
}

func workspaceAgentResourcesLogger(ctx core.ExecutionContext) *log.Entry {
	if ctx.Logger != nil {
		return ctx.Logger
	}
	return log.WithField("component", "workspace_agent_resources")
}

func assembleWorkspaceMCPServer(
	ctx core.ExecutionContext,
	encryptor crypto.Encryptor,
	httpClient mcp.HTTPDoer,
	db *gorm.DB,
	resource *models.FactoryAgentResource,
	automationDisabledTools []string,
	enabledOverride []string,
	tokenLifetime time.Duration,
) (workspaceMCPServer, bool) {
	logger := workspaceAgentResourcesLogger(ctx)
	config := resource.Config.Data()
	endpoint := strings.TrimSpace(config.URL)
	if endpoint == "" || resource.Name == models.ReservedFactoryAgentResourceName {
		return workspaceMCPServer{}, false
	}
	if !config.ToolsDefaultApplied {
		logger.WithField("mcp", resource.Name).Warn("skip workspace MCP: tool defaults are not saved")
		return workspaceMCPServer{}, false
	}

	headers := map[string]string{}
	switch config.MCPAuth() {
	case models.FactoryAgentResourceAuthHeaders:
		for _, header := range config.Headers {
			if ctx.Secrets == nil {
				logger.WithField("mcp", resource.Name).Warn("skip workspace MCP: secrets context missing")
				return workspaceMCPServer{}, false
			}
			value, err := ctx.Secrets.GetKey(header.SecretName, header.SecretKey)
			if err != nil {
				logger.WithError(err).WithField("mcp", resource.Name).WithField("header", header.Name).
					Warn("skip workspace MCP: secret missing")
				return workspaceMCPServer{}, false
			}
			headers[header.Name] = string(value)
		}
	case models.FactoryAgentResourceAuthOAuth:
		if encryptor == nil {
			logger.WithField("mcp", resource.Name).Warn("skip workspace MCP: encryptor missing")
			return workspaceMCPServer{}, false
		}
		token, err := mcp.MintFactoryAgentResourceAccessTokenWithLifetime(
			context.Background(),
			encryptor,
			httpClient,
			db,
			resource,
			tokenLifetime,
		)
		if err != nil || strings.TrimSpace(token) == "" {
			logger.WithError(err).WithField("mcp", resource.Name).Warn("skip workspace MCP: sign-in required")
			return workspaceMCPServer{}, false
		}
		headers["Authorization"] = "Bearer " + token
	default:
		return workspaceMCPServer{}, false
	}

	return workspaceMCPServer{
		Name:          resource.Name,
		URL:           endpoint,
		Headers:       headers,
		DisabledTools: effectiveMCPDisabledTools(config.DisabledTools, enabledOverride, automationDisabledTools),
	}, true
}

const workspaceAgentResourcesHintPrefix = "You can use these resources."

func disabledAgentResourceIDs(configuration any) map[string]struct{} {
	ids := map[string]struct{}{}
	config, ok := configuration.(map[string]any)
	if !ok {
		return ids
	}
	switch values := config["disabledAgentResourceIds"].(type) {
	case []string:
		for _, id := range values {
			id = strings.TrimSpace(id)
			if id != "" {
				ids[id] = struct{}{}
			}
		}
	case []any:
		for _, value := range values {
			id, ok := value.(string)
			if !ok {
				continue
			}
			id = strings.TrimSpace(id)
			if id != "" {
				ids[id] = struct{}{}
			}
		}
	}
	return ids
}

func disabledAgentResourceTools(configuration any) map[string][]string {
	return agentResourceToolNames(configuration, "disabledAgentResourceTools")
}

func enabledAgentResourceTools(configuration any) map[string][]string {
	return agentResourceToolNames(configuration, "enabledAgentResourceTools")
}

func agentResourceToolNames(configuration any, field string) map[string][]string {
	out := map[string][]string{}
	config, ok := configuration.(map[string]any)
	if !ok {
		return out
	}
	raw, ok := config[field]
	if !ok {
		return out
	}
	switch values := raw.(type) {
	case map[string][]string:
		for id, names := range values {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			out[id] = models.NormalizeDisabledTools(names)
		}
	case map[string]any:
		for id, value := range values {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			out[id] = models.NormalizeDisabledTools(stringSlice(value))
		}
	}
	return out
}

func effectiveMCPDisabledTools(workspaceDisabled, enabledOverride, automationDisabled []string) []string {
	enabled := map[string]struct{}{}
	for _, name := range models.NormalizeDisabledTools(enabledOverride) {
		enabled[name] = struct{}{}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(workspaceDisabled)+len(automationDisabled))
	for _, name := range models.NormalizeDisabledTools(workspaceDisabled) {
		if _, skip := enabled[name]; skip {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, name := range models.NormalizeDisabledTools(automationDisabled) {
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func stringSlice(value any) []string {
	switch names := value.(type) {
	case []string:
		return names
	case []any:
		out := make([]string, 0, len(names))
		for _, entry := range names {
			name, ok := entry.(string)
			if !ok {
				continue
			}
			out = append(out, name)
		}
		return out
	default:
		return nil
	}
}

func rejectDisabledAgentResources(resources []models.FactoryAgentResource, disabled map[string]struct{}) []models.FactoryAgentResource {
	if len(disabled) == 0 {
		return resources
	}
	out := make([]models.FactoryAgentResource, 0, len(resources))
	for i := range resources {
		if _, skip := disabled[resources[i].ID.String()]; skip && !resources[i].IsSystemSkill() {
			continue
		}
		out = append(out, resources[i])
	}
	return out
}

func workspaceAgentResourcesHint(mcpNames []string, setupCommands []string, contextRepos []models.FactoryAgentResource) string {
	if len(mcpNames) == 0 && len(setupCommands) == 0 && len(contextRepos) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(workspaceAgentResourcesHintPrefix)
	if len(mcpNames) > 0 {
		builder.WriteString("\nMCP servers: ")
		builder.WriteString(strings.Join(mcpNames, ", "))
	}
	if len(setupCommands) > 0 {
		builder.WriteString(setupHintPending)
		builder.WriteString(strings.Join(setupCommands, " && "))
	}
	if len(contextRepos) > 0 {
		names := make([]string, 0, len(contextRepos))
		for i := range contextRepos {
			repository := strings.TrimSpace(contextRepos[i].Config.Data().Repository)
			if repository == "" {
				repository = contextRepos[i].Name
			}
			label := repository + " (../" + WorkspaceContextRepoDirectory(repository) + ")"
			if !contextRepos[i].Config.Data().ContextRepoWritable() {
				label += " (read only)"
			}
			names = append(names, label)
		}
		builder.WriteString(contextHintPending)
		builder.WriteString(strings.Join(names, ", "))
	}
	return builder.String()
}

func appendWorkspaceAgentResourcesHint(files []TaskFile, mcpNames []string, setupCommands []string, contextRepos []models.FactoryAgentResource) []TaskFile {
	hint := workspaceAgentResourcesHint(mcpNames, setupCommands, contextRepos)
	if hint == "" {
		return files
	}
	for i := range files {
		if !strings.HasPrefix(files[i].Path, "prompts/") || !strings.HasSuffix(files[i].Path, ".txt") {
			continue
		}
		if strings.Contains(files[i].Content, workspaceAgentResourcesHintPrefix) {
			continue
		}
		content := strings.TrimRight(files[i].Content, "\n")
		files[i].Content = content + "\n\n" + hint + "\n"
	}
	return files
}
