package core

import (
	"errors"

	"github.com/superplanehq/superplane/pkg/configuration"
)

// ValidateCredential checks the stored shape without reading the secret.
func ValidateCredential(value any) error {
	switch value.(type) {
	case nil, string:
		// Existing literals and expression source remain valid during setup.
		return nil
	default:
		_, err := configuration.DecodeSecretKeyRef(value)
		return err
	}
}

// ResolveCredential returns a request value without changing the configuration snapshot.
func ResolveCredential(value any, secrets SecretsContext) (string, error) {
	if value == nil {
		return "", nil
	}
	if text, ok := value.(string); ok {
		return text, nil
	}
	ref, err := configuration.DecodeSecretKeyRef(value)
	if err != nil {
		return "", err
	}
	if secrets != nil {
		if resolved, err := secrets.GetKey(ref.Secret, ref.Key); err == nil {
			return string(resolved), nil
		}
	}
	return "", errors.New("cannot read the selected organization secret key")
}
