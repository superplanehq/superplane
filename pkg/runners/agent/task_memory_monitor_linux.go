package agent

import (
	"bufio"
	"cmp"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

type taskProcessMemory struct {
	PID      int    `json:"pid"`
	Name     string `json:"name"`
	RSSBytes uint64 `json:"rss_bytes"`
}

type taskMemorySample struct {
	Current   uint64
	Peak      uint64
	Limit     uint64
	Kills     uint64
	Processes []taskProcessMemory
}

func readTaskMemorySample(dir string) (taskMemorySample, error) {
	var sample taskMemorySample
	for name, target := range map[string]*uint64{
		"memory.current": &sample.Current, "memory.peak": &sample.Peak,
		"memory.max": &sample.Limit, "memory.events": &sample.Kills,
	} {
		prefix := ""
		if name == "memory.events" {
			prefix = "oom_kill "
		}
		value, err := memoryCounter(dir, name, prefix)
		if err != nil {
			return sample, err
		}
		*target = value
	}
	members, err := os.ReadFile(filepath.Join(dir, "cgroup.procs")) // #nosec G304 -- runner-owned cgroup directory.
	if err != nil {
		return sample, err
	}
	for _, member := range strings.Fields(string(members)) {
		pid, err := strconv.Atoi(member)
		if err != nil || pid <= 0 {
			continue
		}
		process, err := readProcessMemory(pid)
		if err == nil {
			sample.Processes = append(sample.Processes, process)
		}
	}
	slices.SortFunc(sample.Processes, func(a, b taskProcessMemory) int { return cmp.Compare(b.RSSBytes, a.RSSBytes) })
	sample.Processes = sample.Processes[:min(3, len(sample.Processes))]
	return sample, nil
}

func readProcessMemory(pid int) (taskProcessMemory, error) {
	process := taskProcessMemory{PID: pid}
	file, err := os.Open(fmt.Sprintf("/proc/%d/status", pid)) // #nosec G304 -- numeric process ID from the task cgroup.
	if err != nil {
		return process, err
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if name, ok := strings.CutPrefix(line, "Name:"); ok {
			process.Name = strings.TrimSpace(name)
		}
		if value, ok := strings.CutPrefix(line, "VmRSS:"); ok {
			fields := strings.Fields(value)
			if len(fields) == 2 && fields[1] == "kB" {
				rss, err := strconv.ParseUint(fields[0], 10, 54)
				if err != nil {
					return process, err
				}
				process.RSSBytes = rss << 10
			}
		}
	}
	return process, scanner.Err()
}

func (s *hostSandbox) monitorMemory(taskID string) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				sample, err := readTaskMemorySample(s.memory.Name())
				if err != nil {
					slog.Warn("read task memory sample", "task_id", taskID, "error", err)
					return
				}
				slog.Info("task memory sample", "task_id", taskID, "current_bytes", sample.Current,
					"peak_bytes", sample.Peak, "limit_bytes", sample.Limit, "oom_kill", sample.Kills, "processes", sample.Processes)
			}
		}
	}()
	return func() { close(stop); <-done }
}
