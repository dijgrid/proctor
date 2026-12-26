package mirror

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/dijgrid/proctor/internal/git"
)

// TestPushLFSToAServer sends a file that only the gate has to a server that
// speaks the Git LFS protocol, as GitHub does.
func TestPushLFSToAServer(t *testing.T) {
	ctx := context.Background()
	if _, err := git.At("").Run(ctx, "lfs", "version"); err != nil {
		t.Skip("git lfs is not installed")
	}
	config := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(config, []byte("[user]\n\tname = Test\n\temail = test@example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", config)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	var mu sync.Mutex
	received := map[string]string{}
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info/lfs/objects/batch"):
			var batch struct{ Objects []map[string]any }
			if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
				t.Error(err)
			}
			for _, o := range batch.Objects {
				o["actions"] = map[string]any{"upload": map[string]any{"href": server.URL + "/put/" + o["oid"].(string)}}
			}
			w.Header().Set("Content-Type", "application/vnd.git-lfs+json")
			_ = json.NewEncoder(w).Encode(map[string]any{"transfer": "basic", "objects": batch.Objects})
		case r.Method == http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			received[filepath.Base(r.URL.Path)] = string(body)
			mu.Unlock()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	run := func(repo git.Repo, args ...string) string {
		t.Helper()
		out, err := repo.Run(ctx, args...)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	root := t.TempDir()
	project, gate, clone := filepath.Join(root, "project"), filepath.Join(root, "gate.git"), filepath.Join(root, "clone")
	run(git.At(""), "init", "--quiet", project)
	run(git.At(""), "init", "--quiet", "--bare", "--initial-branch=main", gate)
	run(git.At(""), "clone", "--quiet", gate, clone)
	work := git.At(clone)
	run(work, "lfs", "install", "--local")
	for name, text := range map[string]string{".gitattributes": "*.bin filter=lfs diff=lfs merge=lfs -text\n", "a.bin": "content of a\n"} {
		if err := os.WriteFile(filepath.Join(clone, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run(work, "add", "--all")
	run(work, "commit", "--quiet", "--message", "add a")
	run(work, "push", "--quiet", "origin", "HEAD:refs/heads/main")
	commit := run(work, "rev-parse", "HEAD")

	m := &Mirror{gate: git.At(gate), source: filepath.Join(project, ".git"), url: server.URL + "/me/demo.git"}
	if err := m.pushLFS(ctx, commit); err != nil {
		t.Fatal(err)
	}
	if len(received) != 1 {
		t.Fatalf("the server has %v", received)
	}
	for _, text := range received {
		if text != "content of a\n" {
			t.Errorf("the server has %q", text)
		}
	}
}
