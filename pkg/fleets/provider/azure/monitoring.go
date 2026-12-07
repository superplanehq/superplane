package azureprovider

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
)

type loggingSetup struct {
	fleetID    string
	cancel     context.CancelFunc
	done       chan struct{}
	configured bool
}

func (p *Provider) reconcileLogging(ctx context.Context, fleetID string, vmNames map[string]struct{}) {
	if p.config.DataCollectionRuleID == "" {
		return
	}
	p.loggingMu.Lock()
	for name, setup := range p.loggingSetups {
		if setup.fleetID != fleetID {
			continue
		}
		if _, exists := vmNames[name]; !exists {
			setup.cancel()
			delete(p.loggingSetups, name)
		}
	}
	p.loggingMu.Unlock()
	for name := range vmNames {
		p.ensureLogging(ctx, name, fleetID)
	}
}

func (p *Provider) ensureLogging(ctx context.Context, name, fleetID string) {
	if p.config.DataCollectionRuleID == "" || ctx.Err() != nil {
		return
	}
	p.loggingMu.Lock()
	defer p.loggingMu.Unlock()
	if setup := p.loggingSetups[name]; setup != nil {
		select {
		case <-setup.done:
			if setup.configured {
				return
			}
		default:
			return
		}
	}
	// Only ARM requests have a deadline; Azure owns the long-running installation.
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	setup := &loggingSetup{fleetID: fleetID, cancel: cancel, done: make(chan struct{})}
	p.loggingSetups[name] = setup
	go func() {
		defer close(setup.done)
		defer cancel()
		configured, err := p.configureLogging(ctx, name)
		setup.configured = configured
		if err != nil && ctx.Err() != context.Canceled {
			p.log.Warn("Azure runner log setup failed", slog.String("vm_name", name), slog.Any("error", err))
		}
	}()
}

func (p *Provider) configureLogging(ctx context.Context, name string) (bool, error) {
	resourceID := fmt.Sprintf("/subscriptions/%s/resourceGroups/%s/providers/Microsoft.Compute/virtualMachines/%s",
		p.config.SubscriptionID, p.config.ResourceGroup, name)
	if err := p.client.AssociateDataCollectionRule(ctx, resourceID, p.config.DataCollectionRuleID); err != nil {
		return false, fmt.Errorf("associate Azure Monitor data collection rule: %w", err)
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
	configured, err := p.client.EnsureVMExtension(ctx, p.config.ResourceGroup, name, extension)
	if err != nil {
		return false, fmt.Errorf("install Azure Monitor Agent: %w", err)
	}
	return configured, nil
}
