package factories

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	log "github.com/sirupsen/logrus"
	"github.com/superplanehq/superplane/pkg/authorization"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/database"
	"github.com/superplanehq/superplane/pkg/grpc/actions/canvases"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
	"gorm.io/gorm"
)

// IntakeDependencies carries what creating an intake canvas needs. An intake
// owns a canvas, so the intake actions have the same dependencies as the canvas
// actions they delegate to.
type IntakeDependencies struct {
	Registry       *registry.Registry
	Encryptor      crypto.Encryptor
	AuthService    authorization.Authorization
	WebhookBaseURL string
	NewItemSource  IntakeItemSourceFactory
}

func (d IntakeDependencies) automationRegistry() *registry.Registry {
	return contexts.FactoryActionRegistry(d.Registry)
}

type IntakeItem struct {
	DisabledReason string
	ID             string
	Key            string
	Title          string
	Body           string
	URL            string
	CreatedAt      time.Time
}

type intakeItemSource interface {
	Search(ctx context.Context, query string, limit int) ([]IntakeItem, error)
	Get(ctx context.Context, id string) (*IntakeItem, error)
}

type IntakeItemSourceFactory func(
	ctx context.Context,
	tx *gorm.DB,
	intake *models.FactoryIntake,
) (intakeItemSource, error)

func (d IntakeDependencies) itemSource(
	ctx context.Context,
	tx *gorm.DB,
	intake *models.FactoryIntake,
) (intakeItemSource, error) {
	if d.NewItemSource != nil {
		return d.NewItemSource(ctx, tx, intake)
	}
	return newLiveIntakeItemSource(ctx, d, tx, intake)
}

