package demo

import (
	"strings"
	"testing"
)

const livePhone = `
phone:
  live: true
  steps:
    - open: approvals
    - wait: css:button.btn.primary
    - sleep: 1500ms
    - tap: css:button.btn.primary
    - open: window:orch
    - screenshot: fleet
`

func TestLivePhoneScene(t *testing.T) {
	s, err := ParseScene([]byte(minimalScene + livePhone))
	if err != nil {
		t.Fatal(err)
	}
	if !s.Phone.Live {
		t.Fatal("live not set")
	}
	cfg := demoConfig(s)
	sv := cfg.Serve
	if sv.Listen != "127.0.0.1:0" || strings.Join(sv.AllowCIDRs, ",") != "127.0.0.1/32" || !sv.AllowWrite || sv.KeepAwake == nil || *sv.KeepAwake {
		t.Errorf("serve config = %+v, want loopback-only, writes on, keep-awake off", sv)
	}
	if plain, _ := ParseScene([]byte(minimalScene)); demoConfig(plain).Serve.Listen != "" {
		t.Error("a scene without a live phone configures serve")
	}

	plan, outs, err := BuildPhonePlan(s, "/out/x")
	if err != nil {
		t.Fatal(err)
	}
	if k, a := plan.Steps[2].Kind, plan.Steps[2].Arg; k != "sleep" || a != "1500" {
		t.Errorf("sleep step = %s %s", k, a)
	}
	if len(outs) != 1 || outs[0] != "/out/x-phone-fleet.png" {
		t.Errorf("outs = %q", outs)
	}
	plan.LivePlan("agentctl_device", "tok", &Manifest{Windows: map[string]WindowPlace{"orch": {Session: "agentctl-acme-api", ID: "@7"}}})
	if !plan.Live || plan.Cookie.Value != "tok" || plan.Windows["orch"].WindowID != "@7" || plan.WaitMS != 90000 {
		t.Errorf("live plan = %+v", plan)
	}
	data, _ := plan.JSON()
	for _, want := range []string{`"live": true`, `"window_id": "@7"`, `"wait_ms": 90000`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("plan JSON missing %s:\n%s", want, data)
		}
	}
}

func TestLivePhoneErrors(t *testing.T) {
	approval := strings.Replace(minimalScene, "    state: working\n", "    state: idle\n    approval: agentctl dispatch --prompt x\n", 1)
	tests := []struct{ name, scene, want string }{
		{"approval:key on a live phone", approval + "phone:\n  live: true\n  steps:\n    - open: approval:orch\n    - screenshot\n", "a live phone opens approvals"},
		{"bad sleep", minimalScene + "phone:\n  steps:\n    - sleep: 2m\n    - screenshot\n", `sleep: "2m"`},
		{"sleep with tap", minimalScene + "phone:\n  steps:\n    - sleep: 1s\n      tap: x\n    - screenshot\n", "exactly one action per step"},
		{"bad open", minimalScene + "phone:\n  steps:\n    - open: inbox\n    - screenshot\n", "fleet, schedules, approvals"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseScene([]byte(tt.scene)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q", err, tt.want)
			}
		})
	}
	if _, err := ParseScene([]byte(approval + "phone:\n  steps:\n    - open: approval:orch\n    - open: approvals\n    - screenshot\n")); err != nil {
		t.Errorf("dev-server phone with approval:orch and approvals: %v", err)
	}
}

func TestServeBanner(t *testing.T) {
	for out, want := range map[string]string{
		"agentctl serve listening on https://mac.local:54321/ (CA ab:cd)\n": "54321",
		"agentctl serve listening on https://127.0.0.1:8443 (CA x)\n":       "8443",
		"starting\n": "",
	} {
		m := serveBannerRE.FindStringSubmatch(out)
		got := ""
		if m != nil {
			got = m[1]
		}
		if got != want {
			t.Errorf("port of %q = %q, want %q", out, got, want)
		}
	}
}

func TestLivePhoneRecord(t *testing.T) {
	l, err := NewLayout(t.TempDir() + "/agentctl-demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ReadLivePhone(l); err == nil {
		t.Error("missing record: want an error")
	}
	want := LivePhone{URL: "https://127.0.0.1:1", Cookie: "c", Token: "t"}
	if err := WriteLivePhone(l, want); err != nil {
		t.Fatal(err)
	}
	if got, err := ReadLivePhone(l); err != nil || got != want {
		t.Errorf("round trip = %+v %v", got, err)
	}
}

func TestLastLines(t *testing.T) {
	if got := lastLines("a\nb\nc\n\n", 2); got != "b | c" {
		t.Errorf("lastLines = %q", got)
	}
}
