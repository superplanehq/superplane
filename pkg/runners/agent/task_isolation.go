package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/runners/egress"
	"github.com/superplanehq/superplane/pkg/runners/hosttags"
)

const taskUID = 65534
const taskIdentity = "65534:65534"

// Keep staging mount targets outside the task-writable /tmp.
const hostIsolationStagingDir = "/var/tmp"

// TaskIsolation is configured only on managed EC2 runners, before registration.
type TaskIsolation struct {
	policy          *egress.Policy
	binary          string
	images          []string
	memoryParent    string
	hostMemoryTotal uint64
}

func NewTaskIsolation(config egress.Config, binary string) (*TaskIsolation, error) {
	if runtime.GOOS != "linux" || os.Geteuid() != 0 {
		return nil, errors.New("EC2 task isolation requires a Linux runner service with root privileges")
	}
	policy, err := egress.Compile(config)
	if err != nil {
		return nil, err
	}
	if config.Mode == egress.ModePublic {
		address, err := hosttags.EC2PublicIPv4(context.Background())
		if err != nil {
			return nil, err
		}
		vpcNetworks, err := hosttags.EC2VPCNetworks(context.Background())
		if err != nil {
			return nil, err
		}
		if err := policy.SetPublicNetwork(address, vpcNetworks); err != nil {
			return nil, err
		}
	}
	isolation := &TaskIsolation{policy: policy, binary: binary, images: append([]string(nil), config.Images...)}
	for _, path := range []string{binary, "/usr/bin/bwrap", "/usr/bin/setpriv"} {
		if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
			return nil, fmt.Errorf("EC2 task isolation requires executable %s", path)
		}
	}
	isolation.memoryParent, isolation.hostMemoryTotal, err = taskMemoryBudget()
	if err != nil {
		return nil, fmt.Errorf("configure EC2 task memory: %w", err)
	}
	return isolation, nil
}

func (i *TaskIsolation) Prepare() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	ctx, cleanupNetwork, err := i.network(ctx, "preflight", nil)
	if err != nil {
		return err
	}
	defer cleanupNetwork()
	cmd := exec.CommandContext(ctx, "/usr/bin/true")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	sandbox, cleanupSandbox, err := i.hostSandbox()
	if err != nil {
		return err
	}
	defer cleanupSandbox()
	cleanup, err := hostCommand(context.WithValue(ctx, hostIsolationKey{}, sandbox), cmd)
	if err != nil {
		return err
	}
	defer cleanup()
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("verify EC2 host task isolation: %w: %s", err, output)
	}
	if err := sandbox.memoryResult("preflight"); err != nil {
		return fmt.Errorf("verify EC2 task memory: %w", err)
	}
	if len(i.images) == 0 {
		return nil
	}
	if err := requireDockerSeccomp(ctx); err != nil {
		return err
	}
	for _, image := range i.images {
		if output, err := captureDocker(ctx, "pull", image); err != nil {
			return fmt.Errorf("prepare approved Docker image %s: %w: %s", image, err, output)
		}
	}
	return nil
}

func requireDockerSeccomp(ctx context.Context) error {
	output, err := captureDocker(ctx, "info", "--format", "{{json .SecurityOptions}}")
	if err != nil || !strings.Contains(string(output), "name=seccomp,") {
		return errors.New("EC2 Docker tasks require a daemon with seccomp enabled")
	}
	return nil
}

type taskNetwork struct {
	sockets  string
	proxy    bool
	services []string
}

type taskNetworkKey struct{}

