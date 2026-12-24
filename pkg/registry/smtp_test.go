package registry_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/netip"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/superplanehq/superplane/pkg/core"
	"github.com/superplanehq/superplane/pkg/integrations/smtp"
	"github.com/superplanehq/superplane/pkg/registry"
	"github.com/superplanehq/superplane/test/support/contexts"
)

func TestSMTPRequiresDestinationPolicy(t *testing.T) {
	integration := smtpIntegration("smtp.test")
	err := (&smtp.SMTP{}).Sync(core.SyncContext{
		Configuration: smtpSyncConfiguration(integration), Integration: integration,
	})
	require.ErrorIs(t, err, core.ErrDestinationPolicy)
	require.NotEqual(t, "ready", integration.State)

	execution := &contexts.ExecutionStateContext{}
	err = (&smtp.SendEmail{}).Execute(core.ExecutionContext{
		Configuration: smtpMessage(), Integration: integration, ExecutionState: execution,
	})
	require.ErrorIs(t, err, core.ErrDestinationPolicy)
	require.Empty(t, execution.Payloads)
}

func TestSMTPRejectsBlockedDestinations(t *testing.T) {
	network, err := registry.NewHTTPContext(registry.HTTPOptions{PrivateIPRanges: []string{"10.0.0.0/8"}})
	require.NoError(t, err)
	integration := smtpIntegration("smtp.test")
	ctx, denied := core.TrackNetworkDenials(t.Context())
	lookups, socketAttempts := 0, 0
	dial := network.TCPDialerForTest(
		func(ctx context.Context, _, host string) ([]netip.Addr, error) {
			lookups++
			require.Equal(t, "smtp.test", host)
			_, bounded := ctx.Deadline()
			require.True(t, bounded)
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		},
		func(context.Context, netip.AddrPort) (net.Conn, error) {
			socketAttempts++
			return nil, fmt.Errorf("unexpected socket attempt")
		},
	)
	err = (&smtp.SMTP{}).Sync(core.SyncContext{
		Context: ctx, Configuration: smtpSyncConfiguration(integration), Integration: integration, DialTCP: dial,
	})
	require.ErrorIs(t, err, core.ErrDestinationPolicy)
	require.True(t, denied.Load(), "setup must track denials on the request context")
	require.NotEqual(t, "ready", integration.State)
	require.Zero(t, socketAttempts)

	integration.Ready()
	execution := &contexts.ExecutionStateContext{}
	err = (&smtp.SendEmail{}).Execute(core.ExecutionContext{
		Configuration: smtpMessage(), Integration: integration, ExecutionState: execution, DialTCP: dial,
	})
	require.ErrorIs(t, err, core.ErrDestinationPolicy)
	require.Empty(t, execution.Payloads)
	require.Equal(t, 2, lookups)
	require.Zero(t, socketAttempts)
}

