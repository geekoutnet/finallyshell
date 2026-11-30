// Package sshx connects to SSH servers: it logs in, checks host keys
// against the app's known_hosts file, and opens the interactive shell the
// terminal shows.
package sshx

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"finallyshell/internal/config"
	"finallyshell/internal/totp"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// Errors that say what went wrong, for the app to put in the user's words.
var (
	ErrHostKeyRejected  = errors.New("host key rejected")
	ErrHostKeyTimeout   = errors.New("timed out waiting for the host key to be confirmed")
	ErrNeedPassphrase   = errors.New("the private key needs a passphrase")
	ErrNoAuth           = errors.New("no authentication method")
	ErrVerificationCode = errors.New("SSH two-factor verification did not complete")
)

// HostKeyChangedError is a host whose key is not the one known_hosts has.
type HostKeyChangedError struct {
	Fingerprint string
	File        string
	// Host is the host as known_hosts names it, and Line the record of
	// the key the server now has: TrustHostKey writes it.
	Host, Line string
}

// TrustHostKey replaces every record of e.Host in e.File with the key the
// server now has, as when the server was reinstalled: the user checked
// the new key.
func TrustHostKey(e *HostKeyChangedError) error {
	if e.Host == "" || e.Line == "" {
		return errors.New("no new host key")
	}
	return UpdateKnownHosts(e.File, func(data []byte) ([]byte, bool) {
		var out []string
		for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
			if strings.TrimSpace(line) == "" || lineNamesHost(line, e.Host) {
				continue
			}
			out = append(out, line)
		}
		out = append(out, e.Line)
		return []byte(strings.Join(out, "\n") + "\n"), true
	})
}

// UpdateKnownHosts changes the known_hosts file at path by edit, which is
// given its content and says whether it changed it, while no connection
// adds a key to it; the file is replaced at once.
func UpdateKnownHosts(path string, edit func(data []byte) ([]byte, bool)) error {
	knownHostsMu.Lock()
	defer knownHostsMu.Unlock()
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	next, changed := edit(data)
	if !changed {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, next, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// lineNamesHost says whether a known_hosts line is a key of host: it names
// host in its list or, hashed, by its hash. Comments and marked lines
// (@revoked, @cert-authority) are not keys of a host.
func lineNamesHost(line, host string) bool {
	fields := strings.Fields(line)
	if len(fields) < 3 || strings.HasPrefix(fields[0], "#") || strings.HasPrefix(fields[0], "@") {
		return false
	}
	for _, name := range strings.Split(fields[0], ",") {
		if name == host || hashedMatches(name, host) {
			return true
		}
	}
	return false
}

// hashedMatches says whether a hashed known_hosts name, |1|salt|hash, is
// host's.
func hashedMatches(hashed, host string) bool {
	parts := strings.Split(hashed, "|")
	if len(parts) != 4 || parts[1] != "1" {
		return false
	}
	salt, err := base64.StdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	mac := hmac.New(sha1.New, salt)
	mac.Write([]byte(host))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)) == parts[3]
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("host key changed (%s); remove the old entry from %s if the server was reinstalled", e.Fingerprint, e.File)
}

// KeyFileError is a private key that could not be read (Parse false) or
// parsed (Parse true).
type KeyFileError struct {
	Parse bool
	Err   error
}

func (e *KeyFileError) Error() string { return "private key: " + e.Err.Error() }
func (e *KeyFileError) Unwrap() error { return e.Err }

// HostKeyQuestion asks the user whether to trust a host key not seen
// before. The connecting goroutine waits for one value on Answer.
type HostKeyQuestion struct {
	Host        string
	KeyType     string
	Fingerprint string
	Answer      chan bool
}

// Options is what Dial needs besides the host.
type Options struct {
	Password             string
	AskVerificationCode  func(prompt string) (string, error)
	Passphrase           string
	VerifyKeyFingerprint string
	keySigned            *bool
	// AskHostKey shows q and returns at once; the answer comes on q.Answer.
	AskHostKey func(q *HostKeyQuestion)
	// KnownHosts is the known_hosts file: <config dir>/known_hosts when
	// empty.
	KnownHosts string

	// ProxyPassword is the password of the host's SOCKS5 or HTTP proxy,
	// for the proxy's user (see proxy.go).
	ProxyPassword string
	// Jump is the jump host of a host whose proxy is one, with what
	// logging in to it takes, its own jump host included.
	Jump *Hop
	// DialNode opens a connection to addr through the Mihomo node with
	// the ID, for a host whose proxy is config.ProxyMihomo: the app's
	// mihomo.Runtime.Dial. Closing the connection releases the node.
	DialNode func(ctx context.Context, nodeID, addr string, timeout time.Duration) (net.Conn, error)

	// Agent is the address of the SSH agent a host that logs in with one
	// (config.AuthAgent) uses: "" for the default, DefaultAgentAddr.
	Agent string

	// KeepAlive is the keepalive Dial starts on the client it returns,
	// and on the client of each jump host on the way, whose own is not
	// used: each runs as long as its client is open (see KeepAlive).
	KeepAlive KeepAliveConfig
}

