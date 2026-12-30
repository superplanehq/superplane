package agent

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	cgroupRoot        = "/sys/fs/cgroup"
	taskMemoryReserve = 128 << 20 // Leave room for the runner and log uploader.
)

// systemd puts the runner and its log uploader in supervisor. Task processes
// live in sibling cgroups so a group OOM kill cannot take the runner with it.
func taskMemoryBudget() (string, uint64, error) {
	data, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return "", 0, err
	}
	path, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "0::/")
	if !ok || !filepath.IsLocal(path) || filepath.Base(path) != "supervisor" {
		return "", 0, errors.New("EC2 runner requires a delegated cgroup v2 supervisor subgroup")
	}
	parent := filepath.Join(cgroupRoot, filepath.Dir(path))
	if err := writeControl(parent, "cgroup.subtree_control", "+memory"); err != nil {
		return "", 0, err
	}

	var info syscall.Sysinfo_t
	if err := syscall.Sysinfo(&info); err != nil {
		return "", 0, err
	}
	total := uint64(info.Totalram) * uint64(info.Unit)
	ancestors, err := limitedMemoryAncestors(parent, cgroupRoot)
	if err != nil {
		return "", 0, err
	}
	for _, ancestor := range ancestors {
		total = min(total, ancestor.limit)
	}
	return parent, total * 95 / 100, nil
}

type memoryAncestor struct {
	dir   string
	limit uint64
}

func limitedMemoryAncestors(parent, root string) ([]memoryAncestor, error) {
	cgroups, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer cgroups.Close()
	dir, err := filepath.Rel(root, parent)
	if err != nil {
		return nil, err
	}

	var ancestors []memoryAncestor
	for ; ; dir = filepath.Dir(dir) {
		name := filepath.Join(dir, "memory.max")
		value, err := cgroups.ReadFile(name)
		if dir == "." && errors.Is(err, os.ErrNotExist) {
			break
		}
		if err != nil {
			return nil, err
		}
		if limit := strings.TrimSpace(string(value)); limit != "max" {
			n, err := strconv.ParseUint(limit, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", filepath.Join(root, name), err)
			}
			ancestors = append(ancestors, memoryAncestor{filepath.Join(root, dir), n})
		}
		if dir == "." {
			break
		}
	}
	return ancestors, nil
}

func hostMemoryAvailable() (uint64, error) {
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, "MemAvailable:"); ok {
			kb, ok := strings.CutSuffix(strings.TrimSpace(value), " kB")
			if !ok {
				return 0, errors.New("invalid MemAvailable unit in /proc/meminfo")
			}
			n, err := strconv.ParseUint(strings.TrimSpace(kb), 10, 54)
			if err != nil {
				return 0, fmt.Errorf("parse MemAvailable: %w", err)
			}
			return n << 10, nil
		}
	}
	return 0, errors.New("missing MemAvailable in /proc/meminfo")
}

func taskMemoryLimit(parent, root string, ceiling, available uint64) (uint64, error) {
	ancestors, err := limitedMemoryAncestors(parent, root)
	if err != nil {
		return 0, err
	}
	for _, ancestor := range ancestors {
		used, err := memoryCounter(ancestor.dir, "memory.current", "")
		if err != nil {
			return 0, err
		}
		available = min(available, ancestor.limit-min(ancestor.limit, used))
	}
	if available <= taskMemoryReserve {
		return 0, errors.New("insufficient available memory for EC2 task and runner")
	}
	return min(ceiling, available-taskMemoryReserve), nil
}

func writeControl(dir, name, value string) error {
	return os.WriteFile(filepath.Join(dir, name), []byte(value), 0o600) // #nosec G306 G703 -- kernel cgroup control files.
}

func (i *TaskIsolation) newTaskMemory() (*os.File, error) {
	if i.memoryParent == "" || i.memoryLimit == 0 {
		return nil, errors.New("missing EC2 task memory budget")
	}
	available, err := hostMemoryAvailable()
	if err != nil {
		return nil, err
	}
	limit, err := taskMemoryLimit(i.memoryParent, cgroupRoot, i.memoryLimit, available)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(i.memoryParent, "task-")
	if err != nil {
		return nil, err
	}
	for name, value := range map[string]string{
		"memory.max":       strconv.FormatUint(limit, 10),
		"memory.oom.group": "1",
	} {
		if err := writeControl(dir, name, value); err != nil {
			_ = os.Remove(dir)
			return nil, err
		}
	}
	group, err := os.Open(dir) // #nosec G304 -- generated cgroup directory.
	if err != nil {
		_ = os.Remove(dir)
	}
	return group, err
}

func attachTaskMemory(cmd *exec.Cmd, group *os.File) {
	// clone3 places the child in the cgroup before it can run or fork.
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.UseCgroupFD = true
	cmd.SysProcAttr.CgroupFD = int(group.Fd()) // #nosec G115 -- Linux file descriptors are signed ints.
}

func removeTaskMemory(group *os.File) {
	dir := group.Name()
	_ = group.Close()
	if err := writeControl(dir, "cgroup.kill", "1"); err != nil {
		slog.Warn("kill task cgroup", "error", err)
	}
	// cgroup.kill sends SIGKILL but the last process may still be exiting.
	deadline := time.Now().Add(time.Second)
	for {
		err := os.Remove(dir)
		if err == nil {
			return
		}
		if !errors.Is(err, syscall.EBUSY) || time.Now().After(deadline) {
			slog.Warn("remove task cgroup", "error", err)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func memoryCounter(dir, name, prefix string) (uint64, error) {
	data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- generated cgroup directory.
	if err != nil {
		return 0, err
	}
	for line := range strings.Lines(string(data)) {
		if value, ok := strings.CutPrefix(line, prefix); ok {
			return strconv.ParseUint(strings.TrimSpace(value), 10, 64)
		}
	}
	return 0, fmt.Errorf("missing %s counter in %s", strings.TrimSpace(prefix), name)
}

func (s *hostSandbox) memoryResult(taskID string) error {
	dir := s.memory.Name()
	kills, err := memoryCounter(dir, "memory.events", "oom_kill ")
	if err != nil {
		return err
	}
	limit, err := memoryCounter(dir, "memory.max", "")
	if err != nil {
		return err
	}
	peak, err := memoryCounter(dir, "memory.peak", "")
	slog.Info("task memory usage", "task_id", taskID, "peak_bytes", peak, "limit_bytes", limit, "oom_kill", kills)
	if kills > 0 {
		// oom_kill also counts victims of host or ancestor OOMs. Local oom
		// events indicate that the task's own limit was reached before reclaim could satisfy an allocation.
		localOOMs, localErr := memoryCounter(dir, "memory.events.local", "oom ")
		if localErr != nil {
			slog.Warn("read task-local OOM events", "task_id", taskID, "error", localErr)
		}
		return &taskMemoryError{peak: peak, limit: limit, taskLimit: localOOMs > 0 && localErr == nil}
	}
	return err
}
