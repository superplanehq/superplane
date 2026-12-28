package organizations

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	uuid "github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/authentication"
	"github.com/superplanehq/superplane/pkg/database"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/productanalytics"
	protos "github.com/superplanehq/superplane/pkg/protos/organizations"
	"github.com/superplanehq/superplane/test/support"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"gorm.io/gorm"
)

func Test__UpdateOrganization(t *testing.T) {
	r := support.Setup(t)

	t.Run("organization does not exist -> error", func(t *testing.T) {
		organization := &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Name: proto.String("updated-name"),
			},
		}

		_, err := UpdateOrganization(context.Background(), uuid.New().String(), organization)
		require.Error(t, err)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.NotFound, code)
		assert.Equal(t, "organization not found", msg)
	})

	t.Run("update organization by ID trims the name", func(t *testing.T) {
		var request protos.UpdateOrganizationRequest
		require.NoError(t, protojson.Unmarshal([]byte(`{"organization":{"metadata":{"name":"  North Star  ","description":"Updated description"}}}`), &request))

		response, err := UpdateOrganization(context.Background(), r.Organization.ID.String(), request.GetOrganization())
		require.NoError(t, err)
		require.NotNil(t, response)
		require.NotNil(t, response.Organization)
		require.NotNil(t, response.Organization.Metadata)
		assert.Equal(t, r.Organization.ID.String(), response.Organization.Metadata.Id)
		assert.Equal(t, "North Star", response.Organization.Metadata.GetName())
		assert.Equal(t, "Updated description", response.Organization.Metadata.Description)
		assert.Equal(t, *r.Organization.CreatedAt, response.Organization.Metadata.CreatedAt.AsTime())
		assert.True(t, response.Organization.Metadata.UpdatedAt.AsTime().After(*r.Organization.UpdatedAt))
		require.NotNil(t, response.Organization.Spec)

		stored, err := models.FindOrganizationByID(r.Organization.ID.String())
		require.NoError(t, err)
		assert.Equal(t, "North Star", stored.Name)
	})

	for _, tc := range []struct {
		label string
		body  string
	}{
		{"empty", `{"organization":{"metadata":{"name":"","description":"must not change"}}}`},
		{"whitespace-only", `{"organization":{"metadata":{"name":" \t\n ","description":"must not change"}}}`},
	} {
		t.Run("rejects a supplied "+tc.label+" name", func(t *testing.T) {
			org, err := models.CreateOrganization(support.RandomName("org"), "Original description")
			require.NoError(t, err)
			var request protos.UpdateOrganizationRequest
			require.NoError(t, protojson.Unmarshal([]byte(tc.body), &request))

			_, err = UpdateOrganization(t.Context(), org.ID.String(), request.GetOrganization())
			require.Error(t, err)
			code, _, ok := grpcerrors.HandlerStatus(err)
			assert.True(t, ok)
			assert.Equal(t, codes.InvalidArgument, code)

			stored, err := models.FindOrganizationByID(org.ID.String())
			require.NoError(t, err)
			assert.Equal(t, org.Name, stored.Name)
			assert.Equal(t, org.Description, stored.Description)
		})
	}

	t.Run("nil organization -> error", func(t *testing.T) {
		_, err := UpdateOrganization(context.Background(), uuid.New().String(), nil)
		code, msg, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Equal(t, "organization is required", msg)
	})

	t.Run("nil organization metadata -> error", func(t *testing.T) {
		_, err := UpdateOrganization(context.Background(), uuid.New().String(), &protos.Organization{})
		code, msg, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Equal(t, "organization metadata is required", msg)
	})

	t.Run("update organization by slug -> success", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		var request protos.UpdateOrganizationRequest
		require.NoError(t, protojson.Unmarshal([]byte(`{"organization":{"metadata":{"description":"updated via slug"}}}`), &request))
		response, err := UpdateOrganization(context.Background(), org.Slug, request.GetOrganization())
		require.NoError(t, err)
		require.NotNil(t, response.Organization)
		assert.Equal(t, org.ID.String(), response.Organization.Metadata.Id)
		assert.Equal(t, "updated via slug", response.Organization.Metadata.Description)
		assert.Equal(t, org.Name, response.Organization.Metadata.GetName())

		stored, err := models.FindOrganizationByID(org.ID.String())
		require.NoError(t, err)
		assert.Equal(t, org.Name, stored.Name)
		assert.Equal(t, "updated via slug", stored.Description)
	})

	t.Run("update slug -> success", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		var request protos.UpdateOrganizationRequest
		require.NoError(t, protojson.Unmarshal([]byte(`{"organization":{"metadata":{"slug":"my-new-slug"}}}`), &request))
		response, err := UpdateOrganization(context.Background(), org.ID.String(), request.GetOrganization())
		require.NoError(t, err)
		require.NotNil(t, response.Organization)
		assert.Equal(t, "my-new-slug", response.Organization.Metadata.Slug)
		assert.Equal(t, org.Name, response.Organization.Metadata.GetName())

		reloaded, err := models.FindOrganizationBySlug(database.Conn(), "my-new-slug")
		require.NoError(t, err)
		assert.Equal(t, org.ID, reloaded.ID)
		assert.Equal(t, org.Name, reloaded.Name)
	})

	t.Run("update name to one already in use by another organization -> success", func(t *testing.T) {
		// Only the slug must be unique among active organizations. Names may
		// repeat, for example when onboarding keeps an organization's name
		// equal to its GitHub owner across slug-collision retries.
		shared, err := models.CreateOrganization("Shared Organization Name", "")
		require.NoError(t, err)

		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		response, err := UpdateOrganization(context.Background(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Name: proto.String(shared.Name),
			},
		})
		require.NoError(t, err)
		require.NotNil(t, response.Organization)
		assert.Equal(t, shared.Name, response.Organization.Metadata.GetName())
		assert.NotEqual(t, shared.Slug, response.Organization.Metadata.Slug)
	})

	t.Run("name limit counts Unicode code points", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		name := strings.Repeat("界🚀", 127) + "界"
		_, err = UpdateOrganization(t.Context(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{Name: proto.String(" " + name + " ")},
		})
		require.NoError(t, err)

		_, err = UpdateOrganization(t.Context(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{Name: proto.String(name + "🚀")},
		})
		require.Error(t, err)
		code, message, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
		assert.Equal(t, "Name must be 255 characters or fewer.", message)

		stored, err := models.FindOrganizationByID(org.ID.String())
		require.NoError(t, err)
		assert.Equal(t, name, stored.Name)
	})

	t.Run("update slug to one already in use -> invalid argument", func(t *testing.T) {
		taken, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		_, err = UpdateOrganization(context.Background(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Slug: taken.Slug,
			},
		})
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("update slug to a reserved word -> invalid argument", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		_, err = UpdateOrganization(context.Background(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Slug: "admin",
			},
		})
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("update slug with invalid characters -> invalid argument", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		_, err = UpdateOrganization(context.Background(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Slug: "Not A Slug!",
			},
		})
		require.Error(t, err)
		code, _, ok := grpcerrors.HandlerStatus(err)
		assert.True(t, ok)
		assert.Equal(t, codes.InvalidArgument, code)
	})

	t.Run("update slug to empty -> keeps existing slug", func(t *testing.T) {
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		response, err := UpdateOrganization(context.Background(), org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Description: "no slug change",
			},
		})
		require.NoError(t, err)
		assert.Equal(t, org.Slug, response.Organization.Metadata.Slug)
	})
}