func (i *TaskIsolation) network(ctx context.Context, taskID string, subscription http.Handler) (context.Context, func(), error) {
	if i.policy == nil {
		return ctx, nil, errors.New("missing EC2 task egress policy")
	}
	if !i.policy.Online() && subscription == nil {
		return ctx, func() {}, nil
	}
	dir, err := os.MkdirTemp("/tmp", "sp-egress-")
	if err != nil {
		return ctx, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var stops []func()
	network := taskNetwork{sockets: dir, proxy: i.policy.Online()}
	cleanup := func() {
		cancel()
		for _, stop := range stops {
			stop()
		}
		_ = os.RemoveAll(dir)
	}
	for _, service := range []struct {
		name    string
		handler http.Handler
	}{{"egress", i.policy.Handler(ctx, taskID)}, {"subscription", subscription}} {
		if service.handler == nil || (service.name == "egress" && !i.policy.Online()) {
			continue
		}
		stop, err := egress.ServeSocket(ctx, dir, service.name, service.handler)
		if err != nil {
			cleanup()
			return ctx, nil, err
		}
		stops = append(stops, stop)
		network.services = append(network.services, service.name)
	}
	return context.WithValue(ctx, taskNetworkKey{}, network), cleanup, nil
}

func taskNetworkFrom(ctx context.Context) taskNetwork {
	network, _ := ctx.Value(taskNetworkKey{}).(taskNetwork)
	return network
}

func (n taskNetwork) environment() []string {
	if !n.proxy {
		return nil
	}
	endpoint := "http://" + egress.ProxyAddress
	// Node matches the bracket form of the IPv6 loopback. curl, Go, and Python match the bare form.
	const loopback = "127.0.0.1,localhost,::1,[::1]"
	// Node fetch ignores HTTP(S)_PROXY unless NODE_USE_ENV_PROXY is set.
	return []string{"HTTP_PROXY=" + endpoint, "HTTPS_PROXY=" + endpoint, "http_proxy=" + endpoint,
		"https_proxy=" + endpoint, "NO_PROXY=" + loopback, "no_proxy=" + loopback, "NODE_USE_ENV_PROXY=1"}
}

// Script and task files are staged before launch. Keep credentials runner-owned;
// the read-only bind mount also protects new token files after atomic renewal.
func makeTaskOwned(path string) error {
	root, err := os.OpenRoot(path)
	if err != nil {
		return err
	}
	defer root.Close()
	return fs.WalkDir(root.FS(), ".", func(name string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return root.Lchown(name, taskUID, taskUID)
	})
}

type hostIsolationKey struct{}

type hostSandbox struct {
	isolation   *TaskIsolation
	memory      *os.File
	work        string
	temp        string
	credentials string
	result      string
}

func (i *TaskIsolation) hostSandbox() (*hostSandbox, func(), error) {
	private, err := os.MkdirTemp(hostIsolationStagingDir, "sp-work-")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(private) }
	sandbox := &hostSandbox{isolation: i, work: filepath.Join(private, "work"), temp: filepath.Join(private, "tmp")}
	for _, path := range []string{sandbox.work, sandbox.temp} {
		if err := os.Mkdir(path, 0o700); err != nil {
			cleanup()
			return nil, nil, err
		}
		if err := os.Chown(path, taskUID, taskUID); err != nil {
			cleanup()
			return nil, nil, err
		}
	}
	sandbox.memory, err = i.newTaskMemory()
	if err != nil {
		cleanup()
		return nil, nil, fmt.Errorf("create EC2 task cgroup: %w", err)
	}
	return sandbox, func() {
		removeTaskMemory(sandbox.memory)
		cleanup()
	}, nil
}

func isolatedHost(ctx context.Context) *hostSandbox {
	sandbox, _ := ctx.Value(hostIsolationKey{}).(*hostSandbox)
	return sandbox
}

