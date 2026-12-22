package hosts

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// A host record may carry an ssh target ("brendan@foxden.local",
// "foxden:2222"): `host term` then drives the host's tmux in control mode
// over the user's own ssh. Setting it is human-only (`host add --ssh`,
// `host set --ssh|--no-ssh`): a redirected target could capture what the
// human types into the mirror.

var (
	sshUserPattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,63}$`)
	sshHostPattern = regexp.MustCompile(`^[A-Za-z0-9._][A-Za-z0-9._-]{0,252}$`)
	sshIPv6Pattern = regexp.MustCompile(`^[0-9A-Fa-f:.]{2,45}$`)
	sshPortPattern = regexp.MustCompile(`^[0-9]{1,5}$`)
)

// SSHTarget is a parsed ssh target: Dest ("user@host" or "host") goes after
// `--` on the ssh command line, Port (0: ssh's default or ~/.ssh/config)
// becomes `-p` before it.
type SSHTarget struct {
	Dest string
	Port int
}

// ParseSSHTarget checks an ssh target: [user@]host[:port], or [user@] and
// a bare IPv6 address (no port: set one in ~/.ssh/config). User and host
// are letters, digits, dots, underscores and dashes and never start with a
// dash; nothing else is allowed (no spaces, quotes, shell or ssh option
// syntax, no ssh:// URLs), so the target can never be read as an option or
// reach a shell.
func ParseSSHTarget(s string) (SSHTarget, error) {
	bad := func(why string) (SSHTarget, error) {
		return SSHTarget{}, fmt.Errorf("invalid ssh target %q: %s; use user@host, host or host:port", Clean(s), why)
	}
	if s == "" {
		return bad("empty")
	}
	if len(s) > 320 {
		return bad("too long")
	}
	if strings.HasPrefix(s, "-") {
		return bad("it must not start with a dash")
	}
	rest := s
	user := ""
	if u, h, ok := strings.Cut(s, "@"); ok {
		if !sshUserPattern.MatchString(u) {
			return bad("the user may only hold letters, digits, dots, underscores and dashes, and not start with a dash")
		}
		user, rest = u, h
	}
	host, port := rest, 0
	switch strings.Count(rest, ":") {
	case 0:
	case 1:
		h, p, _ := strings.Cut(rest, ":")
		n, err := strconv.Atoi(p)
		if !sshPortPattern.MatchString(p) || err != nil || n < 1 || n > 65535 {
			return bad("the port must be a number from 1 to 65535")
		}
		host, port = h, n
	default:
		if !sshIPv6Pattern.MatchString(rest) {
			return bad("not a hostname or an IPv6 address")
		}
	}
	if strings.Count(rest, ":") < 2 && !sshHostPattern.MatchString(host) {
		return bad("the host may only hold letters, digits, dots, underscores and dashes, and not start with a dash")
	}
	if !strings.ContainsFunc(host, func(r rune) bool { return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)) }) {
		return bad("the host needs at least one letter or digit")
	}
	dest := host
	if user != "" {
		dest = user + "@" + host
	}
	return SSHTarget{Dest: dest, Port: port}, nil
}

// ValidateSSHTarget reports whether s is an acceptable ssh target
// (ParseSSHTarget).
func ValidateSSHTarget(s string) error {
	_, err := ParseSSHTarget(s)
	return err
}

// maxControlPath is the longest ControlPath (directory plus the 40-byte %C
// hash) used: a Unix socket path is limited to 104 bytes on macOS.
const maxControlPath = 100

// sshBaseOptions are the -o options every ssh run uses. Command-line
// options beat ~/.ssh/config, which still supplies keys, ProxyJump and the
// user. The host key is always checked (never no or accept-new), nothing
// is forwarded, and ssh never prompts.
var sshBaseOptions = []string{
	"BatchMode=yes",
	"StrictHostKeyChecking=yes",
	"ForwardAgent=no",
	"ForwardX11=no",
	"ClearAllForwardings=yes",
	"PermitLocalCommand=no",
	"ConnectTimeout=5",
	"ServerAliveInterval=10",
	"ServerAliveCountMax=3",
}

// SSHArgv builds the ssh command line that runs remote (a fixed command
// agentctl built) on target: `ssh -T -o ... [-p port] -- <dest> <remote>`.
// Every option comes before `--` and the validated target after it. A
// non-empty controlDir adds connection sharing with ControlPath
// <controlDir>/%C, left out when that path could exceed the socket path
// limit or controlDir holds a character ssh would expand.
func SSHArgv(target, remote, controlDir string) ([]string, error) {
	t, err := ParseSSHTarget(target)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(remote) == "" {
		return nil, errors.New("ssh: no remote command")
	}
	argv := []string{"ssh", "-T"}
	for _, o := range sshBaseOptions {
		argv = append(argv, "-o", o)
	}
	if cp := controlDir + "/%C"; controlDir != "" && len(controlDir)+len("/")+40 <= maxControlPath && !strings.ContainsAny(controlDir, "%~ \t\n") {
		argv = append(argv, "-o", "ControlMaster=auto", "-o", "ControlPath="+cp, "-o", "ControlPersist=10m")
	}
	if t.Port != 0 {
		argv = append(argv, "-p", strconv.Itoa(t.Port))
	}
	return append(argv, "--", t.Dest, remote), nil
}

// SSHRunner runs argv and returns its output and exit code. err is set only
// when the command could not run to an exit status (not found, killed by
// the context); exitCode is then -1.
type SSHRunner func(ctx context.Context, argv []string) (stdout, stderr []byte, exitCode int, err error)

// maxSSHOutput bounds what a probe keeps of ssh's stdout and stderr.
const maxSSHOutput = 64 << 10

// RunSSH is the production SSHRunner: argv run with no stdin.
func RunSSH(ctx context.Context, argv []string) ([]byte, []byte, int, error) {
	if len(argv) == 0 {
		return nil, nil, -1, errors.New("ssh: empty command")
	}
	var out, errb limitedBuffer
	out.max, errb.max = maxSSHOutput, maxSSHOutput
	c := exec.CommandContext(ctx, argv[0], argv[1:]...)
	c.Stdout, c.Stderr = &out, &errb
	c.WaitDelay = 2 * time.Second
	err := c.Run()
	if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.Exited() {
		return out.Bytes(), errb.Bytes(), ee.ExitCode(), nil
	}
	if err != nil {
		return out.Bytes(), errb.Bytes(), -1, err
	}
	return out.Bytes(), errb.Bytes(), 0, nil
}

// limitedBuffer keeps the first max bytes written to it and drops the rest.
type limitedBuffer struct {
	bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// SSHErrorKind classifies a failed ssh probe.
type SSHErrorKind int

const (
	// SSHUnreachable: the connection failed or timed out (transient).
	SSHUnreachable SSHErrorKind = iota
	// SSHHostKey: the host key is unknown or changed (permanent until the
	// human verifies it).
	SSHHostKey
	// SSHAuth: ssh could not log in without a prompt (permanent).
	SSHAuth
	// SSHNoTmux: tmux is not installed or not on the remote PATH
	// (permanent).
	SSHNoTmux
	// SSHOldTmux: the host's tmux is older than MinTmuxMajor.MinTmuxMinor
	// (permanent).
	SSHOldTmux
	// SSHNoServer: no tmux server runs for that user on the host
	// (transient).
	SSHNoServer
	// SSHOther: any other failure (transient).
	SSHOther
)

// SSHError is a failed ssh probe with a message for the human.
type SSHError struct {
	Kind SSHErrorKind
	Msg  string
}

func (e *SSHError) Error() string { return e.Msg }

// Permanent reports whether retrying cannot help until the human changes
// something (host key, keys, the host's tmux).
func (e *SSHError) Permanent() bool {
	switch e.Kind {
	case SSHHostKey, SSHAuth, SSHNoTmux, SSHOldTmux:
		return true
	}
	return false
}

// Minimum tmux on the host for control-mode viewing (pause-after, the
// %pause/%continue flow control).
const (
	MinTmuxMajor = 3
	MinTmuxMinor = 2
)

// sshProbeCommand is the fixed remote command of a probe: the tmux version,
// then the sessions of the default server.
const sshProbeCommand = `tmux display -p '#{version}' && tmux list-sessions -F '#{session_name}'`

// sshProbeTimeout bounds a whole probe (ssh's own ConnectTimeout is 5s).
const sshProbeTimeout = 15 * time.Second

// SSHProbe is what a successful probe found on the host.
type SSHProbe struct {
	// TmuxVersion is the host's tmux version as tmux prints it ("3.6a").
	TmuxVersion string
	// Sessions are the tmux sessions of the default server ssh reaches.
	Sessions []string
}

// ProbeSSH checks that target answers over ssh without a prompt and runs a
// tmux new enough for control mode, and lists its sessions. A failure is an
// *SSHError whose message says what to do.
func ProbeSSH(ctx context.Context, run SSHRunner, target string) (SSHProbe, error) {
	argv, err := SSHArgv(target, sshProbeCommand, "")
	if err != nil {
		return SSHProbe{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, sshProbeTimeout)
	defer cancel()
	stdout, stderr, code, err := run(ctx, argv)
	dest := Clean(target)
	if err != nil {
		if ctx.Err() != nil {
			return SSHProbe{}, &SSHError{Kind: SSHUnreachable, Msg: fmt.Sprintf("ssh %s: no answer within %s", dest, sshProbeTimeout)}
		}
		return SSHProbe{}, &SSHError{Kind: SSHOther, Msg: fmt.Sprintf("running ssh: %v", err)}
	}
	if code != 0 {
		return SSHProbe{}, classifySSHFailure(dest, code, string(stderr))
	}
	lines := strings.Split(strings.TrimSpace(string(stdout)), "\n")
	version := Clean(strings.TrimSpace(lines[0]))
	if version == "" {
		return SSHProbe{}, &SSHError{Kind: SSHOther, Msg: fmt.Sprintf("ssh %s: tmux printed no version", dest)}
	}
	if major, minor, ok := ParseTmuxVersion(version); ok && (major < MinTmuxMajor || major == MinTmuxMajor && minor < MinTmuxMinor) {
		return SSHProbe{}, &SSHError{Kind: SSHOldTmux, Msg: fmt.Sprintf("tmux %s on %s is too old: viewing over ssh needs tmux %d.%d or newer (upgrade tmux on the host)", version, dest, MinTmuxMajor, MinTmuxMinor)}
	}
	p := SSHProbe{TmuxVersion: version}
	for _, l := range lines[1:] {
		if s := Clean(strings.TrimSpace(l)); s != "" {
			p.Sessions = append(p.Sessions, s)
		}
	}
	return p, nil
}

// SSHExitError classifies a non-zero exit of any ssh run to target (exit
// code and stderr), as ProbeSSH does for its probe.
func SSHExitError(target string, code int, stderr string) *SSHError {
	return classifySSHFailure(Clean(target), code, stderr)
}

// classifySSHFailure turns a non-zero exit of the probe into an SSHError.
// ssh itself exits 255; any other status is the remote command's.
func classifySSHFailure(dest string, code int, stderr string) *SSHError {
	has := func(subs ...string) bool {
		for _, s := range subs {
			if strings.Contains(strings.ToLower(stderr), strings.ToLower(s)) {
				return true
			}
		}
		return false
	}
	detail := lastLine(stderr)
	switch {
	// Host-key and login failures are ssh's own, so only with its exit 255:
	// a remote command's stderr can say "Permission denied" too (a tmux
	// socket the user cannot reach).
	case code == 255 && has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return &SSHError{Kind: SSHHostKey, Msg: fmt.Sprintf("the host key of %s has CHANGED since it was verified: check with whoever runs the host before you trust it, then fix ~/.ssh/known_hosts", dest)}
	case code == 255 && has("Host key verification failed", "host key is known", "No matching host key"):
		return &SSHError{Kind: SSHHostKey, Msg: fmt.Sprintf("the host key of %s is not known here: run 'ssh %s' once in a terminal to verify the host key", dest, dest)}
	case code == 255 && has("Permission denied", "Too many authentication failures", "no more authentication methods"):
		return &SSHError{Kind: SSHAuth, Msg: fmt.Sprintf("ssh could not log in to %s without a prompt: load a key into ssh-agent or set IdentityFile for it in ~/.ssh/config (agentctl runs ssh with BatchMode=yes)", dest)}
	case code == 255:
		return &SSHError{Kind: SSHUnreachable, Msg: fmt.Sprintf("ssh %s: %s", dest, orDetail(detail, "connection failed"))}
	case code == 127 || has("tmux: command not found", "tmux: not found"):
		return &SSHError{Kind: SSHNoTmux, Msg: fmt.Sprintf("tmux is not on the PATH of a non-interactive shell on %s: install it, or put its directory on PATH in a file your shell reads for ssh commands", dest)}
	case has("no server running", "error connecting to"):
		return &SSHError{Kind: SSHNoServer, Msg: fmt.Sprintf("ssh reaches %s, but no tmux server runs there for that user (is agentctl running there as the same user?)", dest)}
	default:
		return &SSHError{Kind: SSHOther, Msg: fmt.Sprintf("ssh %s: exit status %d: %s", dest, code, orDetail(detail, "no error output"))}
	}
}

// lastLine is the last non-empty line of s, cleaned and cut to 200 bytes.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := Clean(strings.TrimSpace(lines[len(lines)-1]))
	if len(l) > 200 {
		l = l[:200] + "…"
	}
	return l
}

func orDetail(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

var tmuxVersionPattern = regexp.MustCompile(`([0-9]+)\.([0-9]+)`)

// ParseTmuxVersion reads major.minor from a tmux version string ("3.6a",
// "next-3.7", "3.2-rc2"). ok is false when there is none ("master").
func ParseTmuxVersion(v string) (major, minor int, ok bool) {
	m := tmuxVersionPattern.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(m[1])
	minor, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil {
		return 0, 0, false
	}
	return major, minor, true
}
