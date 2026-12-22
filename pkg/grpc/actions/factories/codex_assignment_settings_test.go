package factories

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/factories"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"gorm.io/gorm"
)

func TestCodexAssignmentSettingsRoundTrip(t *testing.T) {
	r, factory := resetTestFactory(t)
	db := database.DB(t.Context())
	subscription, owner := true, r.User.String()
	require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription, CodexDefaultOwnerID: &owner}))
	require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
	connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
	require.NoError(t, err)
	require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
	other := support.CreateUser(t, r, r.Organization.ID)
	members := []string{other.ID.String(), owner}
	mode := models.FactoryCodexAssignmentModeRoundRobin
	response, err := UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryOnboardingRequest{
		Id: factory.ID.String(), CodexAssignmentMode: &mode, CodexAssignmentMemberIds: members,
	})
	require.NoError(t, err)
	assert.Equal(t, mode, response.Factory.Onboarding.CodexAssignmentMode)
	assert.Equal(t, members, response.Factory.Onboarding.CodexAssignmentMemberIds)
	assert.Equal(t, owner, response.Factory.Onboarding.CodexDefaultOwnerId)

	// An unrelated patch and disabling rotation preserve the saved member order.
	for _, next := range []*string{nil, new(string)} {
		request := &pb.UpdateFactoryOnboardingRequest{Id: factory.ID.String(), CodexAssignmentMode: next}
		if next != nil {
			request.CodexAssignmentMemberIds = members
		}
		response, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), request)
		require.NoError(t, err)
		assert.Equal(t, members, response.Factory.Onboarding.CodexAssignmentMemberIds)
		assert.Equal(t, owner, response.Factory.Onboarding.CodexDefaultOwnerId)
	}
	assert.Empty(t, response.Factory.Onboarding.CodexAssignmentMode)
	rotation, err := models.FindFactoryAssignmentRotation(db, factory.ID, models.AssignmentPurposeCodexSubscription)
	require.NoError(t, err)
	assert.Zero(t, rotation.Cursor)

	// Empty repeated fields lose presence during protobuf JSON decoding.
	request := &pb.UpdateFactoryOnboardingRequest{}
	require.NoError(t, protojson.Unmarshal([]byte(`{"id":"`+factory.ID.String()+`","codexAssignmentMode":"","codexAssignmentMemberIds":[]}`), request))
	response, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), request)
	require.NoError(t, err)
	assert.Empty(t, response.Factory.Onboarding.CodexAssignmentMemberIds)
	reloaded, err := models.FindFactory(db, factory.OrganizationID, factory.ID)
	require.NoError(t, err)
	assert.Empty(t, reloaded.OnboardingConfigValue().CodexAssignmentMemberIDs)
	rotation, err = models.FindFactoryAssignmentRotation(db, factory.ID, models.AssignmentPurposeCodexSubscription)
	require.NoError(t, err)
	assert.Empty(t, rotation.MemberIDs)
}

func TestCodexAssignmentSettingsRejectInvalidPool(t *testing.T) {
	for _, scenario := range []string{"empty", "disconnected", "duplicate", "foreign member", "invalid member", "invalid mode", "without subscription"} {
		t.Run(scenario, func(t *testing.T) {
			r, factory := resetTestFactory(t)
			db := database.DB(t.Context())
			subscription := scenario != "without subscription"
			require.NoError(t, factory.UpdateOnboarding(db, models.FactoryOnboardingPatch{CodexSubscription: &subscription}))
			require.NoError(t, db.Model(factory).Update("onboarding_completed_at", time.Now()).Error)
			connection, err := models.CreateCodexConnection(db, r.Organization.ID, r.User, time.Now())
			require.NoError(t, err)
			require.NoError(t, db.Model(connection).Updates(map[string]any{"status": models.CodexConnectionStatusReady, "credential_version": 1, "bundle_ciphertext": []byte("bundle")}).Error)
			mode, members := models.FactoryCodexAssignmentModeRoundRobin, []string{r.User.String()}
			switch scenario {
			case "empty":
				members = nil
			case "disconnected":
				require.NoError(t, db.Model(connection).Update("status", models.CodexConnectionStatusDisconnected).Error)
			case "duplicate":
				members = append(members, r.User.String())
			case "foreign member":
				members = append(members, uuid.NewString())
			case "invalid member":
				members = append(members, "invalid")
			case "invalid mode":
				mode = "random"
			}
			_, err = UpdateFactoryOnboarding(onboardingContext(r), onboardingDeps(r), r.Organization.ID.String(), &pb.UpdateFactoryOnboardingRequest{
				Id: factory.ID.String(), CodexAssignmentMode: &mode, CodexAssignmentMemberIds: members,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, grpcerrors.Code(err))
			reloaded, err := models.FindFactory(db, r.Organization.ID, factory.ID)
			require.NoError(t, err)
			assert.Empty(t, reloaded.OnboardingConfigValue().CodexAssignmentMode)
			_, err = models.FindFactoryAssignmentRotation(db, factory.ID, models.AssignmentPurposeCodexSubscription)
			assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
		})
	}
}
