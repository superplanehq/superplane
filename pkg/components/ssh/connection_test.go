package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/registry"
	gossh "golang.org/x/crypto/ssh"
)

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
					"authentication":  authConfig(AuthMethodPassword, nil, map[string]any{"secret": "test", "key": "password"}),
					"connectionRetry": map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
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
					"authentication":   authConfig(AuthMethodPassword, nil, map[string]any{"secret": "test", "key": "password"}),
					"connectionRetry":  map[string]any{"enabled": true, "retries": 3, "intervalSeconds": 2},
					"executionAttempt": 1,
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

type connectionTestSecrets struct{ core.SecretsContext }

func (connectionTestSecrets) GetKey(string, string) ([]byte, error) {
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
	failure string
}

func (s *connectionTestState) Fail(_ string, message string) error {
	s.finished = true
	s.failure = message
	return nil
}

func TestSSHClientExecutesCommandOverCheckedConnection(t *testing.T) {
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

	for _, method := range []string{AuthMethodPassword, AuthMethodSSHKey} {
		t.Run(method, func(t *testing.T) {
			config := &gossh.ServerConfig{}
			config.AddHostKey(hostSigner)
			rejected := errors.New("invalid test credential")
			var client *Client
			switch method {
			case AuthMethodPassword:
				config.PasswordCallback = func(conn gossh.ConnMetadata, password []byte) (*gossh.Permissions, error) {
					if conn.User() == "test" && string(password) == "fixture password" {
						return nil, nil
					}
					return nil, rejected
				}
				client = NewClientPassword("2001:db8::1", 22, "test", []byte("fixture password"))
			case AuthMethodSSHKey:
				config.PublicKeyCallback = func(conn gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
					if conn.User() == "test" && string(key.Marshal()) == string(signer.PublicKey().Marshal()) {
						return nil, nil
					}
					return nil, rejected
				}
				client = NewClientKey("2001:db8::1", 22, "test", pem.EncodeToMemory(privateKey), nil)
			}
			listener, err := net.Listen("tcp4", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			serverDone := make(chan error, 1)
			go func() { serverDone <- serveFixtureCommand(listener, config) }()
			client.dialTCP = func(ctx context.Context, address string) (net.Conn, error) {
				require.Equal(t, "[2001:db8::1]:22", address)
				return (&net.Dialer{}).DialContext(ctx, "tcp", listener.Addr().String())
			}
			defer client.Close()
			result, err := client.ExecuteCommand("echo fixture", 3*time.Second)
			require.NoError(t, err)
			require.Equal(t, &CommandResult{Stdout: "fixture\n"}, result)
			require.NoError(t, <-serverDone)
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
