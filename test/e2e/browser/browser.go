// Package browser owns the local Playwright processes used by the root E2E suite.
package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"

	pw "github.com/mxschmitt/playwright-go"
)

const cleanupTimeout = 30 * time.Second

type Browser struct {
	Context       pw.BrowserContext
	browser       pw.Browser
	runner        *pw.Playwright
	driver        *os.Process
	chromiumGroup int
	recording     bool
}

func Start(options pw.BrowserNewContextOptions) (*Browser, error) {
	runner, err := pw.Run()
	if err != nil {
		return nil, fmt.Errorf("start Playwright: %w", err)
	}
	b := &Browser{runner: runner, recording: options.RecordVideo != nil}
	if err := b.launch(options); err != nil {
		return nil, errors.Join(err, b.Shutdown())
	}
	return b, nil
}

func (b *Browser) launch(options pw.BrowserNewContextOptions) error {
	if b.runner.Pid() <= 0 {
		return errors.New("Playwright driver PID is unavailable")
	}
	driver, err := os.FindProcess(b.runner.Pid())
	if err != nil {
		return fmt.Errorf("find Playwright driver process: %w", err)
	}
	b.driver = driver
	b.browser, err = b.runner.Chromium.Launch()
	if err != nil {
		return fmt.Errorf("launch Chromium: %w", err)
	}
	b.chromiumGroup, err = chromiumProcessGroup(b.browser)
	if err != nil {
		return fmt.Errorf("find Chromium process group: %w", err)
	}
	b.Context, err = b.browser.NewContext(options)
	if err != nil {
		return fmt.Errorf("create browser context: %w", err)
	}
	return nil
}

func chromiumProcessGroup(browser pw.Browser) (int, error) {
	cdp, err := browser.NewBrowserCDPSession()
	if err != nil {
		return 0, err
	}
	result, err := cdp.Send("SystemInfo.getProcessInfo", nil)
	if err := errors.Join(err, cdp.Detach()); err != nil {
		return 0, err
	}
	info, _ := result.(map[string]any)
	processes, _ := info["processInfo"].([]any)
	for _, item := range processes {
		process, _ := item.(map[string]any)
		if process["type"] != "browser" {
			continue
		}
		id, _ := process["id"].(float64)
		pid := int(id)
		// Playwright starts Chromium as the leader of its own process group.
		if group, err := syscall.Getpgid(pid); err == nil && group == pid && pid > 1 {
			return group, nil
		}
	}
	return 0, errors.New("Chromium is not a process group leader")
}

// ClosePage saves a best-effort screenshot on failure and then closes the page.
// A recorded failure video stays in the context's recording directory.
func (b *Browser) ClosePage(page pw.Page, screenshot string) error {
	if b.runner == nil {
		return nil // An earlier cleanup already retired these processes.
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	var screenshotErr error
	if screenshot != "" {
		screenshotErr = b.cleanup(ctx, "save screenshot", func() error {
			_, err := page.Screenshot(pw.PageScreenshotOptions{
				Path: pw.String(screenshot), FullPage: pw.Bool(true), Timeout: pw.Float(10000),
			})
			return err
		})
		if b.runner == nil {
			return screenshotErr
		}
	}
	closeErr := b.cleanup(ctx, "close page", func() error { return page.Close() })
	if closeErr != nil || screenshot != "" || !b.recording {
		return errors.Join(screenshotErr, closeErr)
	}
	return b.cleanup(ctx, "delete test video", func() error { return page.Video().Delete() })
}

func (b *Browser) Shutdown() error {
	if b.runner == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()
	var contextErr, browserErr error
	if b.recording && b.Context != nil {
		contextErr = b.cleanup(ctx, "close browser context", func() error { return b.Context.Close() })
	}
	if b.runner != nil && b.browser != nil {
		instance := b.browser
		browserErr = b.cleanup(ctx, "close browser", func() error { return instance.Close() })
		if browserErr == nil {
			b.chromiumGroup = 0
		}
	}
	if b.runner == nil {
		return errors.Join(contextErr, browserErr)
	}
	stopErr := b.cleanup(ctx, "stop Playwright driver", b.runner.Stop)
	if browserErr != nil || stopErr != nil {
		return errors.Join(contextErr, browserErr, stopErr, b.retire())
	}
	b.runner = nil
	if b.driver != nil {
		_ = b.driver.Release()
	}
	return errors.Join(contextErr, browserErr)
}

// Cleanup calls must use a Go deadline: a stalled transport cannot deliver a
// Playwright timeout. Killing the driver closes its pipes and unblocks RPCs.
func (b *Browser) cleanup(ctx context.Context, operation string, run func() error) error {
	done := make(chan error, 1)
	if ctx.Err() == nil {
		go func() { done <- run() }()
		select {
		case err := <-done:
			if err != nil {
				return fmt.Errorf("%s: %w", operation, err)
			}
			return nil
		case <-ctx.Done():
		}
	}
	return errors.Join(fmt.Errorf("%s: timed out after %s", operation, cleanupTimeout), b.retire())
}

func (b *Browser) retire() error {
	if b.runner == nil {
		return nil
	}
	b.runner = nil
	var chromiumErr, driverErr error
	if b.chromiumGroup > 0 {
		if err := syscall.Kill(-b.chromiumGroup, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
			chromiumErr = fmt.Errorf("kill Chromium process group %d: %w", b.chromiumGroup, err)
		}
	}
	if b.driver != nil {
		if err := b.driver.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			driverErr = fmt.Errorf("kill Playwright driver %d: %w", b.driver.Pid, err)
		}
		_ = b.driver.Release()
	}
	return errors.Join(chromiumErr, driverErr)
}

func (b *Browser) Retired() bool { return b.runner == nil }
