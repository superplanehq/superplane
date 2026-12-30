package agent

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTaskMemorySampleIncludesTaskUsageAndProcesses(t *testing.T) {
	dir := t.TempDir()
	counters := map[string]string{
		"memory.current": "104857600", "memory.peak": "209715200",
		"memory.max": "1073741824", "memory.events": "oom 0\noom_kill 0\n",
		"cgroup.procs": strconv.Itoa(os.Getpid()) + "\n2147483647\n",
	}
	for name, value := range counters {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(value), 0600))
	}
	sample, err := readTaskMemorySample(dir)
	require.NoError(t, err)
	require.Equal(t, uint64(104857600), sample.Current)
	require.Equal(t, uint64(209715200), sample.Peak)
	require.Equal(t, uint64(1073741824), sample.Limit)
	require.Zero(t, sample.Kills)
	require.Len(t, sample.Processes, 1)
	require.Equal(t, os.Getpid(), sample.Processes[0].PID)
	require.NotEmpty(t, sample.Processes[0].Name)
	require.Positive(t, sample.Processes[0].RSSBytes)
	require.NoError(t, os.Remove(filepath.Join(dir, "memory.current")))
	_, err = readTaskMemorySample(dir)
	require.ErrorIs(t, err, os.ErrNotExist)
}