var knownHostsMu sync.Mutex

func hostKeyCallback(ctx context.Context, opts Options, established <-chan struct{}, fingerprint *string) (ssh.HostKeyCallback, error) {
	path := opts.KnownHosts
	if path == "" {
		path = filepath.Join(config.Dir(), "known_hosts")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDONLY, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	check, err := knownhosts.New(path)
	if err != nil {
		return nil, err
	}
	verify := func(attempt context.Context, hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := check(hostname, remote, key)
		var keyErr *knownhosts.KeyError
		if err == nil || !errors.As(err, &keyErr) {
			return err
		}
		if len(keyErr.Want) > 0 {
			host := knownhosts.Normalize(hostname)
			return &HostKeyChangedError{Fingerprint: ssh.FingerprintSHA256(key), File: path,
				Host: host, Line: knownhosts.Line([]string{host}, key)}
		}
		if opts.AskHostKey == nil {
			return ErrHostKeyRejected
		}
		q := &HostKeyQuestion{Host: hostname, KeyType: key.Type(), Fingerprint: ssh.FingerprintSHA256(key), Answer: make(chan bool, 1)}
		opts.AskHostKey(q)
		select {
		case ok := <-q.Answer:
			if !ok {
				return ErrHostKeyRejected
			}
		case <-time.After(5 * time.Minute):
			return ErrHostKeyTimeout
		case <-attempt.Done():
			return attempt.Err()
		}
		knownHostsMu.Lock()
		defer knownHostsMu.Unlock()
		out, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		defer out.Close()
		_, err = fmt.Fprintln(out, knownhosts.Line([]string{knownhosts.Normalize(hostname)}, key))
		return err
	}
	// SSH verifies the signature on every exchange and calls this callback
	// serially. Keep the accepted key of this connection across rekeys.
	var accepted string
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		attempt := ctx
		select {
		case <-established:
			attempt = context.Background()
		default:
		}
		if err := attempt.Err(); err != nil {
			return err
		}
		presented := ssh.FingerprintSHA256(key)
		if accepted == presented {
			return nil
		}
		if fingerprint != nil && accepted != "" {
			return fmt.Errorf("%w: host key changed during connection", ErrHostKeyRejected)
		}
		if err := verify(attempt, hostname, remote, key); err != nil {
			return err
		}
		accepted = presented
		if fingerprint != nil {
			*fingerprint = accepted
		}
		return nil
	}, nil
}

// authMethods are the ways h logs in. With an agent, the agent's
// connection is open until the caller closes the agentLogin's.
func authMethods(ctx context.Context, h *config.Host, opts Options) ([]ssh.AuthMethod, *agentLogin, error) {
	if h.Auth == config.AuthAgent {
		method, login, err := agentAuth(ctx, opts.Agent)
		if err != nil {
			return nil, nil, err
		}
		methods := []ssh.AuthMethod{method}
		if opts.AskVerificationCode != nil {
			methods = append(methods, ssh.KeyboardInteractive(keyboardInteractive(opts)))
		}
		return methods, login, nil
	}
	var methods []ssh.AuthMethod
	if h.Auth == config.AuthKey {
		data, err := os.ReadFile(ExpandHome(h.KeyPath))
		if err != nil {
			return nil, nil, &KeyFileError{Err: err}
		}
		signer, err := ssh.ParsePrivateKey(data)
		var missing *ssh.PassphraseMissingError
		if errors.As(err, &missing) {
			if opts.Passphrase == "" {
				return nil, nil, ErrNeedPassphrase
			}
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(opts.Passphrase))
		}
		if err != nil {
			return nil, nil, &KeyFileError{Parse: true, Err: err}
		}
		if opts.VerifyKeyFingerprint != "" {
			algorithmSigner, ok := signer.(ssh.AlgorithmSigner)
			if !ok || ssh.FingerprintSHA256(signer.PublicKey()) != opts.VerifyKeyFingerprint {
				return nil, nil, ErrNoAuth
			}
			methods = append(methods, ssh.PublicKeys(verifiedKeySigner{algorithmSigner, opts.keySigned}))
		} else {
			methods = append(methods, ssh.PublicKeys(signer))
		}
	}
	if opts.Password != "" {
		methods = append(methods, ssh.Password(opts.Password))
	}
	if opts.VerifyKeyFingerprint == "" && (opts.Password != "" || opts.AskVerificationCode != nil) {
		methods = append(methods, ssh.KeyboardInteractive(keyboardInteractive(opts)))
	}
	if len(methods) == 0 {
		return nil, nil, ErrNoAuth
	}
	return methods, nil, nil
}

