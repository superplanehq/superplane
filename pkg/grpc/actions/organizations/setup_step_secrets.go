package organizations

import (
	"fmt"

	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/workers/contexts"
)

// Setup submissions can create secrets and read them back during validation.
// Updates and deletes belong to secret edits and step reverts.
type setupStepSecrets struct {
	reader  *contexts.IntegrationSecretStorage
	creates []core.IntegrationSecretDefinition
}

func (s *setupStepSecrets) Get(name string) (string, error) {
	for _, def := range s.creates {
		if def.Name == name {
			return def.Value, nil
		}
	}
	return s.reader.Get(name)
}

func (s *setupStepSecrets) Create(def core.IntegrationSecretDefinition) error {
	if def.Name == "" {
		return fmt.Errorf("secret name is required")
	}
	for _, staged := range s.creates {
		if staged.Name == def.Name {
			return fmt.Errorf("secret %s already exists", def.Name)
		}
	}
	exists, err := s.reader.Exists(def.Name)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("secret %s already exists", def.Name)
	}
	s.creates = append(s.creates, def)
	return nil
}

func (s *setupStepSecrets) CreateMany(defs []core.IntegrationSecretDefinition) error {
	for _, def := range defs {
		if err := s.Create(def); err != nil {
			return err
		}
	}
	return nil
}

func (*setupStepSecrets) Update(string, string) error {
	return fmt.Errorf("setup submissions cannot update secrets")
}

func (*setupStepSecrets) Delete(string) error {
	return fmt.Errorf("setup submissions cannot delete secrets")
}