func hostCommand(ctx context.Context, cmd *exec.Cmd, assets ...string) (func(), error) {
	sandbox := isolatedHost(ctx)
	if sandbox == nil {
		return func() {}, nil
	}
	if sandbox.isolation.policy == nil || sandbox.isolation.binary == "" {
		return nil, errors.New("missing host task isolation controls")
	}
	network := taskNetworkFrom(ctx)
	if sandbox.isolation.policy.Online() && (!network.proxy || !slices.Contains(network.services, "egress")) {
		return nil, errors.New("missing host task egress proxy")
	}
	// Pass task environment only after privilege drop. LD_* and other task
	// settings must never reach the privileged sandbox setup executables.
	// The task identity has a nologin shell in /etc/passwd. Bash and agent tools
	// use it when SHELL is not set. A task value comes later and takes priority.
	environment := append(append([]string{"SHELL=/bin/bash"}, cmd.Env...), network.environment()...)
	args := []string{"bwrap", "--unshare-net", "--unshare-pid", "--unshare-ipc", "--unshare-uts",
		"--die-with-parent", "--new-session", "--proc", "/proc", "--dev", "/dev",
		// The default /dev/shm belongs to root. POSIX semaphores and shared memory need it.
		"--perms", "1777", "--tmpfs", "/dev/shm", "--bind", sandbox.temp, "/tmp",
		"--ro-bind", "/usr", "/usr",
		// Bubblewrap creates missing parent directories with mode 0700.
		"--perms", "0755", "--dir", "/opt", "--ro-bind-try", "/opt/cursor-sdk", "/opt/cursor-sdk",
		"--ro-bind-try", "/opt/ms-playwright", "/opt/ms-playwright",
		"--symlink", "usr/bin", "/bin", "--symlink", "usr/sbin", "/sbin",
		"--symlink", "usr/lib", "/lib", "--symlink", "usr/lib64", "/lib64",
		"--perms", "0755", "--dir", "/etc",
		"--perms", "0755", "--dir", "/etc/ssl",
		"--ro-bind-try", "/etc/ssl/certs", "/etc/ssl/certs",
		"--ro-bind-try", "/etc/ssl/openssl.cnf", "/etc/ssl/openssl.cnf",
		"--ro-bind", "/etc/passwd", "/etc/passwd", "--ro-bind", "/etc/group", "/etc/group",
		// Ubuntu tools such as awk are symlinks through /etc/alternatives.
		"--ro-bind-try", "/etc/alternatives", "/etc/alternatives",
		// Without /etc/hosts, localhost does not resolve. There is no DNS in the sandbox.
		"--ro-bind-try", "/etc/hosts", "/etc/hosts",
		"--ro-bind-try", "/etc/os-release", "/etc/os-release",
		// Without the font configuration, browser screenshots use the wrong font families.
		"--ro-bind-try", "/etc/fonts", "/etc/fonts",
		"--perms", "0755", "--dir", "/var", "--perms", "0755", "--dir", hostIsolationStagingDir,
		"--bind", sandbox.work, sandbox.work,
		"--chmod", "0755", filepath.Dir(sandbox.work), "--chdir", sandbox.work}
	if sandbox.credentials != "" {
		args = append(args, "--ro-bind", sandbox.credentials, dockerCredentialMount)
		if hasProcessEnv(environment, tokenFileEnvironment) {
			environment = append(environment, tokenFileEnvironment+"="+dockerCredentialMount+"/token")
		}
	}
	if sandbox.result != "" {
		args = append(args, "--bind", sandbox.result, "/superplane-task-result.json")
		environment = append(environment, envSuperplaneResultFile+"=/superplane-task-result.json")
	}
	for _, asset := range assets {
		if err := makeTaskOwned(asset); err != nil {
			return nil, err
		}
		args = append(args, "--ro-bind", asset, asset)
	}
	if network.sockets != "" {
		args = append(args, "--perms", "0755", "--dir", egress.SocketMount)
		for _, socket := range network.services {
			args = append(args, "--ro-bind", filepath.Join(network.sockets, socket), filepath.Join(egress.SocketMount, socket))
		}
	}
	if cmd.Err != nil {
		return nil, cmd.Err
	}
	encoded, err := json.Marshal(environment)
	if err != nil {
		return nil, err
	}
	private, err := os.MkdirTemp("/tmp", "sp-env-")
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(private) }
	path := filepath.Join(private, "env")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		cleanup()
		return nil, err
	}
	if err := os.Chown(path, taskUID, taskUID); err != nil {
		cleanup()
		return nil, err
	}
	args = append(args, "--ro-bind", sandbox.isolation.binary, "/superplane-task-runtime",
		"--ro-bind", path, "/superplane-task-env",
		"--", "/usr/bin/setpriv", "--reuid", "65534", "--regid", "65534", "--clear-groups",
		"--no-new-privs", "--bounding-set=-all", "--", "/superplane-task-runtime", "task-runtime", cmd.Path)
	cmd.Args = append(args, cmd.Args[1:]...)
	attachTaskMemory(cmd, sandbox.memory)
	cmd.Path = "/usr/bin/bwrap"
	cmd.Dir = "/"
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C.UTF-8"}
	return cleanup, nil
}

func hasProcessEnv(environment []string, name string) bool {
	return slices.ContainsFunc(environment, func(value string) bool { return strings.HasPrefix(value, name+"=") })
}

func configureTaskCredentials(directory string) error {
	if err := os.Chown(directory, -1, taskUID); err != nil {
		return err
	}
	return os.Chmod(directory, 0o750) // #nosec G302 -- only the task group can read the mounted token directory.
}

func taskProxyEnvironment(args []string, network taskNetwork) []string {
	for _, variable := range network.environment() {
		args = append(args, "--env", variable)
	}
	return args
}

func hostScriptDir(ctx context.Context, workDir, taskID string) (string, error) {
	if isolatedHost(ctx) != nil {
		return os.MkdirTemp(hostIsolationStagingDir, "sp-script-")
	}
	return filepath.Join(workDir, ".superplane", taskID), nil
}
