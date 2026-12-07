package azureprovider

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
)

func (p *Provider) reconcileLogging(ctx context.Context, fleetID string, vmNames map[string]struct{}) {
	if p.config.DataCollectionRuleID == "" {
		return
	}
	p.loggingMu.Lock()
	for name, owner := range p.configuredLogging {
		if owner != fleetID {
			continue
		}
		if _, exists := vmNames[name]; !exists {
			delete(p.configuredLogging, name)
		}
	}
	p.loggingMu.Unlock()

	// Share one retry budget across the fleet so an outage cannot delay every VM.
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for name := range vmNames {
		if ctx.Err() != nil {
			return
		}
		p.ensureLogging(ctx, name, fleetID)
	}
}

func (p *Provider) ensureLogging(ctx context.Context, name, fleetID string) {
	if p.config.DataCollectionRuleID == "" {
		return
	}
	p.loggingMu.Lock()
	_, configured := p.configuredLogging[name]
	p.loggingMu.Unlock()
	if configured {
		return
	}
	if err := p.configureLogging(ctx, name); err != nil {
		p.log.Warn("Azure runner log setup failed", slog.String("vm_name", name), slog.Any("error", err))
		return
	}
	p.loggingMu.Lock()
	p.configuredLogging[name] = fleetID
	p.loggingMu.Unlock()
}

func (p *Provider) configureLogging(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()

	resourceID := fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Compute/virtualMachines/%s",
		p.config.SubscriptionID, p.config.ResourceGroup, name)
	if err := p.client.AssociateDataCollectionRule(ctx, resourceID, p.config.DataCollectionRuleID); err != nil {
		return fmt.Errorf("associate Azure Monitor data collection rule: %w", err)
	}
	extension := armcompute.VirtualMachineExtension{
		Location: to.Ptr(p.config.Location),
		Properties: &armcompute.VirtualMachineExtensionProperties{
			Publisher:               to.Ptr("Microsoft.Azure.Monitor"),
			Type:                    to.Ptr("AzureMonitorLinuxAgent"),
			TypeHandlerVersion:      to.Ptr("1.0"),
			AutoUpgradeMinorVersion: to.Ptr(true),
			EnableAutomaticUpgrade:  to.Ptr(true),
			Settings: map[string]any{
				"authentication": map[string]any{
					"managedIdentity": map[string]any{
						"identifier-name": "mi_res_id", "identifier-value": p.config.IdentityID,
					},
				},
			},
		},
	}
	if err := p.client.CreateVMExtension(ctx, p.config.ResourceGroup, name, extension); err != nil {
		return fmt.Errorf("install Azure Monitor Agent: %w", err)
	}
	return nil
}
