package hosts

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseSSHTarget(t *testing.T) {
	tests := []struct {
		in      string
		want    SSHTarget
		wantErr string
	}{
		{in: "foxden", want: SSHTarget{Dest: "foxden"}},
		{in: "brendan@foxden.local", want: SSHTarget{Dest: "brendan@foxden.local"}},
		{in: "foxden.local:2222", want: SSHTarget{Dest: "foxden.local", Port: 2222}},
		{in: "b.smith_2@10.0.0.5:22", want: SSHTarget{Dest: "b.smith_2@10.0.0.5", Port: 22}},
		{in: "fe80::1", want: SSHTarget{Dest: "fe80::1"}},
		{in: "me@2001:db8::5", want: SSHTarget{Dest: "me@2001:db8::5"}},
		{in: "my-host_1", want: SSHTarget{Dest: "my-host_1"}},
		{in: "", wantErr: "empty"},
		{in: "-oProxyCommand=sh", wantErr: "dash"},
		{in: "-p", wantErr: "dash"},
		{in: "user@-oProxyCommand=x", wantErr: "host"},
		{in: "-user@host", wantErr: "dash"},
		{in: "us er@host", wantErr: "user"},
		{in: "host name", wantErr: "host"},
		{in: "host;id", wantErr: "host"},
		{in: "host$(id)", wantErr: "host"},
		{in: "host`id`", wantErr: "host"},
		{in: "host|id", wantErr: "host"},
		{in: "host&", wantErr: "host"},
		{in: "'host'", wantErr: "host"},
		{in: "host\nid", wantErr: "host"},
		{in: "host\t", wantErr: "host"},
		{in: "ssh://host", wantErr: "port"},
		{in: "host:", wantErr: "port"},
		{in: "host:0", wantErr: "port"},
		{in: "host:65536", wantErr: "port"},
		{in: "host:22x", wantErr: "port"},
		{in: "host:-1", wantErr: "port"},
		{in: "a@b@c", wantErr: "host"},
		{in: "@host", wantErr: "user"},
		{in: "user@", wantErr: "host"},
		{in: "%h", wantErr: "host"},
		{in: ".", wantErr: "letter or digit"},
		{in: "user@..", wantErr: "letter or digit"},
		{in: ":::", wantErr: "letter or digit"},
		{in: "host/x", wantErr: "host"},
		{in: "fe80::1:22:zz", wantErr: "IPv6"},
		{in: "[::1]:22", wantErr: "IPv6"},
		{in: strings.Repeat("a", 254), wantErr: "host"},
		{in: strings.Repeat("u", 65) + "@host", wantErr: "user"},
		{in: strings.Repeat("a", 321), wantErr: "too long"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := ParseSSHTarget(tt.in)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ParseSSHTarget(%q) = %+v, %v; want an error containing %q", tt.in, got, err, tt.wantErr)
				}
				if strings.ContainsAny(err.Error(), "\n\t") {
					t.Errorf("error carries control characters: %q", err)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("ParseSSHTarget(%q) = %+v, %v; want %+v", tt.in, got, err, tt.want)
			}
			if ValidateSSHTarget(tt.in) != nil {
				t.Error("ValidateSSHTarget disagrees")
			}
		})
	}
}

