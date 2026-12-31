//go:build !linux

package agent

func (*hostSandbox) monitorMemory(string) func() { return func() {} }
