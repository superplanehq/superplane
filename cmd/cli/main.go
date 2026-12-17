package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/superplanehq/superplane/pkg/cli"
	"github.com/superplanehq/superplane/pkg/cli/core"
)

func main() {
	if cli.ShouldStartUpdateCheck(os.Args[1:]) {
		cli.StartUpdateCheck()
	}
	err := cli.RootCmd.Execute()
	var reported *core.ReportedError
	if errors.As(err, &reported) {
		os.Exit(1)
	}
	cli.PrintUpdateNotice()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
