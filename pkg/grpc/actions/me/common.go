package me

import (
	"context"

	"github.com/superplanehq/superplane/pkg/authentication"
	grpcerrors "github.com/superplanehq/superplane/pkg/grpc/errors"
	"github.com/superplanehq/superplane/pkg/models"
	pb "github.com/superplanehq/superplane/pkg/protos/me"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func requireUnscopedPersonalTokenMutation(ctx context.Context) error {
	md, _ := metadata.FromIncomingContext(ctx)
	// Empty or malformed scope metadata must not grant unrestricted access.
	if _, restricted := md[authentication.TokenScopesMetadataKey]; restricted {
		return grpcerrors.PermissionDenied(nil, "scoped credentials cannot manage personal tokens")
	}

	return nil
}

func serializeUserAPIToken(token *models.UserAPIToken) *pb.UserAPIToken {
	out := &pb.UserAPIToken{
		Id:        token.ID.String(),
		Name:      token.Name,
		CreatedAt: timestamppb.New(token.CreatedAt),
	}

	if token.LastUsedAt != nil {
		out.LastUsedAt = timestamppb.New(*token.LastUsedAt)
	}

	return out
}
