package hooks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCheckEditScript(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "internal", "x")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	existing := filepath.Join(sub, "a.go")
	if err := os.WriteFile(existing, []byte("package x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir() // no .git above it

	tests := []struct {
		name    string
		command string
		cwd     string
		deny    bool
	}{
		{"cat append abs", "cat >> " + existing + " <<'EOF'\nx\nEOF", "", true},
		{"cat append relative", "cat >> internal/x/a.go <<'EOF'\nx\nEOF", repo, true},
		{"cat overwrite new file", "cat > " + filepath.Join(repo, "new.go") + " <<'EOF'\nx\nEOF", "", true},
		{"chained cd", "cd internal/x && cat >> a.go <<'EOF'\nx\nEOF", repo, true},
		{"chained cd abs", "cd " + sub + " && cat >> a.go <<'EOF'\nx\nEOF", "", true},
		{"tee -a", "tee -a " + existing + " <<'EOF'\nx\nEOF", "", true},
		{"python writes literal", "python3 -I - <<'EOF'\np='" + existing + "'\ns=open(p).read()\nopen(p,'w').write(s.replace('a','b'))\nEOF", "", true},
		{"python writes argv", "python3 -I - " + existing + " <<'EOF'\nimport sys\np=sys.argv[1]\nopen(p,'w').write('x')\nEOF", "", true},
		{"python write_text", "python - <<'EOF'\nfrom pathlib import Path\nPath('internal/x/a.go').write_text('x')\nEOF", repo, true},
		{"python in bash -c", "bash -c \"python3 - " + existing + " <<'EOF'\nopen(__import__('sys').argv[1],'a').write('x')\nEOF\"", "", true},
		{"perl -pi", "perl -pi -e 's/a/b/' " + existing, "", true},
		{"perl -i.bak", "perl -i.bak -pe 's/a/b/' " + existing, "", true},
		{"perl -pi relative", "perl -pi -e 's/a/b/' a.go", sub, true},

		{"cat append outside repo", "cat >> " + filepath.Join(outside, "notes.md") + " <<'EOF'\nx\nEOF", repo, false},
		{"cat append cwd outside", "cat >> notes.md <<'EOF'\nx\nEOF", outside, false},
		{"cat append /tmp", "cat >> /tmp/x.txt <<'EOF'\nx\nEOF", repo, false},
		{"tee -a outside", "tee -a " + filepath.Join(outside, "n.md") + " <<'EOF'\nx\nEOF", repo, false},
		{"cat no heredoc", "cat >> " + existing, "", false},
		{"cat read heredoc", "cat <<'EOF'\nx\nEOF", repo, false},
		{"python read-only", "python3 -I - " + existing + " <<'EOF'\nimport sys\nprint(len(open(sys.argv[1]).read()))\nEOF", repo, false},
		{"python writes outside", "python3 - <<'EOF'\nopen('" + filepath.Join(outside, "o.txt") + "','w').write('x')\nEOF", repo, false},
		{"python script file", "python3 tool.py " + existing + " <<'EOF'\nopen(p,'w')\nEOF", repo, false},
		{"python -c", "python3 -c \"open('a.go','w')\"", repo, false},
		{"perl no -i", "perl -ne 'print' " + existing, "", false},
		{"perl -pi outside", "perl -pi -e 's/a/b/' " + filepath.Join(outside, "f"), repo, false},
		{"relative without cwd", "cat >> a.go <<'EOF'\nx\nEOF", "", false},
		{"cd elsewhere", "cd " + outside + " && cat >> n.md <<'EOF'\nx\nEOF", repo, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := checkEditScript(tt.command, tt.cwd)
			if tt.deny != (got != "") {
				t.Fatalf("checkEditScript = %q, deny want %v", got, tt.deny)
			}
			if tt.deny && (!strings.Contains(got, "Edit tool") || !strings.Contains(got, "script file")) {
				t.Errorf("reason does not tell the agent what to do: %q", got)
			}
		})
	}
}

func TestEditScriptInGlobalDenyList(t *testing.T) {
	repo := t.TempDir()
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := "cat >> README.md <<'EOF'\nx\nEOF"
	if got := checkGlobalDenyListIn(cmd, repo); got == "" {
		t.Error("cat append in a repo passed the deny list")
	}
	if got := checkGlobalDenyListIn(cmd, t.TempDir()); got != "" {
		t.Errorf("cat append outside a repo denied: %q", got)
	}
}
