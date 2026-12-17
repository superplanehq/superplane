package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	gossh "golang.org/x/crypto/ssh"
)

// A canonical SHA256 fingerprint for tests that do not reach the handshake.
const fixtureFingerprint = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestSSHCommandPolicyFailureDoesNotRetry(t *testing.T) {
	policy, err := registry.NewHTTPContext(registry.HTTPOptions{PrivateIPRanges: []string{"192.0.2.0/24"}})
	require.NoError(t, err)
	for _, entry := range []string{"initial", "connectionRetry", "executionRetry", "unavailable"} {
		t.Run(entry, func(t *testing.T) {
			action := &SSHCommand{}
			metadata := &testMetadataContext{}
			state := &connectionTestState{}
			requests := &connectionTestRequests{}
			secrets := connectionTestSecrets{}
			var dial core.TCPDialer = policy.DialTCP
			if entry == "unavailable" {
				dial = nil
			}
			ctx := core.ExecutionContext{
				Configuration: map[string]any{
					"host": "192.0.2.1", "port": 22, "username": "test", "commands": "echo ok", "timeout": 5,
					"hostKeyFingerprint": fixtureFingerprint,
					"authentication":     authConfig(AuthMethodPassword, nil, map[string]any{"secret": "test", "key": "password"}),
					"connectionRetry":    map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
				},
				Metadata: metadata, ExecutionState: state, Requests: requests, Secrets: secrets, DialTCP: dial,
			}
			if entry == "connectionRetry" {
				ctx.DialTCP = func(context.Context, string) (net.Conn, error) {
					return nil, errors.New("temporary transport error")
				}
				require.NoError(t, action.Execute(ctx))
				require.Equal(t, []string{"connectionRetry"}, requests.hooks)
				require.Equal(t, 2*time.Second, requests.delay)
				require.Empty(t, state.failure)
				requests.hooks = nil
			}
			if entry == "executionRetry" {
				metadata.value = map[string]any{
					"host": "192.0.2.1", "port": 22, "user": "test", "commands": "echo ok", "timeout": 5,
					"hostKeyFingerprint": fixtureFingerprint,
					"authentication":     authConfig(AuthMethodPassword, nil, map[string]any{"secret": "test", "key": "password"}),
					"connectionRetry":    map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
					"executionAttempt":   1,
				}
			}
			switch entry {
			case "connectionRetry", "executionRetry":
				require.NoError(t, action.HandleHook(core.ActionHookContext{
					Name: entry, Metadata: metadata, ExecutionState: state, Requests: requests, Secrets: secrets, DialTCP: dial,
				}))
			default:
				require.NoError(t, action.Execute(ctx))
			}
			require.Contains(t, state.failure, "installation network policy")
			require.Empty(t, requests.hooks)
		})
	}
}

type connectionTestSecrets struct {
	core.SecretsContext
	privateKey []byte
}

func (s connectionTestSecrets) GetKey(_ string, key string) ([]byte, error) {
	if key == "private_key" {
		return s.privateKey, nil
	}
	return []byte("fixture password"), nil
}

type connectionTestRequests struct {
	hooks []string
	delay time.Duration
}

func (r *connectionTestRequests) ScheduleActionCall(name string, _ map[string]any, delay time.Duration) error {
	r.hooks = append(r.hooks, name)
	r.delay = delay
	return nil
}

type connectionTestState struct {
	fakeExecutionState
	failure  string
	channel  string
	payloads []any
}

func (s *connectionTestState) Fail(_ string, message string) error {
	s.finished = true
	s.failure = message
	return nil
}

func (s *connectionTestState) Emit(channel, _ string, payloads []any) error {
	s.channel = channel
	s.payloads = payloads
	return nil
}

func sshConnectionTestConfig() map[string]any {
	return map[string]any{
		"host": "2001:db8::1", "port": 22, "username": "test", "commands": "echo fixture", "timeout": 3,
		"authentication":  authConfig(AuthMethodPassword, nil, map[string]any{"secret": "test", "key": "password"}),
		"connectionRetry": map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
		"executionRetry":  map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
	}
}

func TestSSHCommandRejectsInvalidFingerprintBeforeConnecting(t *testing.T) {
	for _, entry := range []string{"initial", "connectionRetry", "executionRetry", "malformed"} {
		t.Run(entry, func(t *testing.T) {
			action := &SSHCommand{}
			config := sshConnectionTestConfig()
			metadata := &testMetadataContext{value: sshConnectionTestConfig()}
			state := &connectionTestState{}
			requests := &connectionTestRequests{}
			dial := func(context.Context, string) (net.Conn, error) {
				t.Fatal("invalid fingerprint must prevent dialing")
				return nil, nil
			}
			switch entry {
			case "connectionRetry", "executionRetry":
				config["hostKeyFingerprint"] = fixtureFingerprint
				// No Secrets context: the failure must precede credential lookup.
				require.NoError(t, action.HandleHook(core.ActionHookContext{
					Name: entry, Configuration: config, Metadata: metadata, ExecutionState: state, Requests: requests, DialTCP: dial,
				}))
			default:
				if entry == "malformed" {
					config["hostKeyFingerprint"] = fixtureFingerprint + "="
				}
				require.NoError(t, action.Execute(core.ExecutionContext{
					Configuration: config, Metadata: metadata, ExecutionState: state, Requests: requests, DialTCP: dial,
				}))
			}
			require.Contains(t, state.failure, "server administrator")
			require.Empty(t, requests.hooks)
		})
	}
}