type organizationGroupRecorder struct {
	mu     sync.Mutex
	groups []productanalytics.OrganizationGroupIdentity
}

func TestUpdateOrganizationPreservesOverlappingSuspensionTransition(t *testing.T) {
	r := support.Setup(t)
	db := database.DB(t.Context())
	for _, action := range []string{models.OrganizationSuspensionActionSuspend, models.OrganizationSuspensionActionReactivate} {
		t.Run(action, func(t *testing.T) {
			org, err := models.CreateOrganization(support.RandomName("org"), "")
			require.NoError(t, err)
			if action == models.OrganizationSuspensionActionReactivate {
				require.NoError(t, org.Suspend(db, r.Account.ID, "review suspension"))
				require.NoError(t, db.Model(&models.OrganizationSuspensionEvent{}).
					Where("organization_id = ?", org.ID).
					Update("cancellation_completed_at", time.Now()).Error)
			}

			// Commit the transition after the settings request reads its snapshot.
			transitioned := false
			callback := "test:organization_settings_overlap"
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(callback, func(tx *gorm.DB) {
				loaded, ok := tx.Statement.Dest.(*models.Organization)
				if !ok || loaded.ID != org.ID || transitioned {
					return
				}
				transitioned = true
				if action == models.OrganizationSuspensionActionSuspend {
					tx.AddError(org.Suspend(db, r.Account.ID, "review suspension"))
					return
				}
				tx.AddError(org.Reactivate(db, r.Account.ID))
			}))
			t.Cleanup(func() { _ = db.Callback().Query().Remove(callback) })

			response, err := UpdateOrganization(t.Context(), org.ID.String(), &protos.Organization{
				Metadata: &protos.Organization_Metadata{
					Name: proto.String("Updated organization"), Description: "Updated description", Slug: support.RandomName("updated"),
				},
			})
			require.NoError(t, err)
			require.True(t, transitioned, "transition must overlap the settings request")

			stored, err := models.FindOrganizationByID(org.ID.String())
			require.NoError(t, err)
			assert.Equal(t, response.Organization.Metadata.GetName(), stored.Name)
			assert.Equal(t, response.Organization.Metadata.Description, stored.Description)
			assert.Equal(t, response.Organization.Metadata.Slug, stored.Slug)
			if org.SuspendedAt == nil {
				assert.Nil(t, stored.SuspendedAt)
			} else {
				require.NotNil(t, stored.SuspendedAt)
				assert.True(t, org.SuspendedAt.Equal(*stored.SuspendedAt))
			}
			assert.Equal(t, org.SuspendedByAccountID, stored.SuspendedByAccountID)
			assert.Equal(t, org.SuspensionReason, stored.SuspensionReason)

			events, err := models.ListOrganizationSuspensionEvents(db, org.ID)
			require.NoError(t, err)
			if action == models.OrganizationSuspensionActionSuspend {
				require.Len(t, events, 1)
				assert.Nil(t, events[0].CancellationCompletedAt)
			} else {
				require.Len(t, events, 2)
				assert.NotNil(t, events[1].CancellationCompletedAt)
			}
			assert.Equal(t, action, events[0].Action)
			assert.Equal(t, r.Account.ID, events[0].AccountID)
			assert.Equal(t, org.SuspensionReason, events[0].Reason)
		})
	}
}

