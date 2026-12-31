package whatsapp

import (
	_ "embed"
	"sync"

	"github.com/superplanehq/superplane/pkg/utils"
)

//go:embed example_output_send_message.json
var exampleOutputSendMessageBytes []byte

//go:embed example_data_on_message_received.json
var exampleDataOnMessageReceivedBytes []byte

var exampleOutputSendMessageOnce sync.Once
var exampleOutputSendMessage map[string]any

var exampleDataOnMessageReceivedOnce sync.Once
var exampleDataOnMessageReceived map[string]any

func (c *SendMessage) ExampleOutput() map[string]any {
	return utils.UnmarshalEmbeddedJSON(&exampleOutputSendMessageOnce, exampleOutputSendMessageBytes, &exampleOutputSendMessage)
}

func onMessageReceivedExampleData() map[string]any {
	return utils.UnmarshalEmbeddedJSON(
		&exampleDataOnMessageReceivedOnce,
		exampleDataOnMessageReceivedBytes,
		&exampleDataOnMessageReceived,
	)
}