func TestSMTPWithSTARTTLS(t *testing.T) {
	const certificateName = "smtp.test"
	const fixtureEnv = "TEST_SMTP_CERT_DIR"
	dir := os.Getenv(fixtureEnv)
	if dir == "" {
		// Go caches system roots. Use a fresh process with an isolated trust store.
		dir = t.TempDir()
		writeSMTPCertificate(t, dir, certificateName)
		certPath := filepath.Join(dir, "cert.pem")
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestSMTPWithSTARTTLS$", "-test.v")
		cmd.Env = append(os.Environ(), fixtureEnv+"="+dir, "SSL_CERT_FILE="+certPath, "SSL_CERT_DIR="+dir)
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem"))
	require.NoError(t, err)
	network, err := registry.NewHTTPContext(registry.HTTPOptions{})
	require.NoError(t, err)
	address := netip.MustParseAddrPort("192.0.2.5:587")

	for _, host := range []string{certificateName, "other.test"} {
		t.Run(host, func(t *testing.T) {
			integration := smtpIntegration(host)
			var received []string
			var sessions []<-chan error
			dial := network.TCPDialerForTest(
				func(_ context.Context, _, name string) ([]netip.Addr, error) {
					require.Equal(t, host, name)
					return []netip.Addr{address.Addr()}, nil
				},
				func(_ context.Context, got netip.AddrPort) (net.Conn, error) {
					require.Equal(t, address, got)
					client, server := net.Pipe()
					t.Cleanup(func() { client.Close() })
					require.NoError(t, server.SetDeadline(time.Now().Add(5*time.Second)))
					done := make(chan error, 1)
					sessions = append(sessions, done)
					go func() {
						defer server.Close()
						done <- serveSMTP(server, cert, &received)
					}()
					return client, nil
				},
			)
			verifyErr := (&smtp.SMTP{}).Sync(core.SyncContext{
				Context: t.Context(), Configuration: smtpSyncConfiguration(integration), Integration: integration, DialTCP: dial,
			})
			// Wait for the setup session before the delivery session can record a message.
			require.Len(t, sessions, 1)
			verifyServerErr := <-sessions[0]

			execution := &contexts.ExecutionStateContext{}
			sendErr := (&smtp.SendEmail{}).Execute(core.ExecutionContext{
				Configuration: smtpMessage(), Integration: integration, ExecutionState: execution, DialTCP: dial,
			})
			require.Len(t, sessions, 2)
			sendServerErr := <-sessions[1]

			if host != certificateName {
				var nameErr x509.HostnameError
				require.ErrorAs(t, verifyErr, &nameErr)
				require.ErrorAs(t, sendErr, &nameErr)
				require.NotEqual(t, "ready", integration.State)
				require.Empty(t, received)
				require.Empty(t, execution.Payloads)
				return
			}

			require.NoError(t, verifyErr)
			require.NoError(t, verifyServerErr)
			require.Equal(t, "ready", integration.State)
			require.NoError(t, sendErr)
			require.NoError(t, sendServerErr)
			require.Len(t, received, 1)
			require.Contains(t, received[0], "From: Test Sender <sender@example.com>")
			require.Contains(t, received[0], "To: recipient@example.com")
			require.Contains(t, received[0], "Subject: Test Subject")
			require.Contains(t, received[0], "Hello from the SMTP test.")
			require.Equal(t, core.DefaultOutputChannel.Name, execution.Channel)
			require.Equal(t, "smtp.email.sent", execution.Type)
			require.Len(t, execution.Payloads, 1)
			payload, ok := execution.Payloads[0].(map[string]any)
			require.True(t, ok, "expected an emitted event")
			result, ok := payload["data"].(*smtp.SendResult)
			require.True(t, ok, "expected a send result")
			require.True(t, result.Success)
		})
	}
}

func smtpIntegration(host string) *contexts.IntegrationContext {
	return &contexts.IntegrationContext{Configuration: map[string]any{
		"host": host, "port": "587", "fromEmail": "sender@example.com", "fromName": "Test Sender",
		"useTLS": "true", "username": "test-user", "password": "test-password",
	}}
}

func smtpSyncConfiguration(integration *contexts.IntegrationContext) map[string]any {
	config := maps.Clone(integration.Configuration)
	config["useTLS"] = true
	return config
}

func writeSMTPCertificate(t *testing.T, dir, host string) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, publicKey, privateKey)
	require.NoError(t, err)
	key, err := x509.MarshalPKCS8PrivateKey(privateKey)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cert.pem"), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600))
}

func serveSMTP(conn net.Conn, cert tls.Certificate, received *[]string) error {
	text := textproto.NewConn(conn)
	if err := text.PrintfLine("220 smtp.test ready"); err != nil {
		return err
	}
	for _, step := range []struct{ command, reply string }{
		{"EHLO ", "250-smtp.test\r\n250 STARTTLS"},
		{"STARTTLS", "220 start TLS"},
	} {
		if err := smtpExchange(text, step.command, step.reply); err != nil {
			return err
		}
	}
	secure := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12})
	if err := secure.Handshake(); err != nil {
		return err
	}
	text = textproto.NewConn(secure)
	if err := smtpExchange(text, "EHLO ", "250-smtp.test\r\n250 AUTH PLAIN"); err != nil {
		return err
	}
	if err := smtpExchange(text, "AUTH PLAIN ", "235 authenticated"); err != nil {
		return err
	}
	for {
		line, err := text.ReadLine()
		if err != nil {
			return err
		}
		switch line {
		case "QUIT":
			if err := text.PrintfLine("221 bye"); err != nil {
				return err
			}
			// Let the client send its TLS close notification before the pipe closes.
			_, err := io.Copy(io.Discard, secure)
			return err
		case "MAIL FROM:<sender@example.com>", "RCPT TO:<recipient@example.com>":
			if err := text.PrintfLine("250 OK"); err != nil {
				return err
			}
		case "DATA":
			if err := text.PrintfLine("354 send message"); err != nil {
				return err
			}
			message, err := text.ReadDotBytes()
			if err != nil {
				return err
			}
			*received = append(*received, string(message))
			if err := text.PrintfLine("250 accepted"); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected SMTP command: %q", line)
		}
	}
}

func smtpExchange(text *textproto.Conn, command, reply string) error {
	line, err := text.ReadLine()
	if err != nil {
		return err
	}
	if !strings.HasPrefix(line, command) {
		return fmt.Errorf("expected SMTP command %q, got %q", command, line)
	}
	return text.PrintfLine("%s", reply)
}

func smtpMessage() map[string]any {
	return map[string]any{"to": "recipient@example.com", "subject": "Test Subject", "body": "Hello from the SMTP test."}
}