func TestSSHCommandVerifiesServerBeforeAuthentication(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := gossh.NewSignerFromKey(key)
	require.NoError(t, err)
	privateKey, err := gossh.MarshalPrivateKey(key, "fixture")
	require.NoError(t, err)
	_, hostKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hostSigner, err := gossh.NewSignerFromKey(hostKey)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, method    string
		mismatch, retry bool
	}{
		{name: "password match", method: AuthMethodPassword},
		{name: "private key match", method: AuthMethodSSHKey},
		{name: "password mismatch", method: AuthMethodPassword, mismatch: true},
		{name: "retry keeps the original fingerprint", method: AuthMethodSSHKey, mismatch: true, retry: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := &gossh.ServerConfig{}
			config.AddHostKey(hostSigner)
			rejected := errors.New("invalid test credential")
			nodeConfig := sshConnectionTestConfig()
			authenticated := false
			switch tc.method {
			case AuthMethodPassword:
				config.PasswordCallback = func(conn gossh.ConnMetadata, password []byte) (*gossh.Permissions, error) {
					authenticated = true
					if conn.User() == "test" && string(password) == "fixture password" {
						return nil, nil
					}
					return nil, rejected
				}
			case AuthMethodSSHKey:
				config.PublicKeyCallback = func(conn gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
					authenticated = true
					if conn.User() == "test" && string(key.Marshal()) == string(signer.PublicKey().Marshal()) {
						return nil, nil
					}
					return nil, rejected
				}
				nodeConfig["authentication"] = authConfig(AuthMethodSSHKey, map[string]any{"secret": "test", "key": "private_key"}, nil)
			}
			fingerprint := gossh.FingerprintSHA256(hostSigner.PublicKey())
			nodeConfig["hostKeyFingerprint"] = fingerprint
			if tc.mismatch {
				nodeConfig["hostKeyFingerprint"] = gossh.FingerprintSHA256(signer.PublicKey())
			}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			serverDone := make(chan error, 1)
			go func() { serverDone <- serveFixtureCommand(listener, config) }()
			dial := func(ctx context.Context, address string) (net.Conn, error) {
				require.Equal(t, "[2001:db8::1]:22", address)
				return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
			}
			action := &SSHCommand{}
			metadata := &testMetadataContext{}
			state := &connectionTestState{}
			requests := &connectionTestRequests{}
			secrets := connectionTestSecrets{privateKey: pem.EncodeToMemory(privateKey)}
			ctx := core.ExecutionContext{
				Configuration: nodeConfig, Metadata: metadata, ExecutionState: state, Requests: requests, Secrets: secrets, DialTCP: dial,
			}
			if tc.retry {
				ctx.DialTCP = func(context.Context, string) (net.Conn, error) {
					return nil, errors.New("temporary transport error")
				}
				require.NoError(t, action.Execute(ctx))
				require.Equal(t, []string{"connectionRetry"}, requests.hooks)
				requests.hooks = nil
				nodeConfig["hostKeyFingerprint"] = fingerprint
				require.NoError(t, action.HandleHook(core.ActionHookContext{
					Name: "connectionRetry", Configuration: nodeConfig, Metadata: metadata, ExecutionState: state, Requests: requests, Secrets: secrets, DialTCP: dial,
				}))
			} else {
				require.NoError(t, action.Execute(ctx))
			}
			require.Empty(t, requests.hooks)
			if tc.mismatch {
				require.Error(t, <-serverDone)
				require.False(t, authenticated)
				require.Empty(t, state.channel)
				require.Contains(t, state.failure, "does not match")
				require.Contains(t, state.failure, "unverified host key: ssh-ed25519 "+fingerprint)
				require.Contains(t, state.failure, "server administrator")
				return
			}
			require.NoError(t, <-serverDone)
			require.Empty(t, state.failure)
			require.Equal(t, channelSuccess, state.channel)
			require.Equal(t, []any{&CommandResult{Stdout: "fixture\n"}}, state.payloads)
		})
	}
}

func TestSSHCommandSetupRequiresCanonicalFingerprint(t *testing.T) {
	for name, fingerprint := range map[string]string{
		"missing": "", "incorrect prefix": strings.Replace(fixtureFingerprint, "SHA256:", "MD5:", 1),
		"short digest": fixtureFingerprint[:len(fixtureFingerprint)-1], "padding": fixtureFingerprint + "=",
		"nonzero trailing bits": fixtureFingerprint[:len(fixtureFingerprint)-1] + "B", "embedded newline": fixtureFingerprint + "\n",
		"expression": "{{ $.fingerprint }}",
	} {
		t.Run(name, func(t *testing.T) {
			config := sshConnectionTestConfig()
			if fingerprint != "" {
				config["hostKeyFingerprint"] = fingerprint
			}
			require.ErrorContains(t, (&SSHCommand{}).Setup(core.SetupContext{Configuration: config}), "server administrator")
		})
	}
}

func serveFixtureCommand(listener net.Listener, config *gossh.ServerConfig) error {
	tcpConn, err := listener.Accept()
	if err != nil {
		return err
	}
	defer tcpConn.Close()
	if err := tcpConn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	conn, channels, requests, err := gossh.NewServerConn(tcpConn, config)
	if err != nil {
		return err
	}
	defer conn.Close()
	go gossh.DiscardRequests(requests)
	newChannel, ok := <-channels
	if !ok || newChannel.ChannelType() != "session" {
		return errors.New("expected SSH session")
	}
	channel, commands, err := newChannel.Accept()
	if err != nil {
		return err
	}
	defer channel.Close()
	request, ok := <-commands
	var command struct{ Command string }
	if !ok || request.Type != "exec" || gossh.Unmarshal(request.Payload, &command) != nil || command.Command != "echo fixture" {
		return errors.New("unexpected SSH command")
	}
	if err := request.Reply(true, nil); err != nil {
		return err
	}
	if _, err := io.WriteString(channel, "fixture\n"); err != nil {
		return err
	}
	_, err = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{0}))
	return err
}