func TestSSHArgv(t *testing.T) {
	base := []string{
		"ssh", "-T",
		"-o", "BatchMode=yes",
		"-o", "StrictHostKeyChecking=yes",
		"-o", "ForwardAgent=no",
		"-o", "ForwardX11=no",
		"-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no",
		"-o", "ConnectTimeout=5",
		"-o", "ServerAliveInterval=10",
		"-o", "ServerAliveCountMax=3",
	}
	control := []string{"-o", "ControlMaster=auto", "-o", "ControlPath=/s/agentctl/ssh/%C", "-o", "ControlPersist=10m"}
	cat := func(parts ...[]string) []string { return slices.Concat(parts...) }
	tests := []struct {
		name               string
		target, remote, cd string
		want               []string
		wantErr            string
	}{
		{name: "plain", target: "brendan@foxden.local", remote: "tmux -V", want: cat(base, []string{"--", "brendan@foxden.local", "tmux -V"})},
		{name: "port", target: "foxden:2222", remote: "tmux -V", want: cat(base, []string{"-p", "2222", "--", "foxden", "tmux -V"})},
		{name: "control dir", target: "foxden", remote: "x", cd: "/s/agentctl/ssh", want: cat(base, control, []string{"--", "foxden", "x"})},
		{name: "control dir too long", target: "foxden", remote: "x", cd: "/" + strings.Repeat("d", 59), want: cat(base, []string{"--", "foxden", "x"})},
		{name: "control dir at the limit", target: "foxden", remote: "x", cd: "/" + strings.Repeat("d", 58), want: cat(base, []string{"-o", "ControlMaster=auto", "-o", "ControlPath=/" + strings.Repeat("d", 58) + "/%C", "-o", "ControlPersist=10m"}, []string{"--", "foxden", "x"})},
		{name: "control dir with a token", target: "foxden", remote: "x", cd: "/s/%h", want: cat(base, []string{"--", "foxden", "x"})},
		{name: "control dir with a tilde", target: "foxden", remote: "x", cd: "~/ssh", want: cat(base, []string{"--", "foxden", "x"})},
		{name: "option target", target: "-oProxyCommand=touch /tmp/pwned", remote: "x", wantErr: "dash"},
		{name: "no remote", target: "foxden", remote: " ", wantErr: "no remote command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SSHArgv(tt.target, tt.remote, tt.cd)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tt.want) {
				t.Fatalf("argv:\n got %q\nwant %q", got, tt.want)
			}
			// Every option precedes "--"; the target and command follow it.
			dd := slices.Index(got, "--")
			if dd != len(got)-3 {
				t.Errorf(`"--" at %d, want just before the target`, dd)
			}
			for _, o := range []string{"StrictHostKeyChecking=no", "StrictHostKeyChecking=accept-new", "ForwardAgent=yes"} {
				if slices.Contains(got, o) {
					t.Errorf("argv has %s", o)
				}
			}
		})
	}
}

// stubSSH returns an SSHRunner with a canned result, recording the argv.
func stubSSH(stdout, stderr string, code int, err error, got *[]string) SSHRunner {
	return func(_ context.Context, argv []string) ([]byte, []byte, int, error) {
		if got != nil {
			*got = argv
		}
		return []byte(stdout), []byte(stderr), code, err
	}
}

