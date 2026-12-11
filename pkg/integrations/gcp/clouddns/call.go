package clouddns

import (
	"fmt"

	"github.com/superplanehq/superplane/pkg/configuration"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/gcp/common"
)

func (c *UpdateRecord) RunnerConfiguration() []configuration.Field {
	fields := c.Configuration()
	for i := range fields {
		if fields[i].Name == "ttl" {
			fields[i].Required = false
			fields[i].Default = nil
		}
	}
	return fields
}

func (c *CreateRecord) RunnerConfiguration() []configuration.Field {
	fields := c.Configuration()
	for i := range fields {
		if fields[i].Name == "ttl" {
			fields[i].Default = 300
		}
	}
	return fields
}

func dnsChangeDefinition(description string, partial bool) core.ActionCallDefinition {
	return core.ActionCallDefinition{Description: description + " Use getChange to check completion.", PartialUpdate: partial, OutputSchema: core.ObjectCallSchema("GCPDNSChangeReference", map[string]any{
		"change": map[string]any{"type": "string"}, "projectId": map[string]any{"type": "string"}, "managedZone": map[string]any{"type": "string"}, "status": map[string]any{"type": "string"},
	}, "change", "projectId", "managedZone", "status")}
}

func (*CreateRecord) CallDefinition() core.ActionCallDefinition {
	return dnsChangeDefinition("Submit a DNS record creation.", false)
}
func (*UpdateRecord) CallDefinition() core.ActionCallDefinition {
	return dnsChangeDefinition("Submit a DNS record update. Omit ttl to keep its current value.", true)
}
func (*DeleteRecord) CallDefinition() core.ActionCallDefinition {
	return dnsChangeDefinition("Submit a DNS record deletion.", false)
}

func dnsCallClient(ctx core.ActionCallContext, zone string) (Client, error) {
	client, err := getClient(ctx.HTTP, ctx.Integration)
	if err != nil {
		return nil, err
	}
	return client, common.ValidateResourceSegments(client.ProjectID(), zone)
}

func submitDNSChange(ctx core.ActionCallContext, client Client, zone string, additions, deletions []ResourceRecordSet) (any, error) {
	change, err := applyChange(ctx.Context, client, client.ProjectID(), zone, additions, deletions)
	if err != nil {
		return nil, err
	}
	return map[string]any{"change": change.ID, "projectId": client.ProjectID(), "managedZone": zone, "status": change.Status}, nil
}

func (*CreateRecord) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeCreateRecordConfig(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateRrdatas(config.Rrdatas); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := dnsCallClient(ctx, config.ManagedZone)
	if err != nil {
		return nil, err
	}
	return submitDNSChange(ctx, client, config.ManagedZone, []ResourceRecordSet{{Name: config.Name, Type: config.Type, TTL: config.TTL, Rrdatas: config.Rrdatas}}, nil)
}

func (*UpdateRecord) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeUpdateRecordConfig(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	if err := validateRrdatas(config.Rrdatas); err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := dnsCallClient(ctx, config.ManagedZone)
	if err != nil {
		return nil, err
	}
	existing, err := getRecordSet(ctx.Context, client, client.ProjectID(), config.ManagedZone, config.Name, config.Type)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, &common.GCPAPIError{StatusCode: 404, Message: "record not found"}
	}
	updated := *existing
	updated.Rrdatas = config.Rrdatas
	if _, supplied := ctx.Configuration.(map[string]any)["ttl"]; supplied {
		updated.TTL = config.TTL
	}
	return submitDNSChange(ctx, client, config.ManagedZone, []ResourceRecordSet{updated}, []ResourceRecordSet{*existing})
}

func (*DeleteRecord) Call(ctx core.ActionCallContext) (any, error) {
	config, err := decodeDeleteRecordConfig(ctx.Configuration)
	if err != nil {
		return nil, &core.ActionInputError{Err: err}
	}
	client, err := dnsCallClient(ctx, config.ManagedZone)
	if err != nil {
		return nil, err
	}
	if config.Name == "" {
		return nil, &core.ActionInputError{Err: fmt.Errorf("record name is required")}
	}
	var records []ResourceRecordSet
	if config.Type == "" {
		records, err = listRecordSetsByName(ctx.Context, client, client.ProjectID(), config.ManagedZone, config.Name)
	} else {
		var record *ResourceRecordSet
		record, err = getRecordSet(ctx.Context, client, client.ProjectID(), config.ManagedZone, config.Name, config.Type)
		if record != nil {
			records = append(records, *record)
		}
	}
	if err != nil {
		return nil, err
	}
	if len(records) == 0 {
		return nil, &common.GCPAPIError{StatusCode: 404, Message: "record not found"}
	}
	return submitDNSChange(ctx, client, config.ManagedZone, nil, records)
}
