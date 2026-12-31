package factories

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/pkg/yaml"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"gorm.io/datatypes"

	_ "github.com/superplanehq/superplane/pkg/registryimports"
)

func Test__FactoryPRFeedbackHandlerActions(t *testing.T) {
	r := support.Setup(t)
	ctx := authentication.SetUserIdInMetadata(context.Background(), r.User.String())
	orgID := r.Organization.ID.String()
	deps := IntakeDependencies{
		Registry:       r.Registry,
		Encryptor:      r.Encryptor,
		AuthService:    r.AuthService,
		WebhookBaseURL: "http://localhost:8000",
	}

	newFactory := func(t *testing.T) *models.Factory {
		t.Helper()
		factory, err := models.CreateFactory(database.DB(t.Context()), r.Organization.ID, support.RandomName("factory"), "", "")
		require.NoError(t, err)
		return factory
	}

	create := func(t *testing.T, factory *models.Factory, req *pb.CreateFactoryPRFeedbackHandlerRequest) *pb.FactoryPRFeedbackHandler {
		t.Helper()
		req.FactoryId = factory.ID.String()
		response, err := CreateFactoryPRFeedbackHandler(ctx, deps, orgID, req)
		require.NoError(t, err)
		return response.GetHandler()
	}

	t.Run("creating a handler builds a live canvas that can run", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))

		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{})

		assert.Equal(t, pb.FactoryPRFeedbackHandler_SUBJECT_GITHUB_PULL_REQUEST, handler.GetSubject())
		assert.Equal(t, pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_DISCUSSION, handler.GetSource())
		assert.Equal(t, prFeedbackDefaultName, handler.GetName())
		assert.True(t, handler.GetHealthy())
		assert.Equal(t, "acme/app", handler.GetSettings().GetSubject().GetRepository())
		assert.Equal(t, prFeedbackDefaultMention, handler.GetSettings().GetDiscussion().GetMention())
		assert.True(t, handler.GetSettings().GetDiscussion().GetIgnoreBots())

		canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		require.NoError(t, err)
		require.NotNil(t, canvas.FactoryID)
		assert.Equal(t, factory.ID, *canvas.FactoryID)

		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
		require.NoError(t, err)
		assert.Len(t, liveVersion.Nodes, 15)
		assert.Len(t, liveVersion.Edges, 12)
		assertLivePRFeedbackIncludesCommitIdentity(t, liveVersion.Nodes,
			prFeedbackRunnerNodeID, prFeedbackReviewRunnerNodeID, prFeedbackReplyRunnerNodeID)
		for _, node := range liveVersion.Nodes {
			assert.NotEqual(t, "noop", node.ComponentName())
		}
		assertLivePRFeedbackAcknowledge(t, liveVersion.Nodes, liveVersion.Edges,
			prFeedbackAcknowledgeCommentNodeID, prFeedbackFindNodeID,
			prFeedbackCommentAcknowledgeCommentIDExpression(), "issueComment")
		assertLivePRFeedbackAcknowledge(t, liveVersion.Nodes, liveVersion.Edges,
			prFeedbackAcknowledgeReviewNodeID, prFeedbackReviewFindNodeID,
			prFeedbackReviewAcknowledgeCommentIDExpression(), "reviewComment")
		assertLivePRFeedbackAcknowledge(t, liveVersion.Nodes, liveVersion.Edges,
			prFeedbackAcknowledgeReviewReplyNodeID, prFeedbackReplyFindNodeID,
			prFeedbackCommentAcknowledgeCommentIDExpression(), "reviewComment")
		assertLivePRFeedbackConcurrency(t, canvas.ID, liveVersion.Nodes)
	})

	t.Run("creation fails when no repository is available", func(t *testing.T) {
		factory := newFactory(t)
		_, err := CreateFactoryPRFeedbackHandler(ctx, deps, orgID, &pb.CreateFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
		})
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("the handler listens with the workspace connection", func(t *testing.T) {
		factory := newFactory(t)
		integrationID := createReadyOnboardingIntegration(t, r.Organization.ID, "github")
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			VCSIntegrationID: &integrationID,
			AppRepository:    &appRepo,
		}))

		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{})
		assert.True(t, handler.GetHealthy())

		canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		require.NoError(t, err)
		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
		require.NoError(t, err)

		for _, nodeID := range prFeedbackTriggerNodeIDs {
			var found bool
			for _, node := range liveVersion.Nodes {
				if node.ID != nodeID {
					continue
				}
				found = true
				require.NotNil(t, node.IntegrationID)
				assert.Equal(t, integrationID, *node.IntegrationID)
				assert.Equal(t, models.WorkspaceRepositoriesExpression, node.Configuration["repository"])
			}
			assert.True(t, found, "missing trigger %s", nodeID)
		}
	})

	t.Run("settings updates reach every trigger", func(t *testing.T) {
		for _, provider := range []string{models.ProviderGitHub, models.ProviderBitbucket} {
			t.Run(provider, func(t *testing.T) {
				factory := newFactory(t)
				appRepo := "acme/app"
				require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
					AppRepository: &appRepo,
					VCSProvider:   &provider,
				}))
				handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{})
				canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
				require.NoError(t, err)
				version := resetTestLiveVersion(t, canvas)
				spec := models.LiveCanvasSpec{Nodes: version.Nodes, Edges: version.Edges}
				for nodeID := range resolvePRFeedbackGraph(spec).discussionRunnerNodeIDs(spec) {
					node := findIntakeNode(version.Nodes, nodeID)
					for _, item := range node.Configuration["steps"].([]any) {
						step := item.(map[string]any)
						if step["type"] == "prompt" {
							step["prompt"] = "Post one pull request comment after you address all feedback.\nSummarize the changes in this comment."
						}
					}
				}
				require.NoError(t, database.DB(t.Context()).Model(version).Update("nodes", datatypes.NewJSONSlice(version.Nodes)).Error)

				name := "Address review comments"
				response, err := UpdateFactoryPRFeedbackHandler(ctx, deps, orgID, &pb.UpdateFactoryPRFeedbackHandlerRequest{
					FactoryId: factory.ID.String(),
					HandlerId: handler.GetId(),
					Name:      &name,
					Settings: &pb.FactoryPRFeedbackHandler_Settings{
						Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{
							Repository: "acme/other",
						},
						Discussion: &pb.FactoryPRFeedbackHandler_DiscussionSettings{
							Mention:     "@superplaneagent",
							IgnoreBots:  true,
							AllowedBots: []string{"coderabbitai", "bugbot"},
						},
					},
				})
				require.NoError(t, err)
				assert.Equal(t, "Address review comments", response.GetHandler().GetName())
				expectedRepository := "acme/other"
				if provider == models.ProviderGitHub {
					expectedRepository = "acme/app"
				}
				assert.Equal(t, expectedRepository, response.GetHandler().GetSettings().GetSubject().GetRepository())
				assert.True(t, response.GetHandler().GetHealthy())
				assert.Equal(t, []string{"coderabbitai", "bugbot"}, response.GetHandler().GetSettings().GetDiscussion().GetAllowedBots())

				canvas, err = models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
				require.NoError(t, err)
				liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
				require.NoError(t, err)
				for _, node := range liveVersion.Nodes {
					if isFactoryAgentHarness(node.ComponentName()) {
						prompt := runnerStepPrompt(t, yaml.Node{Configuration: node.Configuration}, "Address PR feedback")
						assert.Contains(t, prompt, prFeedbackCompletionInstructions)
					}
					if title, description, ok := prFeedbackDiscussionActivityExpressions(node.ID, provider); ok {
						assert.Equal(t, title, node.Configuration["title"])
						assert.Equal(t, description, node.Configuration["description"])
					}
					if node.ID != prFeedbackCommentTriggerNodeID && node.ID != prFeedbackReviewTriggerNodeID && node.ID != prFeedbackReplyTriggerNodeID {
						continue
					}
					expectedScope := "acme/other"
					if provider == models.ProviderGitHub {
						expectedScope = models.WorkspaceRepositoriesExpression
					}
					assert.Equal(t, expectedScope, node.Configuration["repository"])
					assert.Equal(t, "@superplaneagent", node.Configuration["contentFilter"])
					assert.Equal(t, []any{"coderabbitai", "bugbot"}, node.Configuration["allowedBots"])
				}
			})
		}
	})

	t.Run("an empty mention is stored as an empty content filter", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))

		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Discussion: &pb.FactoryPRFeedbackHandler_DiscussionSettings{
					Mention:    "",
					IgnoreBots: true,
				},
			},
		})
		assert.Equal(t, "", handler.GetSettings().GetDiscussion().GetMention())

		canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		require.NoError(t, err)
		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
		require.NoError(t, err)
		for _, node := range liveVersion.Nodes {
			if node.ID != prFeedbackCommentTriggerNodeID && node.ID != prFeedbackReviewTriggerNodeID && node.ID != prFeedbackReplyTriggerNodeID {
				continue
			}
			assert.Equal(t, "", node.Configuration["contentFilter"])
		}
	})

	t.Run("creating a checks handler waits for pull request checks", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))

		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{
			Source: pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{
					Names: []string{"lint"},
				},
			},
		})

		assert.Equal(t, pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS, handler.GetSource())
		assert.Equal(t, prFeedbackChecksDefaultName, handler.GetName())
		assert.True(t, handler.GetHealthy())
		assert.Equal(t, "acme/app", handler.GetSettings().GetSubject().GetRepository())
		assert.Equal(t, []string{"lint"}, handler.GetSettings().GetChecks().GetNames())
		assert.Equal(t, int32(prFeedbackDefaultMaximumAttempts), handler.GetSettings().GetChecks().GetMaximumAttempts())

		canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		require.NoError(t, err)
		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
		require.NoError(t, err)
		assert.Len(t, liveVersion.Nodes, 9)
		assertLivePRFeedbackIncludesCommitIdentity(t, liveVersion.Nodes, prFeedbackRunnerNodeID)
		var foundWait bool
		for _, node := range liveVersion.Nodes {
			if node.ID == prFeedbackWaitChecksNodeID {
				foundWait = true
				assert.Equal(t, prFeedbackWaitChecksComponent, node.ComponentName())
			}
			assert.NotEqual(t, "setWorkOrderStatusNote", node.ComponentName())
		}
		assert.True(t, foundWait)
		assertLivePRFeedbackConcurrency(t, canvas.ID, liveVersion.Nodes)
	})

	t.Run("runs on the created canvas show up in stage run history", func(t *testing.T) {
		for _, source := range []pb.FactoryPRFeedbackHandler_Source{
			pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_DISCUSSION,
			pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
		} {
			t.Run(source.String(), func(t *testing.T) {
				factory := newFactory(t)
				appRepo := "acme/app"
				require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
					AppRepository: &appRepo,
				}))
				request := &pb.CreateFactoryPRFeedbackHandlerRequest{Source: source}
				if source == pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS {
					request.Settings = &pb.FactoryPRFeedbackHandler_Settings{
						Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{Names: []string{"lint"}},
					}
				}
				handler := create(t, factory, request)
				canvasID := uuid.MustParse(handler.GetCanvasId())
				triggerNodeID := prFeedbackCommentTriggerNodeID
				if source == pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS {
					triggerNodeID = prFeedbackPullRequestTriggerNodeID
				}

				event := support.EmitCanvasEventForNode(t, canvasID, triggerNodeID, "default", nil)

				response, err := ListFactoryStageRuns(context.Background(), r.Organization.ID.String(),
					&pb.ListFactoryStageRunsRequest{FactoryId: factory.ID.String(), StageKey: "verify"})
				require.NoError(t, err)
				require.Len(t, response.Runs, 1)
				assert.Equal(t, event.RunID.String(), response.Runs[0].Run.Id)
				assert.Equal(t, "verify", response.Runs[0].StageKey)
			})
		}
	})

	t.Run("Bitbucket creation includes commit setup for both feedback sources", func(t *testing.T) {
		for _, source := range []pb.FactoryPRFeedbackHandler_Source{
			pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_DISCUSSION,
			pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
		} {
			t.Run(source.String(), func(t *testing.T) {
				factory := newFactory(t)
				appRepo, provider := "acme/app", models.ProviderBitbucket
				require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
					AppRepository: &appRepo,
					VCSProvider:   &provider,
				}))
				request := &pb.CreateFactoryPRFeedbackHandlerRequest{Source: source}
				if source == pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS {
					request.Settings = &pb.FactoryPRFeedbackHandler_Settings{
						Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{Names: []string{"lint"}},
					}
				}
				handler := create(t, factory, request)
				canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
				require.NoError(t, err)
				version, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
				require.NoError(t, err)
				assertLivePRFeedbackIncludesCommitIdentity(t, version.Nodes, prFeedbackRunnerNodeID)
			})
		}
	})

	t.Run("checks creation rejects an invalid attempt limit", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))
		zero := int32(0)
		_, err := CreateFactoryPRFeedbackHandler(ctx, deps, orgID, &pb.CreateFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
			Source:    pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{MaximumAttempts: &zero},
			},
		})
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("discussion creation rejects runner integrations", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))
		_, err := CreateFactoryPRFeedbackHandler(ctx, deps, orgID, &pb.CreateFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{
					RunnerIntegrationIds: []string{uuid.NewString()},
				},
			},
		})
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("checks settings updates reach the wait and pause nodes", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))
		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{
			Source: pb.FactoryPRFeedbackHandler_SOURCE_PULL_REQUEST_CHECKS,
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{
					Names: []string{"lint"},
				},
			},
		})

		name := "Fix selected checks"
		maximumAttempts := int32(5)
		response, err := UpdateFactoryPRFeedbackHandler(ctx, deps, orgID, &pb.UpdateFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
			HandlerId: handler.GetId(),
			Name:      &name,
			Settings: &pb.FactoryPRFeedbackHandler_Settings{
				Subject: &pb.FactoryPRFeedbackHandler_SubjectSettings{
					Repository: "acme/other",
				},
				Checks: &pb.FactoryPRFeedbackHandler_CheckSettings{
					Names:           []string{"lint", "unit"},
					MaximumAttempts: &maximumAttempts,
				},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, "Fix selected checks", response.GetHandler().GetName())
		assert.Equal(t, []string{"lint", "unit"}, response.GetHandler().GetSettings().GetChecks().GetNames())
		assert.Equal(t, int32(5), response.GetHandler().GetSettings().GetChecks().GetMaximumAttempts())

		canvas, err := models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		require.NoError(t, err)
		liveVersion, err := models.FindLiveCanvasVersionByCanvasInTransaction(database.DB(t.Context()), canvas)
		require.NoError(t, err)
		for _, node := range liveVersion.Nodes {
			if node.ID == prFeedbackPullRequestTriggerNodeID {
				assert.Equal(t, models.WorkspaceRepositoriesExpression, node.Configuration["repository"])
			}
			if node.ID == prFeedbackWaitChecksNodeID {
				assert.Equal(t, prFeedbackEventRepositoryExpression, node.Configuration["repository"], "a workspace-scope wait reads the repository from the event")
				assert.Equal(t, []any{"lint", "unit"}, node.Configuration["checkNames"])
			}
			if node.ID == prFeedbackActivityNodeID {
				assert.Equal(t, prFeedbackChecksWaitingTitleExpression(), node.Configuration["title"])
			}
			if node.ID == prFeedbackMarkPassedNodeID {
				assert.Equal(t, prFeedbackChecksPassedTitleExpression(), node.Configuration["title"])
				assert.Equal(t, prFeedbackChecksPassedDescriptionExpression(), node.Configuration["description"])
			}
			if node.ID == prFeedbackStartRepairNodeID {
				assert.Equal(t, prFeedbackChecksRepairTitleExpression(), node.Configuration["title"])
				assert.Equal(t, prFeedbackChecksRepairDescriptionExpression(), node.Configuration["description"])
			}
			if node.ID == prFeedbackPauseFixesNodeID {
				assert.Equal(t, "Automatic fixes paused after 5 attempts", node.Configuration["title"])
			}
			assert.NotEqual(t, "setWorkOrderStatusNote", node.ComponentName())
		}
	})

	t.Run("deleting a handler retires its canvas", func(t *testing.T) {
		factory := newFactory(t)
		appRepo := "acme/app"
		require.NoError(t, factory.UpdateOnboarding(database.DB(t.Context()), models.FactoryOnboardingPatch{
			AppRepository: &appRepo,
		}))
		handler := create(t, factory, &pb.CreateFactoryPRFeedbackHandlerRequest{})
		canvasID := uuid.MustParse(handler.GetCanvasId())
		run, err := models.CreateCanvasRunInTransaction(database.DB(t.Context()), canvasID, prFeedbackCommentTriggerNodeID, models.CanvasRunStateStarted, "")
		require.NoError(t, err)

		_, err = DeleteFactoryPRFeedbackHandler(ctx, orgID, &pb.DeleteFactoryPRFeedbackHandlerRequest{
			FactoryId: factory.ID.String(),
			HandlerId: handler.GetId(),
		})
		require.NoError(t, err)

		response, err := ListFactoryPRFeedbackHandlers(ctx, orgID, &pb.ListFactoryPRFeedbackHandlersRequest{FactoryId: factory.ID.String()})
		require.NoError(t, err)
		assert.Empty(t, response.GetHandlers())

		_, err = models.FindCanvasInTransaction(database.DB(t.Context()), r.Organization.ID, uuid.MustParse(handler.GetCanvasId()))
		assert.Error(t, err)
		run, err = models.FindCanvasRunInTransaction(database.DB(t.Context()), canvasID, run.ID)
		require.NoError(t, err)
		assert.Equal(t, models.CanvasRunStateCancelling, run.State)
	})
}

