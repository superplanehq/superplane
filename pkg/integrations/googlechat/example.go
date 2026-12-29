package googlechat

import (
	_ "embed"
	"sync"

	"github.com/superplanehq/superplane/pkg/utils"
)

//go:embed example_output_send_message.json
var exampleOutputSendMessageBytes []byte

var exampleOutputOnce sync.Once
var exampleOutput map[string]any

func (c *SendMessage) ExampleOutput() map[string]any {
	return utils.UnmarshalEmbeddedJSON(&exampleOutputOnce, exampleOutputSendMessageBytes, &exampleOutput)
}
