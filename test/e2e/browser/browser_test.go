//go:build linux

package browser

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	pw "github.com/mxschmitt/playwright-go"
	"github.com/stretchr/testify/require"
)

func TestBrowserCleanup(t *testing.T) {
	b, err := Start(pw.BrowserNewContextOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, b.Shutdown()) })

	page, err := b.Context.NewPage()
	require.NoError(t, err)
	// A failed test supplies a screenshot path to cleanup before it closes the page.
	screenshot := filepath.Join(t.TempDir(), "failure.png")
	require.NoError(t, b.ClosePage(page, screenshot))
	require.True(t, page.IsClosed())
	require.FileExists(t, screenshot)

	page, err = b.Context.NewPage()
	require.NoError(t, err)
	driver, err := os.FindProcess(b.runner.Pid())
	require.NoError(t, err)
	defer driver.Release()
	chromiumGroup := b.chromiumGroup
	require.NoError(t, driver.Signal(syscall.SIGSTOP))
	// Release the paused driver if a regression leaves cleanup stuck.
	watchdog := time.AfterFunc(cleanupTimeout+5*time.Second, func() { _ = driver.Signal(syscall.SIGCONT) })
	defer watchdog.Stop()

	require.ErrorContains(t, b.ClosePage(page, ""), "close page: timed out")
	require.True(t, watchdog.Stop(), "cleanup waited for the watchdog to resume the driver")
	require.True(t, b.Retired())
	require.NoError(t, b.Shutdown())
	require.Eventually(t, func() bool {
		return errors.Is(driver.Signal(syscall.Signal(0)), os.ErrProcessDone)
	}, 2*time.Second, 20*time.Millisecond, "Playwright driver is still running")
	require.Eventually(t, func() bool {
		return !linuxProcessGroupRunning(chromiumGroup)
	}, 2*time.Second, 20*time.Millisecond, "Chromium processes are still running")

	replacement, err := Start(pw.BrowserNewContextOptions{})
	require.NoError(t, err)
	require.NoError(t, replacement.Shutdown())
}

func linuxProcessGroupRunning(group int) bool {
	paths, _ := filepath.Glob("/proc/[0-9]*/stat")
	for _, path := range paths {
		stat, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		// The process name is in parentheses and can contain spaces.
		fields := strings.Fields(string(stat)[strings.LastIndexByte(string(stat), ')')+1:])
		// Orphaned children may be zombies until PID 1 reaps them.
		if len(fields) >= 3 && fields[2] == strconv.Itoa(group) && fields[0] != "Z" {
			return true
		}
	}
	return false
}
