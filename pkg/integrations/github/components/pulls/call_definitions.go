package pulls

import (
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/github/common"
)

func (*CreatePullRequest) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.PullRequestCallSchema}
}
func (*UpdatePullRequest) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.PullRequestCallSchema, PartialUpdate: true}
}
func (*FindPullRequest) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: map[string]any{"anyOf": []any{common.PullRequestCallSchema, map[string]any{"type": "null"}}}, ReadOnly: true}
}
func (*MarkPullRequestReadyForReview) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.PullRequestCallSchema}
}
func (*CreateReview) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReviewCallSchema}
}
func (*AddPullRequestReviewers) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.PullRequestCallSchema}
}
func (*ListPullRequestReviewCandidates) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReviewCandidatesCallSchema, ReadOnly: true}
}
func (*AddReaction) CallDefinition() core.ActionCallDefinition {
	return core.ActionCallDefinition{OutputSchema: common.ReactionCallSchema}
}