func assertLivePRFeedbackIncludesCommitIdentity(t *testing.T, nodes []models.Node, nodeIDs ...string) {
	t.Helper()

	for _, nodeID := range nodeIDs {
		var found bool
		for _, node := range nodes {
			if node.ID != nodeID {
				continue
			}
			found = true
			steps, ok := node.Configuration["steps"].([]any)
			require.True(t, ok, "runner %s has no steps", nodeID)
			var hasGitUser, hasDCOSigning bool
			for _, item := range steps {
				step, ok := item.(map[string]any)
				require.True(t, ok)
				name, _ := step["name"].(string)
				hasGitUser = hasGitUser || name == "Set Up Git User"
				hasDCOSigning = hasDCOSigning || name == "Set Up DCO Signing"
			}
			assert.True(t, hasGitUser)
			assert.True(t, hasDCOSigning)
		}
		assert.Truef(t, found, "missing runner %s", nodeID)
	}
}

func assertLivePRFeedbackAcknowledge(
	t *testing.T,
	nodes []models.Node,
	edges []models.Edge,
	nodeID string,
	findNodeID string,
	commentID string,
	target string,
) {
	t.Helper()

	var foundNode bool
	for _, node := range nodes {
		if node.ID != nodeID {
			continue
		}
		foundNode = true
		assert.Equal(t, "github.addReaction", node.ComponentName())
		assert.Equal(t, "{{ root().data.repository.full_name }}", node.Configuration["repository"])
		assert.Equal(t, commentID, node.Configuration["commentId"])
		assert.Equal(t, "eyes", node.Configuration["content"])
		assert.Equal(t, target, node.Configuration["target"])
	}
	assert.Truef(t, foundNode, "missing acknowledge node %s", nodeID)

	var foundTargets []string
	for _, edge := range edges {
		if edge.SourceID == findNodeID && edge.Channel == "found" {
			foundTargets = append(foundTargets, edge.TargetID)
		}
	}
	assert.Equal(t, []string{nodeID}, foundTargets)
}

func assertLivePRFeedbackConcurrency(t *testing.T, canvasID uuid.UUID, nodes []models.Node) {
	t.Helper()

	for _, node := range nodes {
		if node.Type == models.NodeTypeTrigger {
			assert.Nilf(t, node.Concurrency, "trigger %s caps its concurrency", node.ID)
			continue
		}

		require.NotNilf(t, node.Concurrency, "version node %s has no concurrency", node.ID)
		assert.Equalf(t, prFeedbackConcurrencyKey, node.Concurrency.Key, "version node %s", node.ID)

		stored, err := models.FindCanvasNode(database.DB(t.Context()), canvasID, node.ID)
		require.NoError(t, err)
		spec := stored.ConcurrencySpec()
		require.NotNilf(t, spec, "node record %s has no concurrency", node.ID)
		assert.Equalf(t, prFeedbackConcurrencyKey, spec.Key, "node record %s", node.ID)
	}
}
