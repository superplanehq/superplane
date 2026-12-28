package contexts

import (
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"gorm.io/gorm"
)

// GitLabSyncContext keeps refresh output private until the sync snapshot is
// confirmed current. A callback can complete while the provider call is in flight.
type GitLabSyncContext struct {
	*IntegrationContext
	secrets map[string]core.IntegrationSecret
	writes  map[string][]byte
	resync  time.Duration
}

func NewGitLabSyncContext(integration *IntegrationContext) (*GitLabSyncContext, error) {
	buffer := &GitLabSyncContext{
		IntegrationContext: integration,
		secrets:            map[string]core.IntegrationSecret{},
		writes:             map[string][]byte{},
	}
	err := integration.tx.Transaction(func(tx *gorm.DB) error {
		current, err := integration.integration.ReloadForGitLabOAuth(tx)
		if err != nil {
			return err
		}
		if !sameGitLabSyncRevision(current.UpdatedAt, integration.integration.UpdatedAt) {
			return gorm.ErrRecordNotFound
		}
		snapshot := NewIntegrationContext(tx, nil, current, integration.encryptor, integration.registry, nil)
		secrets, err := snapshot.GetSecrets()
		if err != nil {
			return err
		}
		for _, secret := range secrets {
			buffer.secrets[secret.Name] = secret
		}
		return nil
	})
	return buffer, err
}

func sameGitLabSyncRevision(current, snapshot *time.Time) bool {
	if current == nil || snapshot == nil {
		return current == snapshot
	}
	return current.Equal(*snapshot)
}

func (c *GitLabSyncContext) GetSecrets() ([]core.IntegrationSecret, error) {
	secrets := make([]core.IntegrationSecret, 0, len(c.secrets))
	for _, secret := range c.secrets {
		secrets = append(secrets, secret)
	}
	return secrets, nil
}

func (c *GitLabSyncContext) SetSecret(name string, value []byte) error {
	c.writes[name] = value
	c.secrets[name] = core.IntegrationSecret{Name: name, Value: value}
	return nil
}

func (c *GitLabSyncContext) ScheduleResync(interval time.Duration) error {
	c.resync = interval
	return nil
}

func (c *GitLabSyncContext) Persist(tx *gorm.DB) (bool, error) {
	saved, err := c.integration.SaveGitLabSync(tx)
	if err != nil || !saved {
		return saved, err
	}
	integration := NewIntegrationContext(tx, nil, c.integration, c.encryptor, c.registry, nil)
	for name, value := range c.writes {
		if err := integration.SetSecret(name, value); err != nil {
			return false, err
		}
	}
	if c.resync > 0 {
		if err := integration.ScheduleResync(c.resync); err != nil {
			return false, err
		}
	}
	return true, nil
}