func (r *organizationGroupRecorder) Capture(productanalytics.Event) {}

func (r *organizationGroupRecorder) IdentifyOrganizationGroup(identity productanalytics.OrganizationGroupIdentity) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.groups = append(r.groups, identity)
}

func (r *organizationGroupRecorder) Close() error { return nil }

func (r *organizationGroupRecorder) Enabled() bool { return true }

func (r *organizationGroupRecorder) snapshot() []productanalytics.OrganizationGroupIdentity {
	r.mu.Lock()
	defer r.mu.Unlock()
	copied := make([]productanalytics.OrganizationGroupIdentity, len(r.groups))
	copy(copied, r.groups)
	return copied
}

func (r *organizationGroupRecorder) reset() {
	r.mu.Lock()
	r.groups = nil
	r.mu.Unlock()
}

func TestUpdateOrganizationIdentifiesGroupWhenNameOrSlugChanges(t *testing.T) {
	r := support.Setup(t)
	recorder := &organizationGroupRecorder{}
	previous := productanalytics.SetCurrent(recorder)
	t.Cleanup(func() {
		productanalytics.SetCurrent(previous)
	})
	ctx := authentication.SetAccountIDInMetadata(context.Background(), r.Account.ID.String())

	t.Run("name change identifies the group", func(t *testing.T) {
		recorder.reset()
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		_, err = UpdateOrganization(ctx, org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Name: proto.String("  Renamed Organization  "),
			},
		})
		require.NoError(t, err)

		groups := recorder.snapshot()
		require.Len(t, groups, 1)
		assert.Equal(t, org.ID.String(), groups[0].ID)
		assert.Equal(t, "Renamed Organization", groups[0].Name)
		assert.Equal(t, org.Slug, groups[0].Slug)
		assert.Equal(t, r.Account.ID.String(), groups[0].AccountID)
	})

	t.Run("slug change identifies the group", func(t *testing.T) {
		recorder.reset()
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)
		nextSlug := support.RandomName("slug")

		_, err = UpdateOrganization(ctx, org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Slug: nextSlug,
			},
		})
		require.NoError(t, err)

		groups := recorder.snapshot()
		require.Len(t, groups, 1)
		assert.Equal(t, org.ID.String(), groups[0].ID)
		assert.Equal(t, org.Name, groups[0].Name)
		assert.Equal(t, nextSlug, groups[0].Slug)
		assert.Equal(t, r.Account.ID.String(), groups[0].AccountID)
	})

	t.Run("description-only save does not identify the group", func(t *testing.T) {
		recorder.reset()
		org, err := models.CreateOrganization(support.RandomName("org"), "")
		require.NoError(t, err)

		_, err = UpdateOrganization(ctx, org.ID.String(), &protos.Organization{
			Metadata: &protos.Organization_Metadata{
				Description: "only the description",
			},
		})
		require.NoError(t, err)

		assert.Empty(t, recorder.snapshot())
	})
}
