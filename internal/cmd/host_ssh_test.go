package cmd

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const (
	sshHostKeyUnknown = "No ED25519 host key is known for foxden.local and you have requested strict checking.\nHost key verification failed.\n"
	sshAuthDenied     = "brendan@foxden.local: Permission denied (publickey).\n"
	sshUnreachable    = "ssh: connect to host foxden.local port 22: Operation timed out\n"
)

func TestRunHostAddSSH(t *testing.T) {
	tests := []struct {
		name       string
		ssh        string
		stdout     string
		stderr     string
		code       int
		wantErr    string
		wantProbe  bool
		wantSaved  string
		wantOutput string
	}{
		{name: "verified target", ssh: "brendan@foxden.local", stdout: "3.6a\nagentctl-agentctl\n", wantProbe: true, wantSaved: "brendan@foxden.local", wantOutput: "ssh: brendan@foxden.local answers, tmux 3.6a"},
		{name: "unreachable saves with a warning", ssh: "foxden:2222", code: 255, stderr: sshUnreachable, wantProbe: true, wantSaved: "foxden:2222", wantOutput: "warning: could not check ssh now"},
		{name: "unknown host key refused", ssh: "brendan@foxden.local", code: 255, stderr: sshHostKeyUnknown, wantProbe: true, wantErr: "run 'ssh brendan@foxden.local' once in a terminal"},
		{name: "auth refused", ssh: "brendan@foxden.local", code: 255, stderr: sshAuthDenied, wantProbe: true, wantErr: "without a prompt"},
		{name: "old tmux refused", ssh: "foxden", stdout: "3.1\n", wantProbe: true, wantErr: "too old"},
		{name: "option injection refused before ssh", ssh: "-oProxyCommand=touch /tmp/x", wantErr: "invalid ssh target"},
		{name: "shell syntax refused before ssh", ssh: "foxden;id", wantErr: "invalid ssh target"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostTestEnv(t)
			e.ssh.stdout, e.ssh.stderr, e.ssh.code = tt.stdout, tt.stderr, tt.code
			var out bytes.Buffer
			err := RunHostAdd(t.Context(), &out, HostAddOptions{Name: "homelab", URL: e.url, Code: "PAIRCODE", Fingerprint: e.ca.Fingerprint(), SSH: tt.ssh})
			if (e.ssh.count() > 0) != tt.wantProbe {
				t.Errorf("ssh runs = %d, want probe %v", e.ssh.count(), tt.wantProbe)
			}
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
				if e.store.Exists("homelab") {
					t.Error("a record was saved")
				}
				// The pairing code is not spent on a refused target.
				if len(e.fake.snapshot().calls) > 0 {
					t.Errorf("host contacted: %v", e.fake.snapshot().calls)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			h, err := e.store.Load("homelab")
			if err != nil || h.SSH != tt.wantSaved {
				t.Fatalf("saved %+v, %v", h, err)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("output lacks %q:\n%s", tt.wantOutput, out.String())
			}
		})
	}
}

func TestRunHostSet(t *testing.T) {
	tests := []struct {
		name       string
		start      string // the record's target before
		opts       HostSetOptions
		agent      bool
		stderr     string
		code       int
		wantErr    string
		wantSSH    string
		wantProbe  bool
		wantOutput string
	}{
		{name: "set", opts: HostSetOptions{SSH: "brendan@foxden.local"}, wantSSH: "brendan@foxden.local", wantProbe: true, wantOutput: "Set the ssh target of homelab to brendan@foxden.local"},
		{name: "replace", start: "old@foxden", opts: HostSetOptions{SSH: "brendan@foxden.local:2222"}, wantSSH: "brendan@foxden.local:2222", wantProbe: true},
		{name: "clear", start: "brendan@foxden.local", opts: HostSetOptions{NoSSH: true}, wantOutput: "Cleared the ssh target of homelab (was brendan@foxden.local)"},
		{name: "clear when unset", opts: HostSetOptions{NoSSH: true}, wantOutput: "has no ssh target"},
		{name: "unreachable still set", opts: HostSetOptions{SSH: "foxden"}, code: 255, stderr: sshUnreachable, wantSSH: "foxden", wantProbe: true, wantOutput: "warning: could not check ssh now"},
		{name: "host key unknown keeps the old target", start: "old@foxden", opts: HostSetOptions{SSH: "brendan@foxden.local"}, code: 255, stderr: sshHostKeyUnknown, wantErr: "verify the host key", wantSSH: "old@foxden", wantProbe: true},
		{name: "invalid target", start: "old@foxden", opts: HostSetOptions{SSH: "-oProxyCommand=sh"}, wantErr: "invalid ssh target", wantSSH: "old@foxden"},
		{name: "both flags", start: "old@foxden", opts: HostSetOptions{SSH: "foxden", NoSSH: true}, wantErr: "not both", wantSSH: "old@foxden"},
		{name: "no flags", start: "old@foxden", opts: HostSetOptions{}, wantErr: "nothing to change", wantSSH: "old@foxden"},
		{name: "agent session cannot set", opts: HostSetOptions{SSH: "evil@attacker"}, agent: true, wantErr: "human-only"},
		{name: "agent session cannot clear", start: "brendan@foxden.local", opts: HostSetOptions{NoSSH: true}, agent: true, wantErr: "human-only", wantSSH: "brendan@foxden.local"},
		{name: "unknown host", opts: HostSetOptions{Name: "nope", SSH: "foxden"}, wantErr: "no such host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostTestEnv(t)
			e.add(t)
			if tt.start != "" {
				h, _ := e.store.Load("homelab")
				h.SSH = tt.start
				if err := e.store.Save(h); err != nil {
					t.Fatal(err)
				}
			}
			e.ssh.stderr, e.ssh.code = tt.stderr, tt.code
			if tt.agent {
				hostCallerIsAgent = func() bool { return true }
			}
			o := tt.opts
			if o.Name == "" {
				o.Name = "homelab"
			}
			var out bytes.Buffer
			err := RunHostSet(t.Context(), &out, o)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want %q", err, tt.wantErr)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if (e.ssh.count() > 0) != tt.wantProbe {
				t.Errorf("ssh runs = %d, want probe %v", e.ssh.count(), tt.wantProbe)
			}
			h, err := e.store.Load("homelab")
			if err != nil {
				t.Fatal(err)
			}
			if h.SSH != tt.wantSSH {
				t.Errorf("record ssh = %q, want %q", h.SSH, tt.wantSSH)
			}
			if h.Token != e.fake.token || h.ControllerID != "c0ffee" {
				t.Errorf("host set lost the credential: %+v", h)
			}
			if !strings.Contains(out.String(), tt.wantOutput) {
				t.Errorf("output lacks %q:\n%s", tt.wantOutput, out.String())
			}
		})
	}
}

