// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/zyvorai/kairon/internal/kaironctl"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// The dashboard's "Show command" (web/src/lib/commands.ts) must do what the
// button does. Each case in commands.fixtures.json is played twice against
// the same fake API server: the button's request through kairon-ui's handler,
// and the printed command through kaironctl. The writes must match. Routes
// kaironctl relays through kairon-ui are compared as HTTP requests instead.
// No shell is involved: the command line is split by shellWords below.

type commandCase struct {
	Name      string                        `json:"name"`
	Method    string                        `json:"method"`
	Path      string                        `json:"path"`
	NS        string                        `json:"ns"`
	Body      json.RawMessage               `json:"body"`
	Command   string                        `json:"command"`
	Seed      json.RawMessage               `json:"seed"`
	Migration *model.MachineMigrationStatus `json:"migration"`
	Relay     bool                          `json:"relay"`
	Yes       bool                          `json:"yes"`
}

type recorder struct {
	mu      sync.Mutex
	machine map[string]any
	mig     *model.MachineMigrationStatus
	writes  []string
}

func (rec *recorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	if r.Method != http.MethodGet {
		rec.writes = append(rec.writes, r.Method+" "+r.URL.Path+" "+normalizeWrite(raw))
		if len(raw) == 0 {
			raw = []byte("{}")
		}
		_, _ = w.Write(raw)
		return
	}
	base := "/apis/kairon.zyvor.dev/v1/namespaces/team-a/"
	switch {
	case r.URL.Path == base+"machines/web":
		_ = json.NewEncoder(w).Encode(rec.machine)
	case r.URL.Path == base+"machinemigrations/mig1" && rec.mig != nil:
		_ = json.NewEncoder(w).Encode(model.MachineMigration{Metadata: model.ObjectMeta{Name: "mig1", Namespace: "team-a"}, Status: *rec.mig})
	case strings.HasSuffix(r.URL.Path, "/persistentvolumeclaims/my-claim"):
		_, _ = w.Write([]byte(`{"metadata":{"name":"my-claim"},"status":{"phase":"Bound"}}`))
	case r.URL.Path == "/apis/kairon.zyvor.dev/v1/machines":
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{rec.machine}})
	case strings.HasSuffix(r.URL.Path, "/nodes/node1"):
		_, _ = w.Write([]byte(`{"metadata":{"name":"node1"}}`))
	case strings.HasSuffix(r.URL.Path, "/nodes/node2"):
		_, _ = w.Write([]byte(`{"metadata":{"name":"node2"}}`))
	case strings.HasSuffix(r.URL.Path, "/nodes"):
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"node2"}}]}`))
	default:
		http.Error(w, `{"kind":"Status","code":404}`, http.StatusNotFound)
	}
}

var (
	stampRE   = regexp.MustCompile(`\d{8}-\d{6}`)
	rfc3339RE = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d+)?Z`)
	forkRE    = regexp.MustCompile(`-fork-[0-9a-f]+`)
)

