package e2e

import (
	"fmt"
	"os"
	"testing"
)

var ctx *TestContext

func TestMain(m *testing.M) {
	ctx = NewTestContext(m)
	ctx.Start()

	code := m.Run()
	if err := ctx.Shutdown(); err != nil {
		fmt.Fprintf(os.Stderr, "E2E shutdown: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}
