package cmd

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/blsmth/agentctl/internal/hosts"
)

// hostActionTimeout bounds one action call to a host.
const hostActionTimeout = 15 * time.Second

// resolveRemoteWindow resolves <host>:<ref> to the host, its client and the
// window's session and ID. A ref whose prefix is not a paired host is an
// error: it never falls back to a local window.
func resolveRemoteWindow(spec string) (host string, c *hosts.Client, session, windowID string, err error) {
	host, ref, ok := parseHostRef(spec)
	if !ok {
		return "", nil, "", "", fmt.Errorf("%q is not a window on a paired host: use <host>:<window>, e.g. homelab:@12 (agentctl host list)", spec)
	}
	g, r, err := resolveRemote(host, ref)
	if err != nil {
		return "", nil, "", "", err
	}
	c, err = hostClientFn(host)
	if err != nil {
		return "", nil, "", "", err
	}
	return host, c, g.Session, r.WindowID, nil
}

// RunHostSend queues text as a message to a remote window: the replacement
// for SendMessage to a worker on a host. With no text it prompts on in for
// one line (the hub's reply popup).
func RunHostSend(ctx context.Context, w io.Writer, in *os.File, spec, text string) error {
	host, c, session, windowID, err := resolveRemoteWindow(spec)
	if err != nil {
		return err
	}
	if err := c.Host().Can(hosts.ActionInput); err != nil {
		return err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		if in == nil || !term.IsTerminal(int(in.Fd())) {
			return fmt.Errorf("no message: give the text as an argument")
		}
		fmt.Fprintf(w, "message to %s:%s: ", host, windowID)
		line, err := bufio.NewReader(in).ReadString('\n')
		if err != nil && line == "" {
			return fmt.Errorf("reading the message: %w", err)
		}
		if text = strings.TrimSpace(line); text == "" {
			return fmt.Errorf("no message")
		}
	}
	cctx, cancel := context.WithTimeout(ctx, hostActionTimeout)
	defer cancel()
	if err := c.Queue(cctx, session, windowID, text); err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	fmt.Fprintf(w, "Queued a message for %s:%s.\n", host, windowID)
	return nil
}

// RunArtifactListHost lists a paired host's artifacts (read scope).
func RunArtifactListHost(ctx context.Context, w io.Writer, host string, jsonOut bool) error {
	c, err := hostClientFor(host)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, hostActionTimeout)
	defer cancel()
	list, err := c.Artifacts(cctx)
	if err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	public := hostPublicURL(cctx, c)
	type entry struct {
		hosts.RemoteArtifact
		Host string `json:"host"`
		URL  string `json:"url"`
	}
	out := make([]entry, 0, len(list))
	for _, a := range list {
		u, err := c.ResolveURL(a.RawURL, public)
		if err != nil {
			return err
		}
		out = append(out, entry{RemoteArtifact: a, Host: host, URL: u})
	}
	if jsonOut {
		return writeJSON(w, out)
	}
	if len(out) == 0 {
		fmt.Fprintf(w, "No artifacts on %s.\n", host)
		return nil
	}
	rows := [][]string{{"ID", "KIND", "PIN", "TITLE", "AGENT", "PROJECT", "REVS", "UPDATED"}}
	for _, a := range out {
		pin := ""
		if a.Pinned {
			pin = "📌"
		}
		rows = append(rows, []string{a.ID, a.Kind, pin, truncWidth(a.Title, 48),
			dash(a.Agent), dash(a.Project), fmt.Sprint(a.RevCount), relTime(a.Updated, hostNow())})
	}
	return writeTable(w, rows)
}

// RunArtifactURLHost prints the capability URL of a host's artifact (its
// latest revision): it opens in a browser that can reach the host, with no
// cookie.
func RunArtifactURLHost(ctx context.Context, w io.Writer, host, id string) error {
	c, err := hostClientFor(host)
	if err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(ctx, hostActionTimeout)
	defer cancel()
	list, err := c.Artifacts(cctx)
	if err != nil {
		return fmt.Errorf("%s: %w", host, err)
	}
	i := slices.IndexFunc(list, func(a hosts.RemoteArtifact) bool { return a.ID == id })
	if i < 0 {
		return fmt.Errorf("no artifact %s on %s (agentctl artifact list --host %s)", id, host, host)
	}
	u, err := c.ResolveURL(list[i].RawURL, hostPublicURL(cctx, c))
	if err != nil {
		return err
	}
	fmt.Fprintln(w, u)
	return nil
}

// hostClientFor is the client for a configured host name.
func hostClientFor(host string) (*hosts.Client, error) {
	if err := hosts.ValidateName(host); err != nil {
		return nil, err
	}
	if !slices.Contains(hostNamesFn(), host) {
		return nil, fmt.Errorf("no host %q (agentctl host list)", host)
	}
	return hostClientFn(host)
}

// hostPublicURL is the host's public hostname base, or "" (best effort:
// links then use the paired address).
func hostPublicURL(ctx context.Context, c *hosts.Client) string {
	info, err := c.HostInfo(ctx)
	if err != nil {
		return ""
	}
	return info.Agentctl.PublicURL
}
