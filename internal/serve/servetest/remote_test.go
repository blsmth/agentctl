package servetest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// TestHarnessRemoteHost: with the paired host on, the phone's fleet ends
// with homelab's group, its approval is listed host-qualified, and a reply
// and an approval answer reach homelab through the laptop's proxy.
func TestHarnessRemoteHost(t *testing.T) {
	h := newHarness(t)
	if w := call(t, h, "GET", "/v1/fleet", "", false); strings.Contains(w.Body.String(), "homelab") {
		t.Fatalf("remote shown before SetRemote: %s", w.Body)
	}
	if w := call(t, h, "POST", ControlPrefix+"remote", `{"on":true}`, false); w.Code != http.StatusOK {
		t.Fatalf("remote on: %d %s", w.Code, w.Body)
	}
	var fl struct {
		Groups []struct {
			Host    string `json:"host"`
			Session string `json:"session"`
			Key     string `json:"key"`
		} `json:"groups"`
	}
	w := call(t, h, "GET", "/v1/fleet", "", false)
	if err := json.Unmarshal(w.Body.Bytes(), &fl); err != nil {
		t.Fatal(err)
	}
	last := fl.Groups[len(fl.Groups)-1]
	if last.Host != RemoteHostName || last.Session != "agentctl-media" || last.Key != "homelab:/home/me/code/media" {
		t.Fatalf("last group %+v", last)
	}

	if w := call(t, h, "POST", "/v1/hosts/homelab/sessions/agentctl-media/windows/@14/reply", `{"text":"thanks"}`, false); w.Code != http.StatusOK {
		t.Fatalf("proxied reply: %d %s", w.Code, w.Body)
	}
	acts := h.RemoteActions()
	if len(acts) != 1 || acts[0].Kind != "reply" || acts[0].Window != "@14" || acts[0].Text != "thanks" {
		t.Fatalf("homelab recorded %+v", acts)
	}
	if len(h.Actions()) != 0 {
		t.Errorf("laptop recorded %+v", h.Actions())
	}

	w = call(t, h, "POST", ControlPrefix+"remote/approvals", `{"asking_agent":"test-writer","session":"agentctl-media","window_id":"@13","command":"rm -rf x"}`, false)
	var opened struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil || opened.ID == "" {
		t.Fatalf("open remote approval: %d %s", w.Code, w.Body)
	}
	var list struct {
		Approvals []struct {
			ID            string `json:"id"`
			Host          string `json:"host"`
			PayloadSHA256 string `json:"payload_sha256"`
		} `json:"approvals"`
	}
	w = call(t, h, "GET", "/v1/approvals", "", false)
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil || len(list.Approvals) != 1 {
		t.Fatalf("approvals: %s", w.Body)
	}
	a := list.Approvals[0]
	if a.ID != "homelab:"+opened.ID || a.Host != "homelab" {
		t.Fatalf("listed %+v", a)
	}
	body := fmt.Sprintf(`{"decision":"allow","payload_sha256":%q}`, a.PayloadSHA256)
	if w := call(t, h, "POST", "/v1/hosts/homelab/approvals/"+opened.ID, body, false); w.Code != http.StatusOK {
		t.Fatalf("answer: %d %s", w.Code, w.Body)
	}
	waitUntil(t, "homelab records the decision", func() bool {
		for _, a := range h.RemoteActions() {
			if a.Kind == "approval" && a.ID == opened.ID && a.Decision == "allow" {
				return true
			}
		}
		return false
	})

	h.Reset()
	if w := call(t, h, "GET", "/v1/fleet", "", false); strings.Contains(w.Body.String(), "homelab") {
		t.Errorf("remote shown after reset: %s", w.Body)
	}
}

// waitUntil polls cond until it holds, failing after 5s.
func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
