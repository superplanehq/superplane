package ssh

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/superplanehq/superplane/pkg/core"
	"golang.org/x/crypto/ssh"
)

const AuthMethodSSHKey = "ssh_key"
const AuthMethodPassword = "password"

var errSSHConnection = errors.New("SSH connection failed")

type hostKeyMismatchError struct {
	keyType     string
	fingerprint string
}

func (e *hostKeyMismatchError) Error() string {
	return fmt.Sprintf("SSH host key fingerprint does not match (unverified host key: %s %s)", e.keyType, e.fingerprint)
}

func validateHostKeyFingerprint(fingerprint string) error {
	const prefix = "SHA256:"
	encoding := base64.RawStdEncoding
	digest, hasPrefix := strings.CutPrefix(fingerprint, prefix)
	if hasPrefix && len(digest) == encoding.EncodedLen(sha256.Size) {
		decoded, err := encoding.Strict().DecodeString(digest)
		if err == nil && len(decoded) == sha256.Size {
			return nil
		}
	}
	return errors.New("SSH host key fingerprint is missing or invalid. Get the OpenSSH SHA256: fingerprint from the server administrator, save it on the node, and start a new run")
}

// Client connects to an SSH server and runs commands.
// Supports either SSH key or password authentication.
type Client struct {
	Host     string
	Port     int
	Username string

	// For key auth
	PrivateKey []byte
	Passphrase []byte

	// For password auth
	Password []byte

	authMethod         string
	hostKeyFingerprint string
	dialTCP            core.TCPDialer
	conn               *ssh.Client
}

type CommandResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exitCode"`
}

func NewClientKey(host string, port int, username, hostKeyFingerprint string, privateKey, passphrase []byte) *Client {
	return &Client{
		Host:               host,
		Port:               port,
		Username:           username,
		PrivateKey:         privateKey,
		Passphrase:         passphrase,
		authMethod:         AuthMethodSSHKey,
		hostKeyFingerprint: hostKeyFingerprint,
	}
}

func NewClientPassword(host string, port int, username, hostKeyFingerprint string, password []byte) *Client {
	return &Client{
		Host:               host,
		Port:               port,
		Username:           username,
		Password:           password,
		authMethod:         AuthMethodPassword,
		hostKeyFingerprint: hostKeyFingerprint,
	}
}

func (c *Client) Connect() (*ssh.Client, error) {
	if c.dialTCP == nil {
		return nil, fmt.Errorf("%w: installation network policy is unavailable", core.ErrDestinationPolicy)
	}

	if c.conn != nil {
		_, _, err := c.conn.SendRequest("keepalive@superplane", false, nil)
		if err == nil {
			return c.conn, nil
		}
		_ = c.conn.Close()
		c.conn = nil
	}

	var auth []ssh.AuthMethod
	switch c.authMethod {
	case AuthMethodSSHKey:
		signer, err := c.getSigner()
		if err != nil {
			return nil, fmt.Errorf("failed to parse private key: %w", err)
		}
		auth = []ssh.AuthMethod{ssh.PublicKeys(signer)}
	case AuthMethodPassword:
		auth = []ssh.AuthMethod{ssh.Password(string(c.Password))}
	default:
		return nil, fmt.Errorf("unsupported auth method: %s", c.authMethod)
	}

	config := &ssh.ClientConfig{
		User:            c.Username,
		Auth:            auth,
		HostKeyCallback: c.verifyHostKey,
	}

	host := c.Host
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	address := net.JoinHostPort(host, strconv.Itoa(c.Port))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	tcpConn, err := c.dialTCP(ctx, address)
	cancel()
	if err != nil {
		if errors.Is(err, core.ErrDestinationPolicy) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", errSSHConnection, err)
	}

	conn, channels, requests, err := ssh.NewClientConn(tcpConn, address, config)
	if err != nil {
		_ = tcpConn.Close()
		return nil, fmt.Errorf("%w: %w", errSSHConnection, err)
	}

	c.conn = ssh.NewClient(conn, channels, requests)
	return c.conn, nil
}

func (c *Client) verifyHostKey(_ string, _ net.Addr, key ssh.PublicKey) error {
	fingerprint := ssh.FingerprintSHA256(key)
	if fingerprint != c.hostKeyFingerprint {
		return &hostKeyMismatchError{keyType: key.Type(), fingerprint: fingerprint}
	}
	return nil
}

