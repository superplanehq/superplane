package contexts

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/crypto"
	"github.com/superplanehq/superplane/pkg/encryption"
	"github.com/superplanehq/superplane/pkg/logging"
	"github.com/superplanehq/superplane/pkg/models"
	"github.com/superplanehq/superplane/pkg/registry"
	"gorm.io/gorm"
)

/*
 * SecretsContext implements core.SecretsContext,
 * resolving organization secret key values for component execution.
 */
type SecretsContext struct {
	tx             *gorm.DB
	registry       *registry.Registry
	encryptor      crypto.Encryptor
	organizationID uuid.UUID
	runID          uuid.UUID
}

func (c *SecretsContext) WithRun(runID uuid.UUID) *SecretsContext {
	c.runID = runID
	return c
}

func NewSecretsContext(tx *gorm.DB, reg *registry.Registry, organizationID uuid.UUID, encryptor crypto.Encryptor) *SecretsContext {
	return &SecretsContext{
		tx:             tx,
		encryptor:      encryption.ForDB(tx, encryptor),
		registry:       reg,
		organizationID: organizationID,
	}
}

func (c *SecretsContext) GetKey(secretName, keyName string) ([]byte, error) {
	if secretName == "" || keyName == "" {
		return nil, core.ErrSecretKeyNotFound
	}

	secret, err := models.FindSecretByNameInTransaction(c.tx, models.DomainTypeOrganization, c.organizationID, secretName)
	if err != nil {
		return nil, err
	}

	data, err := c.decryptSecretData(secret)
	if err != nil {
		return nil, err
	}

	val, ok := data[keyName]
	if !ok || val == "" {
		return nil, core.ErrSecretKeyNotFound
	}

	return []byte(val), nil
}

func (c *SecretsContext) GetSecretKeys(secretName string) (map[string][]byte, error) {
	secretName = strings.TrimSpace(secretName)
	if secretName == "" {
		return nil, fmt.Errorf("secret name is required")
	}

	secret, err := models.FindSecretByNameInTransaction(c.tx, models.DomainTypeOrganization, c.organizationID, secretName)
	if err != nil {
		return nil, err
	}

	data, err := c.decryptSecretData(secret)
	if err != nil {
		return nil, err
	}

	keys := make(map[string][]byte, len(data))
	for name, value := range data {
		name = strings.TrimSpace(name)
		if name == "" || value == "" {
			continue
		}
		keys[name] = []byte(value)
	}

	if len(keys) == 0 {
		return nil, fmt.Errorf("secret %q has no keys", secretName)
	}

	return keys, nil
}

func (c *SecretsContext) GetIntegrationSecrets(integrationName string) (core.IntegrationSecrets, error) {
	return c.integrationSecrets(integrationName, "")
}

// Bedrock credentials are only available to the native agent credential path.
func (c *SecretsContext) GetBedrockAgentSecrets(integrationName string) (core.IntegrationSecrets, error) {
	if err := models.RequireOrganizationBYOKAccess(c.tx, c.organizationID, models.UsageProviderBedrock); err != nil {
		return core.IntegrationSecrets{}, err
	}
	return c.integrationSecrets(integrationName, models.UsageProviderBedrock)
}

func (c *SecretsContext) integrationSecrets(integrationName, expectedProvider string) (core.IntegrationSecrets, error) {
	name := strings.TrimSpace(integrationName)
	if name == "" {
		return core.IntegrationSecrets{}, fmt.Errorf("integration name is required")
	}

	integration, err := models.FindIntegrationByName(c.tx, c.organizationID, name)
	if err != nil {
		return core.IntegrationSecrets{}, err
	}

	if integration.State != models.IntegrationStateReady {
		return core.IntegrationSecrets{}, fmt.Errorf("integration %q is not ready", integration.InstallationName)
	}
	if (integration.AppName == models.UsageProviderBedrock) != (expectedProvider == models.UsageProviderBedrock) {
		return core.IntegrationSecrets{}, fmt.Errorf("select an Amazon Bedrock connection only for an Amazon Bedrock workspace agent")
	}

	integrationImpl, err := c.registry.GetIntegration(integration.AppName)
	if err != nil {
		return core.IntegrationSecrets{}, err
	}

	provider, ok := registry.UnwrapIntegration(integrationImpl).(core.IntegrationSecretProvider)
	if !ok {
		return core.IntegrationSecrets{}, fmt.Errorf("integration %q does not provide secrets", integration.InstallationName)
	}

	secretCtx := core.IntegrationSecretContext{
		Logger:      logging.ForIntegration(*integration),
		HTTP:        c.registry.HTTPContextInTransaction(c.tx),
		Integration: NewIntegrationContext(c.tx, nil, integration, c.encryptor, c.registry, nil),
	}
	refinement := false
	if c.runID != uuid.Nil {
		refinement, err = models.IsAnalysisSessionRun(c.tx, c.organizationID, c.runID)
		if err != nil {
			return core.IntegrationSecrets{}, fmt.Errorf("check refinement repository access: %w", err)
		}
		secretCtx.ReadOnlyRepositoryAccess = refinement && integration.AppName == models.ProviderGitHub
	}

	secrets, err := provider.ResolveSecrets(secretCtx)
	secrets.Refinement = refinement
	if refinement && (integration.AppName == models.ProviderGitHub || integration.AppName == models.ProviderBitbucket) {
		secrets.CheckoutOnly = true
	}
	return secrets, err
}

func (c *SecretsContext) decryptSecretData(secret *models.Secret) (map[string]string, error) {
	plain, err := c.encryptor.Decrypt(context.Background(), secret.Data, []byte(secret.Name))
	if err != nil {
		return nil, err
	}

	var data map[string]string
	if len(plain) == 0 {
		return make(map[string]string), nil
	}
	if err := json.Unmarshal(plain, &data); err != nil {
		return nil, err
	}
	return data, nil
}
