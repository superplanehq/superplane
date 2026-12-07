package azureprovider

import (
	"context"
	"fmt"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
)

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