func CreateFactoryIntake(
	ctx context.Context,
	deps IntakeDependencies,
	organizationID string,
	req *pb.CreateFactoryIntakeRequest,
) (*pb.CreateFactoryIntakeResponse, error) {
	orgID, err := parseOrganizationID(organizationID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	source, err := parseFactoryIntakeSource(req.GetSource())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	db := database.DB(ctx)
	factory, err := findFactory(db, orgID, req.GetFactoryId())
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}
	factoryID := factory.ID

	if factory.OnboardingConfigValue().EffectiveVCSProvider() == models.ProviderBitbucket &&
		(source == models.FactoryIntakeSourceGitHubIssues || source == models.FactoryIntakeSourceDependabotAlerts) {
		return nil, factoryErrorToStatus(invalidArgument("this intake source is not supported for Bitbucket workspaces"), "failed to create factory intake")
	}
	if req.GetPaused() && !intakeSourceSupportsPause(source) {
		return nil, factoryErrorToStatus(invalidArgument("pause is not supported for this intake"), "failed to create factory intake")
	}

	req.Settings = seedSubscriptionIntakeOwner(factory, req.GetSettings())
	if err := validateIntakeDefaultOwner(db, factory, source, "", req.GetSettings()); err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	name := strings.TrimSpace(req.GetName())
	if name == "" {
		name = intakeDefaultName(source)
	}
	name, err = models.AvailableCanvasName(db, orgID, &factoryID, name)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	// Score new work orders on the Backlog canvas before the intake starts
	// creating them, so a seeded batch is scored as soon as it lands.
	if err := ensureBacklogCanvas(ctx, deps, db, factory); err != nil {
		log.Warnf("factory %s: intake starts without a Backlog scorer: %v", factory.ID, err)
	}

	settings := defaultIntakeSettings()
	switch source {
	case models.FactoryIntakeSourceJiraIssues:
		settings = defaultJiraIntakeSettings()
	case models.FactoryIntakeSourceSentryExceptions:
		settings = defaultSentryIntakeSettings()
	case models.FactoryIntakeSourceDependabotAlerts:
		settings = defaultDependabotIntakeSettings()
	case models.FactoryIntakeSourceDatadog:
		settings = defaultDatadogIntakeSettings()
	case models.FactoryIntakeSourceLinearIssues:
		settings = defaultLinearIntakeSettings()
	case models.FactoryIntakeSourceWebhook:
		settings = defaultWebhookIntakeSettings()
	}

	settings = parseIntakeSettings(settings, req.GetSettings())
	if req.GetSettings() != nil && req.GetSettings().GetConfidencePct() == 0 {
		settings.ConfidencePct = DefaultIntakeConfidencePct
	}
	if source == models.FactoryIntakeSourceWebhook {
		if err := validateWebhookIntakeSettings(settings); err != nil {
			return nil, factoryErrorToStatus(err, "failed to create factory intake")
		}
	}
	if source == models.FactoryIntakeSourceLinearIssues && len(settings.LinearProjectIDs) == 0 {
		settings.LinearProjectIDs = linearProjectIDsFromResource(req.GetResourceId())
	}
	if source == models.FactoryIntakeSourceSentryExceptions && len(settings.SentryProjectIDs) == 0 {
		settings.SentryProjectIDs = sentryProjectIDsFromResource(req.GetResourceId())
	}

	resourceID := req.GetResourceId()
	if source == models.FactoryIntakeSourceLinearIssues && len(settings.LinearProjectIDs) > 0 {
		resourceID = strings.Join(settings.LinearProjectIDs, ",")
	}
	if source == models.FactoryIntakeSourceSentryExceptions && len(settings.SentryProjectIDs) > 0 {
		resourceID = strings.Join(settings.SentryProjectIDs, ",")
	}

	binding, err := resolveIntakeBinding(db, factory, source, req.GetIntegrationId(), resourceID, settings.LinearTeamID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}
	if source == models.FactoryIntakeSourceLinearIssues {
		binding = withLinearIntakeScope(binding, settings)
	}

	canvasRequest := intakeCanvasRequest{
		OrganizationID: orgID,
		FactoryID:      factoryID,
		Source:         source,
		Name:           name,
		Binding:        binding,
		Settings:       settings,
	}
	var intake *models.FactoryIntake
	var canvasID uuid.UUID
	err = db.Transaction(func(tx *gorm.DB) error {
		var err error
		canvasID, err = createIntakeCanvas(ctx, tx, deps, canvasRequest)
		if err != nil {
			return err
		}
		if source == models.FactoryIntakeSourceSlackMentions {
			if err := validateSlackIntakeSetup(tx, canvasID); err != nil {
				return factoryErrorToStatus(err, "failed to create factory intake")
			}
		}
		intake, err = factory.CreateIntake(tx, canvasID, source)
		if err != nil {
			return factoryErrorToStatus(err, "failed to create factory intake")
		}
		// Register the paused state before the live subscription can receive events.
		if req.GetPaused() {
			if err := intake.SetPaused(tx, true); err != nil {
				return factoryErrorToStatus(err, "failed to create factory intake")
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// An intake works without a first batch, so a source that cannot be read
	// now costs the head start and nothing more. Persist the result so clients
	// can distinguish an empty source from an import that did not run.
	var seedResult intakeSeedResult
	var seedErr error
	// Webhook requests and Slack mentions are live events.
	if req.GetSkipInitialImport() || source == models.FactoryIntakeSourceWebhook || source == models.FactoryIntakeSourceSlackMentions {
		seedResult = intakeSeedResult{skipped: true}
	} else {
		seedResult, seedErr = seedIntake(ctx, deps, db, canvasID, source, binding)
	}
	if err := recordInitialImport(db, intake, seedResult, seedErr); err != nil {
		// The intake, canvas, and seed events already exist. Returning an error
		// would invite a retry that creates a duplicate intake and emits the
		// same events again.
		log.Errorf("factory %s: intake %s initial import result was not recorded: %v", factory.ID, intake.ID, err)
	}
	if seedErr != nil {
		log.Warnf("factory %s: intake %s starts without a first batch: %v", factory.ID, intake.ID, seedErr)
	}

	intake, err = factory.FindIntake(db, intake.ID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	spec, err := models.FindLiveCanvasSpecsByCanvasIDs(db, []uuid.UUID{canvasID})
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	states, err := intakeIntegrationStates(db, orgID)
	if err != nil {
		return nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	return &pb.CreateFactoryIntakeResponse{
		Intake: serializeFactoryIntake(db, intake, spec[canvasID], states),
	}, nil
}

func recordInitialImport(
	tx *gorm.DB,
	intake *models.FactoryIntake,
	seedResult intakeSeedResult,
	seedErr error,
) error {
	if seedErr != nil {
		return intake.FailInitialImport(tx)
	}
	if seedResult.skipped {
		return intake.SkipInitialImport(tx)
	}
	return intake.CompleteInitialImport(tx, seedResult.itemCount)
}

// intakeCanvasRequest describes the graph to generate for a new intake.
type intakeCanvasRequest struct {
	OrganizationID uuid.UUID
	FactoryID      uuid.UUID
	Source         string
	Name           string
	Binding        *intakeBinding
	Settings       intakeSettings
}

// createIntakeCanvas builds the intake graph and commits it as the canvas's
// live version in one step. The graph has to be live from the start: a staged
// graph never receives events.
func createIntakeCanvas(
	ctx context.Context,
	tx *gorm.DB,
	deps IntakeDependencies,
	request intakeCanvasRequest,
) (uuid.UUID, error) {
	orgID := request.OrganizationID
	canvasDoc, err := buildIntakeCanvas(request)
	if err != nil {
		return uuid.Nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	nodes, edges, err := canvasDoc.Parse(deps.automationRegistry(), orgID.String())
	if err != nil {
		return uuid.Nil, factoryErrorToStatus(err, "failed to build intake automation")
	}
	nodes, edges, err = applyDefaultAuthorAccess(request, nodes, edges)
	if err != nil {
		return uuid.Nil, factoryErrorToStatus(err, "failed to build intake automation")
	}

	response, err := canvases.CreateCanvasInTransaction(
		ctx,
		tx,
		deps.automationRegistry(),
		deps.Encryptor,
		deps.AuthService,
		deps.WebhookBaseURL,
		orgID,
		canvasDoc.Metadata.Name,
		canvasDoc.Metadata.Description,
		&request.FactoryID,
		nodes,
		edges,
	)
	if err != nil {
		return uuid.Nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	canvasID, err := uuid.Parse(response.GetCanvas().GetMetadata().GetId())
	if err != nil {
		return uuid.Nil, factoryErrorToStatus(err, "failed to create factory intake")
	}

	return canvasID, nil
}

// applyDefaultAuthorAccess installs the collaborator gate on a new GitHub
// intake that already listens on a repository. An intake with no repository
// cannot check access yet, so the gate waits until the repository is set.
func applyDefaultAuthorAccess(
	request intakeCanvasRequest,
	nodes []models.Node,
	edges []models.Edge,
) ([]models.Node, []models.Edge, error) {
	if request.Source != models.FactoryIntakeSourceGitHubIssues || !request.Settings.AuthorsWithAccess {
		return nodes, edges, nil
	}

	spec := models.LiveCanvasSpec{Nodes: nodes, Edges: edges}
	graph := resolveIntakeGraph(request.Source, spec)
	if graph.TriggerResourceID(spec) == "" {
		return nodes, edges, nil
	}

	return configureIntakeAuthorAccess(nodes, edges, graph, true)
}

func discardIntakeCanvas(db *gorm.DB, orgID, canvasID uuid.UUID) {
	canvas, err := models.FindCanvasInTransaction(db, orgID, canvasID)
	if err != nil {
		log.Errorf("failed to load intake canvas %s for cleanup: %v", canvasID, err)
		return
	}

	if err := canvas.SoftDeleteInTransaction(db); err != nil {
		log.Errorf("failed to discard intake canvas %s: %v", canvasID, err)
	}
}