func (c *Client) getSigner() (ssh.Signer, error) {
	keyBytes := normalizePrivateKey(c.PrivateKey)

	if len(keyBytes) == 0 {
		return nil, fmt.Errorf("private key is empty after normalization")
	}

	if signer, err := parseSigner(keyBytes, c.Passphrase); err == nil {
		return signer, nil
	}

	if looksLikeBase64(string(keyBytes)) && !looksLikePrivateKeyBlock(string(keyBytes)) {
		if decoded, decErr := decodeBase64(string(keyBytes)); decErr == nil {
			decoded = normalizePrivateKey(decoded)
			signer2, parseErr := parseSigner(decoded, c.Passphrase)
			if parseErr == nil {
				return signer2, nil
			}
			return nil, parseErr
		}
	}

	keyPreview := string(keyBytes)
	if len(keyPreview) > 50 {
		keyPreview = keyPreview[:50] + "..."
	}
	return nil, fmt.Errorf(
		"invalid private key format (expected PEM/OpenSSH block). Key length: %d, starts with: %q",
		len(keyBytes), keyPreview,
	)
}

func parseSigner(keyBytes []byte, passphrase []byte) (ssh.Signer, error) {
	if len(passphrase) > 0 {
		return ssh.ParsePrivateKeyWithPassphrase(keyBytes, passphrase)
	}
	return ssh.ParsePrivateKey(keyBytes)
}

func (c *Client) ExecuteCommand(command string, timeout time.Duration) (*CommandResult, error) {
	return c.ExecuteScript(command, nil, timeout)
}

// ExecuteScript runs `command` in a new session with optional stdin. When
// stdin is non-nil it is streamed to the remote process — useful for
// `bash -s` style invocations where a multi-line script is piped in instead
// of being embedded in the command line. This avoids argv-size limits and the
// quoting fragility of wrapping a whole script in `bash -lc '...'`.
func (c *Client) ExecuteScript(command string, stdin io.Reader, timeout time.Duration) (*CommandResult, error) {
	conn, err := c.Connect()
	if err != nil {
		return nil, err
	}

	session, err := conn.NewSession()
	if err != nil {
		return nil, fmt.Errorf("failed to create session: %w", err)
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	if stdin != nil {
		session.Stdin = stdin
	}

	if timeout > 0 {
		go func() {
			time.Sleep(timeout)
			_ = session.Close()
		}()
	}

	err = session.Run(command)
	exitCode := 0
	if err != nil {
		if exitError, ok := err.(*ssh.ExitError); ok {
			exitCode = exitError.ExitStatus()
		} else {
			return &CommandResult{
				Stdout:   stdout.String(),
				Stderr:   stderr.String() + err.Error(),
				ExitCode: -1,
			}, nil
		}
	}

	return &CommandResult{
		Stdout:   stdout.String(),
		Stderr:   stderr.String(),
		ExitCode: exitCode,
	}, nil
}

func (c *Client) Close() error {
	if c.conn != nil {
		err := c.conn.Close()
		c.conn = nil
		return err
	}
	return nil
}

func normalizePrivateKey(raw []byte) []byte {
	s := strings.TrimSpace(string(raw))
	s = strings.Trim(s, `"`)
	s = strings.Trim(s, `'`)
	s = strings.ReplaceAll(s, "\r\n", "\n")

	if strings.Contains(s, `\n`) {
		s = strings.ReplaceAll(s, `\n`, "\n")
	}

	if strings.Contains(s, "\n") {
		lines := strings.Split(s, "\n")
		for i := range lines {
			lines[i] = strings.TrimRight(lines[i], " \t")
		}
		s = strings.Join(lines, "\n")
	}

	if !strings.Contains(s, "\n") && looksLikePrivateKeyBlock(s) {
		keyTypes := []string{
			"OPENSSH PRIVATE KEY",
			"RSA PRIVATE KEY",
			"EC PRIVATE KEY",
			"DSA PRIVATE KEY",
			"PRIVATE KEY",
		}
		for _, keyType := range keyTypes {
			beginMarker := "-----BEGIN " + keyType + "-----"
			endMarker := "-----END " + keyType + "-----"
			if strings.Contains(s, beginMarker) && strings.Contains(s, endMarker) {
				s = strings.Replace(s, beginMarker+" ", beginMarker+"\n", 1)
				s = strings.Replace(s, " "+endMarker, "\n"+endMarker, 1)
				lines := strings.Split(s, "\n")
				for i := range lines {
					if !strings.HasPrefix(lines[i], "-----") {
						lines[i] = strings.ReplaceAll(lines[i], " ", "")
					}
				}
				s = strings.Join(lines, "\n")
				break
			}
		}
	}

	s = strings.TrimSpace(s)
	return []byte(s)
}

func looksLikePrivateKeyBlock(s string) bool {
	return strings.Contains(s, "-----BEGIN ") && strings.Contains(s, " PRIVATE KEY-----")
}

func looksLikeBase64(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	if strings.Contains(s, "BEGIN") || strings.Contains(s, "END") {
		return false
	}
	for _, r := range s {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') ||
			r == '+' || r == '/' || r == '=' || r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			continue
		}
		return false
	}
	return true
}

func decodeBase64(s string) ([]byte, error) {
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "\t", "")
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}
