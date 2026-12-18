package dispatchapproval

import (
	"errors"
	"testing"
	"time"

	ctxstore "github.com/blsmth/agentctl/internal/context"
)

func TestHostDispatchPin(t *testing.T) {
	args := []string{"--host", "homelab", "--issue", "42"}
	pin := HostDispatch{Repo: "o/r", Agent: "go-engineer", Spec: &ctxstore.Entry{Key: "ticket-o__r-42-spec", Content: "spec"}, Source: "laptop"}
	tests := []struct {
		name    string
		window  string
		args    []string
		advance time.Duration
		wantErr bool
	}{
		{name: "same window and args", window: "@1", args: args},
		{name: "other window", window: "@2", args: args, wantErr: true},
		{name: "other args", window: "@1", args: []string{"--host", "other", "--issue", "42"}, wantErr: true},
		{name: "expired", window: "@1", args: args, advance: TTL + time.Second, wantErr: true},
		{name: "no window", window: "", args: args, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, clock := useDir(t)
			if err := RecordHostDispatch("@1", args, pin); err != nil {
				t.Fatal(err)
			}
			*clock = clock.Add(tt.advance)
			got, err := ConsumeHostDispatch(tt.window, tt.args)
			if tt.wantErr {
				if !errors.Is(err, ErrNotApproved) {
					t.Fatalf("err = %v, want ErrNotApproved", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Repo != pin.Repo || got.Agent != pin.Agent || got.Spec == nil || got.Spec.Content != pin.Spec.Content || got.Spec.Key != pin.Spec.Key || got.Source != "laptop" {
				t.Errorf("pin = %+v, want %+v", got, pin)
			}
		})
	}
}

func TestHostDispatchPinSingleUse(t *testing.T) {
	useDir(t)
	args := []string{"--host", "homelab", "-a", "x", "-k", "k"}
	if err := RecordHostDispatch("@1", args, HostDispatch{Repo: "o/r", Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeHostDispatch("@1", args); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if _, err := ConsumeHostDispatch("@1", args); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("replayed consume: err = %v, want ErrNotApproved", err)
	}
}

// A plain dispatch approval for the same words is not a host pin, and the
// two never overwrite each other.
func TestHostDispatchPinKindsAreSeparate(t *testing.T) {
	useDir(t)
	args := []string{"--host", "homelab", "--issue", "42"}
	if err := Record("@1", args); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeHostDispatch("@1", args); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("plain marker consumed as a host pin: err = %v", err)
	}
	if err := RecordHostDispatch("@1", args, HostDispatch{Repo: "o/r"}); err != nil {
		t.Fatal(err)
	}
	if err := Consume("@1", args); err != nil {
		t.Fatalf("plain marker lost after recording a pin: %v", err)
	}
	if _, err := ConsumeHostDispatch("@1", args); err != nil {
		t.Fatalf("pin lost: %v", err)
	}
	if err := RecordCronPrompt("@1", args, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := ConsumeHostDispatch("@1", args); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("cron pin consumed as a host pin: err = %v", err)
	}
}

func TestHostDispatchHash(t *testing.T) {
	a := HostDispatch{Repo: "o/r", Prompt: "p", Source: "laptop"}
	b := a
	b.Source = "phone"
	if a.Hash() != b.Hash() {
		t.Error("Source changed the hash")
	}
	c := a
	c.Prompt = "q"
	if a.Hash() == c.Hash() {
		t.Error("Prompt did not change the hash")
	}
	if len(a.Hash()) != 64 {
		t.Errorf("hash %q is not hex SHA-256", a.Hash())
	}
}
