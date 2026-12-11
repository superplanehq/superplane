package claude

import _ "embed"

//go:embed run.js
var runScript string

//go:embed claude_subscription.js
var subscriptionScript string

// SubscriptionScript drives `claude setup-token` on a sign-in runner.
func SubscriptionScript() string {
	return subscriptionScript
}