func TestProbeSSH(t *testing.T) {
	tests := []struct {
		name          string
		stdout        string
		stderr        string
		code          int
		runErr        error
		wantKind      SSHErrorKind
		wantPermanent bool
		wantMsg       string
		wantVersion   string
		wantSessions  []string
	}{
		{name: "ok", stdout: "3.6a\nagentctl-agentctl\nmain\n", wantVersion: "3.6a", wantSessions: []string{"agentctl-agentctl", "main"}},
		{name: "exactly 3.2", stdout: "3.2\n", wantVersion: "3.2"},
		{name: "next build", stdout: "next-3.7\nx\n", wantVersion: "next-3.7", wantSessions: []string{"x"}},
		{name: "unparseable version passes", stdout: "master\n", wantVersion: "master"},
		{name: "escape in session name cleaned", stdout: "3.6\nev\x1b[2Jil\n", wantVersion: "3.6", wantSessions: []string{"evil"}},
		{name: "old tmux", stdout: "3.1c\n", wantKind: SSHOldTmux, wantPermanent: true, wantMsg: "too old"},
		{name: "tmux 2.9", stdout: "2.9\n", wantKind: SSHOldTmux, wantPermanent: true, wantMsg: "3.2 or newer"},
		{name: "unknown host key", code: 255, stderr: "No ED25519 host key is known for foxden.local and you have requested strict checking.\nHost key verification failed.\n", wantKind: SSHHostKey, wantPermanent: true, wantMsg: "run 'ssh brendan@foxden.local' once in a terminal to verify the host key"},
		{name: "changed host key", code: 255, stderr: "@@@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @@@\nHost key verification failed.\n", wantKind: SSHHostKey, wantPermanent: true, wantMsg: "CHANGED"},
		{name: "auth", code: 255, stderr: "brendan@foxden.local: Permission denied (publickey).\n", wantKind: SSHAuth, wantPermanent: true, wantMsg: "without a prompt"},
		{name: "unreachable", code: 255, stderr: "ssh: connect to host foxden.local port 22: Connection refused\n", wantKind: SSHUnreachable, wantMsg: "Connection refused"},
		{name: "unreachable escape cleaned", code: 255, stderr: "ssh: \x1b]0;pwn\x07could not resolve\n", wantKind: SSHUnreachable, wantMsg: "ssh: could not resolve"},
		{name: "no tmux", code: 127, stderr: "bash: line 1: tmux: command not found\n", wantKind: SSHNoTmux, wantPermanent: true, wantMsg: "not on the PATH"},
		{name: "no server", code: 1, stderr: "no server running on /tmp/tmux-1000/default\n", wantKind: SSHNoServer, wantMsg: "no tmux server"},
		{name: "tmux socket permission denied is not an ssh login failure", code: 1, stderr: "error connecting to /private/tmp/tmux-501/default (Permission denied)\n", wantKind: SSHNoServer, wantMsg: "no tmux server"},
		{name: "host key text from the remote command", code: 1, stderr: "Host key verification failed.\n", wantKind: SSHOther, wantMsg: "exit status 1"},
		{name: "other remote failure", code: 3, stderr: "boom\n", wantKind: SSHOther, wantMsg: "exit status 3: boom"},
		{name: "empty output", stdout: "\n", wantKind: SSHOther, wantMsg: "no version"},
		{name: "run error", runErr: errors.New("exec: ssh not found"), code: -1, wantKind: SSHOther, wantMsg: "ssh not found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var argv []string
			p, err := ProbeSSH(t.Context(), stubSSH(tt.stdout, tt.stderr, tt.code, tt.runErr, &argv), "brendan@foxden.local")
			if want := []string{"--", "brendan@foxden.local", sshProbeCommand}; !slices.Equal(argv[len(argv)-3:], want) {
				t.Errorf("argv tail = %q", argv[len(argv)-3:])
			}
			if tt.wantMsg == "" {
				if err != nil {
					t.Fatal(err)
				}
				if p.TmuxVersion != tt.wantVersion || !slices.Equal(p.Sessions, tt.wantSessions) {
					t.Errorf("probe = %+v", p)
				}
				return
			}
			sshErr, ok := errors.AsType[*SSHError](err)
			if !ok {
				t.Fatalf("err = %v (%T), want *SSHError", err, err)
			}
			if sshErr.Kind != tt.wantKind || sshErr.Permanent() != tt.wantPermanent || !strings.Contains(sshErr.Msg, tt.wantMsg) {
				t.Errorf("err = %+v (permanent %v), want kind %d permanent %v containing %q", sshErr, sshErr.Permanent(), tt.wantKind, tt.wantPermanent, tt.wantMsg)
			}
			if strings.ContainsRune(sshErr.Msg, 0x1b) || strings.ContainsRune(sshErr.Msg, 0x07) {
				t.Errorf("message carries control characters: %q", sshErr.Msg)
			}
		})
	}
	t.Run("invalid target never runs ssh", func(t *testing.T) {
		ran := false
		run := func(context.Context, []string) ([]byte, []byte, int, error) { ran = true; return nil, nil, 0, nil }
		if _, err := ProbeSSH(t.Context(), run, "-oProxyCommand=x"); err == nil || ran {
			t.Fatalf("err = %v, ran = %v", err, ran)
		}
	})
	t.Run("timeout", func(t *testing.T) {
		run := func(ctx context.Context, _ []string) ([]byte, []byte, int, error) {
			<-ctx.Done()
			return nil, nil, -1, ctx.Err()
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := ProbeSSH(ctx, run, "foxden")
		if sshErr, ok := errors.AsType[*SSHError](err); !ok || sshErr.Kind != SSHUnreachable || sshErr.Permanent() {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestRunSSHExitCodes(t *testing.T) {
	sh, err := os.Stat("/bin/sh")
	if err != nil || sh.IsDir() {
		t.Skip("no /bin/sh")
	}
	out, errb, code, err := RunSSH(t.Context(), []string{"/bin/sh", "-c", "echo out; echo err >&2; exit 7"})
	if err != nil || code != 7 || string(out) != "out\n" || string(errb) != "err\n" {
		t.Fatalf("RunSSH = %q, %q, %d, %v", out, errb, code, err)
	}
	if _, _, code, err := RunSSH(t.Context(), []string{filepath.Join(t.TempDir(), "no-such-ssh")}); err == nil || code != -1 {
		t.Fatalf("missing binary: code %d, err %v", code, err)
	}
}

func TestSSHExitError(t *testing.T) {
	for _, tc := range []struct {
		code      int
		stderr    string
		kind      SSHErrorKind
		permanent bool
	}{
		{255, "Host key verification failed.\n", SSHHostKey, true},
		{255, "brendan@foxden: Permission denied (publickey).\n", SSHAuth, true},
		{255, "ssh: connect to host foxden port 22: Operation timed out\n", SSHUnreachable, false},
		{127, "sh: tmux: command not found\n", SSHNoTmux, true},
		{1, "no server running on /tmp/tmux-1000/default\n", SSHNoServer, false},
	} {
		e := SSHExitError("brendan@foxden\x1b[2J", tc.code, tc.stderr)
		if e.Kind != tc.kind || e.Permanent() != tc.permanent || strings.Contains(e.Msg, "\x1b") {
			t.Errorf("SSHExitError(%d, %q) = %+v", tc.code, tc.stderr, e)
		}
	}
}

func TestParseTmuxVersion(t *testing.T) {
	tests := []struct {
		in           string
		major, minor int
		ok           bool
	}{
		{"3.6a", 3, 6, true},
		{"3.2", 3, 2, true},
		{"next-3.7", 3, 7, true},
		{"3.2-rc2", 3, 2, true},
		{"openbsd-7.5", 7, 5, true},
		{"master", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			major, minor, ok := ParseTmuxVersion(tt.in)
			if major != tt.major || minor != tt.minor || ok != tt.ok {
				t.Errorf("= %d, %d, %v", major, minor, ok)
			}
		})
	}
}

// TestStoreSSHTarget: the ssh target round-trips at 0600, a bad one is
// refused on save, a record without it (older binaries) still loads, and a
// record with a bad one still loads so `host set --no-ssh` can fix it.
func TestStoreSSHTarget(t *testing.T) {
	state := t.TempDir()
	s := NewStore(state)
	h := sampleHost("homelab")
	h.SSH = "brendan@foxden.local:2222"
	if err := s.Save(h); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load("homelab")
	if err != nil || got.SSH != h.SSH {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	fi, err := os.Stat(filepath.Join(s.Dir(), "homelab.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", fi.Mode(), err)
	}

	bad := sampleHost("evil")
	bad.SSH = "-oProxyCommand=sh"
	if err := s.Save(bad); err == nil || s.Exists("evil") {
		t.Fatalf("saving a bad target: err = %v", err)
	}

	// An old record: no "ssh" key at all.
	old := sampleHost("old")
	data, _ := json.Marshal(old)
	if strings.Contains(string(data), `"ssh"`) {
		t.Fatal(`an empty target is still written as "ssh"`)
	}
	if err := os.WriteFile(filepath.Join(s.Dir(), "old.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Load("old"); err != nil || got.SSH != "" {
		t.Fatalf("old record: %+v, %v", got, err)
	}

	// A record edited to hold a bad target loads; SSHArgv refuses it.
	m := map[string]any{}
	_ = json.Unmarshal(data, &m)
	m["name"], m["ssh"] = "edited", "-oProxyCommand=sh"
	data, _ = json.Marshal(m)
	if err := os.WriteFile(filepath.Join(s.Dir(), "edited.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = s.Load("edited")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SSHArgv(got.SSH, "tmux -V", ""); err == nil {
		t.Fatal("SSHArgv accepted the edited target")
	}
}
