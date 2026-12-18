package authorization

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckOrganizationPermission(t *testing.T) {
	policyError := errors.New("policy unavailable")
	checker := &changingPermissionChecker{}
	for _, result := range []struct {
		name    string
		allowed bool
		err     error
	}{
		{name: "denied"},
		{name: "granted", allowed: true},
		{name: "policy error after allow", err: policyError},
	} {
		t.Run(result.name, func(t *testing.T) {
			checker.allowed = result.allowed
			checker.err = result.err
			allowed, err := checkOrganizationPermission(t.Context(), checker, "user-123", "org-456", "canvases", "read")
			require.ErrorIs(t, err, result.err)
			assert.Equal(t, result.allowed, allowed)
		})
	}
}

type changingPermissionChecker struct {
	allowed bool
	err     error
}

func (c *changingPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return c.allowed, c.err
}

type denyingPermissionChecker struct{}

func (denyingPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return false, nil
}

type allowingPermissionChecker struct{}

func (allowingPermissionChecker) CheckOrganizationPermission(_ context.Context, _, _, _, _ string) (bool, error) {
	return true, nil
}
