//go:build !linux

package agent

import (
	"errors"
	"os"
	"os/exec"
)

var errUnsupportedMemory = errors.New("EC2 task memory isolation requires Linux")

func taskMemoryBudget() (string, uint64, error)         { return "", 0, errUnsupportedMemory }
func (*TaskIsolation) newTaskMemory() (*os.File, error) { return nil, errUnsupportedMemory }
func attachTaskMemory(*exec.Cmd, *os.File)              {}
func removeTaskMemory(*os.File)                         {}
func (*hostSandbox) memoryResult(string) error          { return errUnsupportedMemory }