func keyboardInteractive(opts Options) ssh.KeyboardInteractiveChallenge {
	return func(_, _ string, questions []string, echo []bool) ([]string, error) {
		answers := make([]string, len(questions))
		for index, question := range questions {
			switch {
			case totp.VerificationPrompt(question):
				if opts.AskVerificationCode == nil {
					return nil, ErrVerificationCode
				}
				code, err := opts.AskVerificationCode(question)
				if err != nil {
					return nil, err
				}
				answers[index] = code
			case opts.Password != "" && (index >= len(echo) || !echo[index]):
				// Every other hidden question gets the password, as
				// before codes: servers word it as they like (Passcode:,
				// Kennwort:, a blank prompt). A shown one never does.
				answers[index] = opts.Password
			case len(questions) == 1 && strings.TrimSpace(question) == "":
			default:
				return nil, ErrNoAuth
			}
		}
		return answers, nil
	}
}

// PeerIdentity identifies the destination SSH server of a successful login.
type PeerIdentity struct {
	Endpoint    string // Destination host:port, never the proxy or jump host.
	Fingerprint string // SHA256 fingerprint of the accepted SSH host key.
}

// DialWithPeer connects like Dial and returns the authenticated destination
// identity. On failure no client or identity is returned. The context applies
// to establishing the connection, not to the lifetime of the returned client.
func DialWithPeer(ctx context.Context, h *config.Host, opts Options) (*ssh.Client, PeerIdentity, error) {
	var peer PeerIdentity
	client, err := dialSSH(ctx, h, opts, &peer)
	if err != nil {
		return nil, PeerIdentity{}, err
	}
	return client, peer, nil
}

// Dial connects and logs in to h, through its proxy or jump host if it
// has one (see proxy.go), and starts opts.KeepAlive on the connection.
//
// A host that logs in with an SSH agent keeps the agent's connection open
// until it is logged in, and no longer. Its errors are *AgentError: the
// agent missing, without keys, not signing, or every key refused.
func Dial(h *config.Host, opts Options) (*ssh.Client, error) {
	return dialSSH(context.Background(), h, opts, nil)
}

func dialSSH(ctx context.Context, h *config.Host, opts Options, peer *PeerIdentity) (*ssh.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	keySigned := false
	if opts.VerifyKeyFingerprint != "" {
		if h.Auth != config.AuthKey || opts.Password != "" {
			return nil, ErrNoAuth
		}
		opts.keySigned = &keySigned
	}
	auth, agentLogin, err := authMethods(ctx, h, opts)
	if err != nil {
		return nil, err
	}
	if agentLogin != nil {
		defer agentLogin.conn.Close()
		stop := context.AfterFunc(ctx, func() { agentLogin.conn.Close() })
		defer stop()
	}
	established := make(chan struct{})
	var fingerprint *string
	if peer != nil {
		fingerprint = &peer.Fingerprint
	}
	hk, err := hostKeyCallback(ctx, opts, established, fingerprint)
	if err != nil {
		return nil, err
	}
	// Timeout is the TCP connection's: logging in has none, as an agent
	// may wait for the user to approve each signature.
	cfg := &ssh.ClientConfig{User: h.User, Auth: auth, HostKeyCallback: hk, Timeout: 15 * time.Second}
	port := strconv.Itoa(h.PortOr22())
	addr := net.JoinHostPort(h.Addr, port)
	client, err := dialRoute(ctx, h, opts, cfg, addr, established, fingerprint)
	if ctx.Err() != nil {
		if client != nil {
			client.Close()
		}
		return nil, ctx.Err()
	}
	if err == nil && opts.VerifyKeyFingerprint != "" && !keySigned {
		client.Close()
		return nil, ErrNoAuth
	}
	if agentLogin != nil {
		err = agentLogin.refused(err)
	}
	if err != nil {
		return nil, err
	}
	if peer != nil {
		peer.Endpoint = addr
		if ip, err := netip.ParseAddr(h.Addr); err == nil && ip.Is6() {
			peer.Endpoint = net.JoinHostPort(ip.String(), port)
		}
	}
	if opts.KeepAlive.Interval > 0 {
		go KeepAlive(context.Background(), client, opts.KeepAlive)
	}
	return client, nil
}