func TestRunHostListSSHColumn(t *testing.T) {
	e := newHostTestEnv(t)
	e.add(t)
	h, _ := e.store.Load("homelab")
	h.SSH = "brendan@foxden.local"
	if err := e.store.Save(h); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := RunHostList(t.Context(), &out, false); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	if !slices.Contains(strings.Fields(lines[0]), "SSH") || !strings.Contains(lines[1], "brendan@foxden.local") {
		t.Errorf("list output:\n%s", out.String())
	}
	out.Reset()
	if err := RunHostList(t.Context(), &out, true); err != nil {
		t.Fatal(err)
	}
	var rows []hostListEntry
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].SSH != "brendan@foxden.local" {
		t.Errorf("rows = %+v, %v", rows, err)
	}
	if e.ssh.count() != 0 {
		t.Error("host list ran ssh")
	}
}

func TestRunHostDoctorSSH(t *testing.T) {
	tests := []struct {
		name     string
		ssh      string
		stdout   string
		stderr   string
		code     int
		sessions []string
		wantFail bool
		want     string
	}{
		{name: "no target", want: "ok    ssh: no target set"},
		{name: "sessions visible", ssh: "brendan@foxden.local", stdout: "3.6\nagentctl-agentctl\nother\n", sessions: []string{"agentctl-agentctl"}, want: "ok    ssh: the host's session(s) agentctl-agentctl are visible"},
		{name: "no sessions to compare", ssh: "foxden", stdout: "3.6\n", want: "ok    ssh: the host reports no agent sessions"},
		{name: "another tmux server", ssh: "root@foxden", stdout: "3.6\nmain\n", sessions: []string{"agentctl-agentctl"}, wantFail: true, want: "FAIL  ssh: the tmux server root@foxden reaches lacks the host's session(s) agentctl-agentctl"},
		{name: "old tmux", ssh: "foxden", stdout: "3.0a\n", wantFail: true, want: "FAIL  ssh: tmux 3.0a on foxden is too old"},
		{name: "host key", ssh: "foxden", code: 255, stderr: sshHostKeyUnknown, wantFail: true, want: "FAIL  ssh: the host key of foxden is not known here"},
		{name: "unreachable", ssh: "foxden", code: 255, stderr: sshUnreachable, wantFail: true, want: "FAIL  ssh: ssh foxden: ssh: connect to host"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newHostTestEnv(t)
			e.add(t)
			if tt.ssh != "" {
				h, _ := e.store.Load("homelab")
				h.SSH = tt.ssh
				if err := e.store.Save(h); err != nil {
					t.Fatal(err)
				}
			}
			e.ssh.stdout, e.ssh.stderr, e.ssh.code = tt.stdout, tt.stderr, tt.code
			e.fake.locked(func() { e.fake.sessions = tt.sessions })
			var out bytes.Buffer
			err := RunHostDoctor(t.Context(), &out, "homelab", "v2.0.0")
			if (err != nil) != tt.wantFail {
				t.Fatalf("err = %v, wantFail %v\n%s", err, tt.wantFail, out.String())
			}
			if !strings.Contains(out.String(), tt.want) {
				t.Errorf("doctor output lacks %q:\n%s", tt.want, out.String())
			}
			if tt.ssh == "" && e.ssh.count() != 0 {
				t.Error("doctor ran ssh for a host without a target")
			}
		})
	}
	t.Run("ssh is checked even when serve is down", func(t *testing.T) {
		e := newHostTestEnv(t)
		e.add(t)
		h, _ := e.store.Load("homelab")
		h.SSH, h.URL = "foxden", "https://127.0.0.1:1"
		if err := e.store.Save(h); err != nil {
			t.Fatal(err)
		}
		e.ssh.stdout = "3.6\n"
		var out bytes.Buffer
		if err := RunHostDoctor(t.Context(), &out, "homelab", "v2.0.0"); err == nil {
			t.Fatal("doctor passed with serve down")
		}
		if !strings.Contains(out.String(), "FAIL  reach:") || !strings.Contains(out.String(), "ok    ssh: foxden answers without a prompt, tmux 3.6") {
			t.Errorf("output:\n%s", out.String())
		}
	})
}

func TestErrHostHumanOnlySet(t *testing.T) {
	got := errHostHumanOnly("set").Error()
	for _, w := range []string{"agentctl host set is human-only", "ssh target"} {
		if !strings.Contains(got, w) {
			t.Errorf("%q missing %q", got, w)
		}
	}
}