// normalizeWrite drops what differs between two identical requests: times,
// generated names, key order, and the tcp a port forward may leave implicit.
func normalizeWrite(raw []byte) string {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return ""
	}
	if m, ok := v.(map[string]any); ok && len(m) == 0 {
		return ""
	}
	var walk func(any)
	walk = func(x any) {
		switch t := x.(type) {
		case map[string]any:
			if _, ok := t["hostPort"]; ok && t["protocol"] == "tcp" {
				delete(t, "protocol")
			}
			// The optimistic-concurrency pin is not part of the change.
			delete(t, "resourceVersion")
			if md, ok := t["metadata"].(map[string]any); ok {
				delete(md, "resourceVersion")
				if len(md) == 0 {
					delete(t, "metadata")
				}
			}
			for _, c := range t {
				walk(c)
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	out, _ := json.Marshal(v)
	s := stampRE.ReplaceAllString(string(out), "STAMP")
	s = rfc3339RE.ReplaceAllString(s, "TIME")
	return forkRE.ReplaceAllString(s, "-fork-X")
}

// withoutEmpty drops what the server's marshalling adds to an object and a
// written manifest leaves out: empty objects, nulls, "" and creationTimestamp.
func withoutEmpty(t *testing.T, write string) string {
	t.Helper()
	at := strings.Index(write, "{")
	var v map[string]any
	if at < 0 || json.Unmarshal([]byte(write[at:]), &v) != nil {
		t.Fatalf("not an object write: %q", write)
	}
	var prune func(map[string]any)
	prune = func(m map[string]any) {
		delete(m, "creationTimestamp")
		for k, x := range m {
			if child, ok := x.(map[string]any); ok {
				prune(child)
				if len(child) == 0 {
					delete(m, k)
				}
			} else if x == nil || x == "" {
				delete(m, k)
			}
		}
	}
	prune(v)
	out, _ := json.Marshal(v)
	return write[:at] + string(out)
}

func mergeObject(dst, src map[string]any) {
	for k, v := range src {
		child, ok := v.(map[string]any)
		if have, ok2 := dst[k].(map[string]any); ok && ok2 {
			mergeObject(have, child)
			continue
		}
		dst[k] = v
	}
}

func seedMachine(t *testing.T, seed json.RawMessage) map[string]any {
	t.Helper()
	m := map[string]any{}
	base := `{"apiVersion":"kairon.zyvor.dev/v1","kind":"Machine",
		"metadata":{"name":"web","namespace":"team-a","creationTimestamp":"2030-01-01T00:00:00Z","finalizers":["kairon.zyvor.dev/runtime-cleanup"]},
		"spec":{"nodeName":"node1","image":{"path":"/i"},"resources":{"cpu":"2","memory":"2Gi"},"guestAgent":{"enabled":true},"powerState":"Running"},
		"status":{"phase":"Running","nodeName":"node1","runtimeID":"rt1"}}`
	if err := json.Unmarshal([]byte(base), &m); err != nil {
		t.Fatal(err)
	}
	if len(seed) > 0 {
		over := map[string]any{}
		if err := json.Unmarshal(seed, &over); err != nil {
			t.Fatal(err)
		}
		mergeObject(m, over)
	}
	return m
}

// shellWords splits a command line into the words a POSIX shell would pass,
// without running anything. It fails on any unquoted character a shell would
// act on, so a value the dashboard forgot to quote shows up here.
func shellWords(command string) ([]string, bool) {
	var words []string
	var word strings.Builder
	in := false
	for i := 0; i < len(command); i++ {
		switch c := command[i]; {
		case c == ' ':
			if in {
				words = append(words, word.String())
				word.Reset()
				in = false
			}
		case c == '\'':
			end := strings.IndexByte(command[i+1:], '\'')
			if end < 0 {
				return nil, false
			}
			word.WriteString(command[i+1 : i+1+end])
			i += end + 1
			in = true
		case c == '\\' && i+1 < len(command) && command[i+1] == '\'':
			word.WriteByte('\'')
			i++
			in = true
		case strings.IndexByte("\"\\$`;&|<>()*?[]{}#!\n\t", c) >= 0, !in && (c == '~' || c == '='):
			return nil, false
		default:
			word.WriteByte(c)
			in = true
		}
	}
	if in {
		words = append(words, word.String())
	}
	return words, true
}

func TestShellWords(t *testing.T) {
	got, ok := shellWords(`a 'b c' 'it'\''s' --x=1`)
	if !ok || !reflect.DeepEqual(got, []string{"a", "b c", "it's", "--x=1"}) {
		t.Fatalf("got %q %v", got, ok)
	}
	for _, bad := range []string{`a;b`, `a $(x)`, `a "b"`, `a 'b`, `=a`, `a|b`} {
		if _, ok := shellWords(bad); ok {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// kubectlWrite is the request the two kubectl forms used by the dashboard send.
func kubectlWrite(t *testing.T, args []string) string {
	t.Helper()
	if len(args) < 5 || args[3] != "-n" {
		t.Fatalf("unsupported kubectl command %q", args)
	}
	path := "PATCH /apis/kairon.zyvor.dev/v1/namespaces/" + args[4] + "/machines/" + args[2]
	switch args[0] {
	case "annotate":
		annotations := map[string]any{}
		for _, a := range args[5:] {
			if k, v, ok := strings.Cut(a, "="); ok {
				annotations[k] = v
			} else if k, ok := strings.CutSuffix(a, "-"); ok {
				annotations[k] = nil
			}
		}
		raw, _ := json.Marshal(map[string]any{"metadata": map[string]any{"annotations": annotations}})
		return path + " " + normalizeWrite(raw)
	case "patch":
		return path + " " + normalizeWrite([]byte(args[len(args)-1]))
	}
	t.Fatalf("unsupported kubectl command %q", args)
	return ""
}

func TestDashboardCommandsMatchTheAPI(t *testing.T) {
	raw, err := os.ReadFile("../../web/src/lib/commands.fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []commandCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			ns := c.NS
			if ns == "" {
				ns = "team-a"
			}

			// The button.
			var viaUI []string
			if c.Relay {
				viaUI = []string{c.Method + " " + c.Path + " " + normalizeWrite(c.Body)}
			} else {
				rec := &recorder{machine: seedMachine(t, c.Seed), mig: c.Migration}
				api := httptest.NewServer(rec)
				defer api.Close()
				kc, err := kube.New(api.URL, "", "", false)
				if err != nil {
					t.Fatal(err)
				}
				h := (&Server{
					Kube: kc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
					Users:         []User{{Username: "root", PasswordHash: hashFor(t, "correct-horse"), IsAdmin: true}},
					SessionSecret: []byte("test-session-secret"),
				}).Handler()
				req := httptest.NewRequest(c.Method, c.Path+"?namespace="+ns, strings.NewReader(string(c.Body)))
				req.Header.Set("Authorization", "Bearer "+loginToken(t, h, "root", "correct-horse"))
				rr := httptest.NewRecorder()
				h.ServeHTTP(rr, req)
				if rr.Code >= 300 {
					t.Fatalf("API %s %s: %d %s", c.Method, c.Path, rr.Code, rr.Body)
				}
				viaUI = rec.writes
			}

			// The command.
			args, ok := shellWords(c.Command)
			manifest, isManifest := strings.CutPrefix(c.Command, "kubectl create -f - <<'EOF'\n")
			if isManifest {
				// A quoted heredoc: the shell expands nothing inside it.
				args, ok = []string{"manifest", strings.TrimSuffix(manifest, "\nEOF")}, true
			}
			if !ok {
				t.Fatalf("command %q has something unquoted", c.Command)
			}
			var viaCLI []string
			switch args[0] {
			case "manifest":
				for i := range viaUI {
					viaUI[i] = withoutEmpty(t, viaUI[i])
				}
				viaCLI = []string{"POST /apis/kairon.zyvor.dev/v1/namespaces/" + ns + "/machines " + normalizeWrite([]byte(args[1]))}
			case "kubectl":
				viaCLI = []string{kubectlWrite(t, args[1:])}
			case "kaironctl":
				cli := &recorder{machine: seedMachine(t, c.Seed), mig: c.Migration}
				if c.Path == "/api/v1/migrations" {
					// kaironctl refuses to move cold a disk only its node holds.
					mergeObject(cli.machine, map[string]any{"spec": map[string]any{"image": map[string]any{"onStop": model.DiskOnStopDiscard}}})
				}
				var relayed []string
				var mu sync.Mutex
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if strings.HasPrefix(r.URL.Path, "/api/v1/machines/") {
						body, _ := io.ReadAll(r.Body)
						mu.Lock()
						relayed = append(relayed, r.Method+" "+r.URL.EscapedPath()+" "+normalizeWrite(body))
						mu.Unlock()
						_, _ = w.Write([]byte("{}"))
						return
					}
					cli.ServeHTTP(w, r)
				}))
				defer srv.Close()
				t.Setenv("KAIRON_KUBE_URL", srv.URL)
				t.Setenv("KAIRON_KUBE_TOKEN", "")
				t.Setenv("KAIRON_KUBE_CA", "")
				t.Setenv("KUBECONFIG", "/nonexistent")
				t.Setenv("KAIRON_UI_URL", srv.URL)
				t.Setenv("KAIRON_UI_TOKEN", "")
				t.Setenv("KAIRON_RBAC_ACTIONS", "")
				argv := args[1:]
				// Confirmations need a terminal, which a test has not got.
				if c.Yes {
					argv = append(argv, "--yes")
				}
				if code := kaironctl.Run(argv, "test"); code != 0 {
					t.Fatalf("%q exited %d", c.Command, code)
				}
				viaCLI = slices.Concat(cli.writes, relayed)
			default:
				t.Fatalf("unknown program in %q", c.Command)
			}
			if len(viaUI) == 0 || !reflect.DeepEqual(viaUI, viaCLI) {
				t.Errorf("command %q\n button: %s\n command: %s", c.Command, strings.Join(viaUI, "\n         "), strings.Join(viaCLI, "\n          "))
			}
		})
	}
}
