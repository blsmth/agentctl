package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/blsmth/agentctl/internal/config"
	"github.com/blsmth/agentctl/internal/ratelimit"
)

func TestPeerLabel(t *testing.T) {
	for in, want := range map[string]string{
		"MacBook Pro":   "macbook-pro",
		"1laptop":       "laptop",
		"../../etc":     "etc",
		"":              "peer",
		"***":           "peer",
		"brendan's mac": "brendan-s-mac",
	} {
		if got := peerLabel(in); got != want {
			t.Errorf("peerLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRatelimitsExchangeRoutes(t *testing.T) {
	ts := newTestServer(t, config.ServeConfig{AllowWrite: true})
	_, reader := ts.pairController(t, "Laptop", ScopeRead)
	_, actor := ts.pairController(t, "Laptop", ScopeRead, ScopeAct)
	_, phone := ts.pairDevice(t, "phone")
	h := ts.chain(ts.router)

	if err := ratelimit.SavePushed(&ratelimit.PushedRateLimits{UpdatedAt: ts.clock.Now().Unix(), FiveHour: &ratelimit.PushedWindow{UsedPercentage: 12}}); err != nil {
		t.Fatal(err)
	}
	w := send(h, http.MethodGet, "/v1/ratelimits", "", withBearer(reader))
	if w.Code != http.StatusOK {
		t.Fatalf("GET = %d %s", w.Code, w.Body)
	}
	var got ratelimitsBody
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || len(got.Accounts) != 1 || got.Accounts[0].Limits.FiveHour.UsedPercentage != 12 {
		t.Fatalf("GET body = %s (%v)", w.Body, err)
	}

	body := fmt.Sprintf(`{"accounts":[{"account":"","home":true,"limits":{"updated_at":%d,"five_hour":{"used_percentage":77,"resets_at":%d}}}]}`,
		ts.clock.Now().Unix()+10, ts.clock.Now().Unix()+3600)
	for name, tok := range map[string]string{"read-only controller": reader, "phone": phone} {
		if w := send(h, http.MethodPost, "/v1/ratelimits/peer", body, withBearer(tok)); w.Code == http.StatusOK {
			t.Errorf("%s stored a peer reading", name)
		}
	}
	if w := send(h, http.MethodPost, "/v1/ratelimits/peer", `{"accounts":`, withBearer(actor)); w.Code != http.StatusBadRequest {
		t.Errorf("bad json = %d", w.Code)
	}
	big := `{"accounts":[` + strings.Repeat(`{"account":"x","limits":{}},`, 3000) + `{}]}`
	if w := send(h, http.MethodPost, "/v1/ratelimits/peer", big, withBearer(actor)); w.Code != http.StatusBadRequest {
		t.Errorf("oversized body = %d", w.Code)
	}
	if w := send(h, http.MethodPost, "/v1/ratelimits/peer", body, withBearer(actor)); w.Code != http.StatusOK {
		t.Fatalf("POST = %d %s", w.Code, w.Body)
	}
	r, _ := ratelimit.Newest("", true, ts.clock.Now().Add(20*time.Second))
	if r.Host != "laptop" || r.Limits.FiveHour.UsedPercentage != 77 {
		t.Errorf("newest = %+v", r)
	}
	// The peer's reading is never served back out.
	w = send(h, http.MethodGet, "/v1/ratelimits", "", withBearer(reader))
	got = ratelimitsBody{}
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if len(got.Accounts) != 1 || got.Accounts[0].Limits.FiveHour.UsedPercentage != 12 {
		t.Errorf("GET echoed a peer: %s", w.Body)
	}
}
