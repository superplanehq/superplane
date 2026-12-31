package ntfy

import (
	_ "embed"
	"sync"

	"github.com/superplanehq/superplane/pkg/utils"
)

//go:embed example_output_send_notification.json
var exampleOutputSendNotificationBytes []byte

var exampleOutputSendNotificationOnce sync.Once
var exampleOutputSendNotification map[string]any

func (s *SendNotification) ExampleOutput() map[string]any {
	return utils.UnmarshalEmbeddedJSON(&exampleOutputSendNotificationOnce, exampleOutputSendNotificationBytes, &exampleOutputSendNotification)
}