// Shell is an interactive shell on an SSH connection, which the terminal
// view reads and writes.
type Shell struct {
	sess   *ssh.Session
	stdin  io.WriteCloser
	stdout io.Reader
	stop   func()
}

// PTY is the pseudo-terminal a shell runs in.
type PTY struct {
	// Term is its type, the shell's TERM: config.DefaultTermType when
	// empty.
	Term string
	// Erase is the character the terminal's Backspace sends, which the
	// server's line editing then erases with (VERASE): DEL (0x7f) when 0.
	Erase          byte
	ForwardAgent   bool
	AgentAddress   string
	X11            string
	XDisplay       string
	ForwardWarning func(feature string, err error)
}

// OpenShell starts a login shell in a pseudo-terminal as pty says.
func OpenShell(client *ssh.Client, pty PTY) (*Shell, error) {
	term, erase := pty.Term, pty.Erase
	if term == "" {
		term = config.DefaultTermType
	}
	if erase == 0 {
		erase = 0x7f
	}
	sess, err := client.NewSession()
	if err != nil {
		return nil, err
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		return nil, err
	}
	sess.Stderr = sess.Stdout
	modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.VERASE: uint32(erase), ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
	if err := sess.RequestPty(term, 24, 80, modes); err != nil {
		sess.Close()
		return nil, err
	}
	sess.Setenv("COLORTERM", "truecolor") // most servers refuse it; harmless
	var cleanup []func()
	stop := func() {
		for _, closeForward := range cleanup {
			closeForward()
		}
	}
	setup := func(feature string, done func(), err error) {
		if err == nil {
			cleanup = append(cleanup, done)
		} else if pty.ForwardWarning != nil {
			pty.ForwardWarning(feature, err)
		}
	}
	if pty.ForwardAgent {
		done, err := requestAgentForward(client, sess, pty.AgentAddress)
		setup("agent", done, err)
	}
	if pty.X11 == "trusted" || pty.X11 == "untrusted" {
		done, err := requestX11Forward(client, sess, pty.XDisplay, pty.X11 == "trusted", func(err error) {
			if pty.ForwardWarning != nil {
				pty.ForwardWarning("x11", err)
			}
		})
		setup("x11", done, err)
	}
	if err := sess.Shell(); err != nil {
		stop()
		sess.Close()
		return nil, err
	}
	return &Shell{sess: sess, stdin: stdin, stdout: stdout, stop: stop}, nil
}

func (s *Shell) Read(p []byte) (int, error) {
	n, err := s.stdout.Read(p)
	if err != nil {
		s.stop()
	}
	return n, err
}
func (s *Shell) Write(p []byte) (int, error) { return s.stdin.Write(p) }
func (s *Shell) Close() error {
	s.stop()
	return s.sess.Close()
}

// Resize is called by the terminal view as its size in cells changes.
func (s *Shell) Resize(cols, rows int) error { return s.sess.WindowChange(rows, cols) }

// Classify names the network failure behind a Dial error, for errors
// that are not this package's: "auth", "refused", "timeout", "nohost", or
// "" for any other.
func Classify(err error) string {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"):
		return "auth"
	// Windows says "No connection could be made because the target
	// machine actively refused it" and "...the connected party did not
	// properly respond after a period of time".
	case strings.Contains(msg, "connection refused"), strings.Contains(msg, "actively refused"):
		return "refused"
	case strings.Contains(msg, "i/o timeout"), strings.Contains(msg, "did not properly respond"):
		return "timeout"
	case strings.Contains(msg, "no such host"):
		return "nohost"
	}
	return ""
}

// ExpandHome replaces a leading ~ with the user's home directory.
func ExpandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}
