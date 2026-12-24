// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

//go:build e2emigration

// Real QEMU live migration between two FluxVM instances on one Linux host,
// driven by the agent's own migration reconciler, the peer server and two
// kairon-migration-adapter-fluxvm processes. The "network" is a TCP proxy in
// this test that limits the migration stream's rate and can cut it. See
// test/migration/README.md for how to run it and what it cannot show.
package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/migration"
	"github.com/zyvorai/kairon/internal/model"
)

const (
	guestMiB = 512
	loadMiB  = 200
	linkMbps = 400 // about 48 MiB/s
)

func e2eEnv(t *testing.T, name string) string {
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("$%s is not set", name)
	}
	return v
}

// --- the link ---

// link forwards the migration stream at a bounded rate. All channels of one
// migration share the budget, as they share a wire.
type link struct {
	mu    sync.Mutex
	free  time.Time
	conns []net.Conn
	down  bool
}

func (l *link) forward(t *testing.T, endpoint string) string {
	target := strings.TrimPrefix(endpoint, "tcp:")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			in, err := ln.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			l.mu.Lock()
			l.conns = append(l.conns, in, out)
			down := l.down
			l.mu.Unlock()
			if down {
				_ = in.Close()
				_ = out.Close()
				continue
			}
			go func() { l.copy(out, in); _ = out.Close(); _ = in.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = out.Close(); _ = in.Close() }()
		}
	}()
	return "tcp:" + ln.Addr().String()
}

func (l *link) copy(dst, src net.Conn) {
	buf := make([]byte, 64<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			l.mu.Lock()
			// A little credit, so late wake-ups do not lower the rate.
			if floor := time.Now().Add(-20 * time.Millisecond); l.free.Before(floor) {
				l.free = floor
			}
			l.free = l.free.Add(time.Duration(n) * 8 * time.Microsecond / linkMbps)
			wait := time.Until(l.free)
			l.mu.Unlock()
			time.Sleep(wait)
			if _, err := dst.Write(buf[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (l *link) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.down = true
	for _, c := range l.conns {
		_ = c.Close()
	}
}

// linkedSource is the real source adapter with the link put in its path.
type linkedSource struct {
	migration.SourceAdapter
	t    *testing.T
	link *link
}

func (s linkedSource) Start(ctx context.Context, req migration.SourceRequest) (migration.TransferStatus, error) {
	req.Endpoint = s.link.forward(s.t, req.Endpoint)
	return s.SourceAdapter.Start(ctx, req)
}

// --- the two hosts ---

type e2eHost struct {
	name, fluxURL, stateDir string
	flux                    *fluxvm.Client
	socket                  string
	adapter                 *exec.Cmd
	peer                    *httptest.Server
}

func (h *e2eHost) startAdapter(t *testing.T) {
	cmd := exec.Command(e2eEnv(t, "E2E_ADAPTER"), "-socket", h.socket, "-fluxvm-url", h.fluxURL, "-advertise-host", "127.0.0.1")
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h.adapter = cmd
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := net.Dial("unix", h.socket)
		if err == nil {
			_ = c.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("adapter %s did not listen: %v", h.name, err)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (h *e2eHost) stopAdapter() {
	if h.adapter != nil {
		_ = h.adapter.Process.Kill()
		_, _ = h.adapter.Process.Wait()
		h.adapter = nil
	}
}

func (h *e2eHost) request(t *testing.T, method, path string, body any) (int, []byte) {
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, h.fluxURL+path, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("%s %s %s: %v", h.name, method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, data
}

type vmInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
}

func (h *e2eHost) vms(t *testing.T) []vmInfo {
	code, data := h.request(t, http.MethodGet, "/v1/vms", nil)
	var out struct {
		Items []vmInfo `json:"items"`
	}
	if code != http.StatusOK || json.Unmarshal(data, &out) != nil {
		t.Fatalf("%s list: %d %s", h.name, code, data)
	}
	return out.Items
}

// --- consoles ---

var beatLine = regexp.MustCompile(`^B ([0-9a-f]+) (\d+) (\d+)\r?$`)

type console struct {
	boot             string
	first, last, bad uint64
	beats            int
}

// consoles follows every VM console on both hosts, holding the file open so
// that output survives the VM's removal.
type consoles struct {
	mu   sync.Mutex
	logs map[string]*console // by runtime id
}

func (c *consoles) follow(ctx context.Context, stateDirs ...string) {
	for ctx.Err() == nil {
		for _, dir := range stateDirs {
			matches, _ := filepath.Glob(filepath.Join(dir, "instances", "*", "console.log"))
			for _, m := range matches {
				id := filepath.Base(filepath.Dir(m))
				c.mu.Lock()
				_, seen := c.logs[id]
				if !seen {
					c.logs[id] = &console{}
				}
				c.mu.Unlock()
				if !seen {
					if f, err := os.Open(m); err == nil {
						go c.tail(ctx, id, f)
					}
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (c *consoles) tail(ctx context.Context, id string, f *os.File) {
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	partial := ""
	for ctx.Err() == nil {
		s, err := r.ReadString('\n')
		partial += s
		if err != nil {
			time.Sleep(50 * time.Millisecond)
			continue
		}
		m := beatLine.FindStringSubmatch(strings.TrimSuffix(partial, "\n"))
		partial = ""
		if m == nil {
			continue
		}
		n, _ := strconv.ParseUint(m[2], 10, 64)
		bad, _ := strconv.ParseUint(m[3], 10, 64)
		c.mu.Lock()
		l := c.logs[id]
		if l.beats == 0 {
			l.boot, l.first = m[1], n
		}
		l.beats, l.last, l.bad = l.beats+1, max(l.last, n), bad
		c.mu.Unlock()
	}
}

func (c *consoles) get(id string) console {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l := c.logs[id]; l != nil {
		return *l
	}
	return console{}
}

// elsewhere counts the beats of one guest seen on consoles other than id's.
func (c *consoles) elsewhere(id string) (n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mine := c.logs[id]
	for other, l := range c.logs {
		if other != id && mine != nil && l.boot == mine.boot {
			n += l.beats
		}
	}
	return n
}

// forked reports two consoles that ran the same stretch of one guest's life.
func (c *consoles) forked() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for a, x := range c.logs {
		for b, y := range c.logs {
			if a < b && x.beats > 0 && y.beats > 0 && x.boot == y.boot {
				if lo, hi := max(x.first, y.first), min(x.last, y.last); hi > lo+1 {
					return fmt.Sprintf("%s and %s both ran beats %d..%d", a, b, lo, hi)
				}
			}
		}
	}
	return ""
}

// --- the world ---

type world struct {
	t        *testing.T
	hosts    [2]*e2eHost
	at       int // host the guest is on
	runtime  string
	consoles *consoles
	machine  model.Machine
	seq      int

	mu     sync.Mutex
	status model.MachineMigrationStatus
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, consoles: &consoles{logs: map[string]*console{}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for i, n := range []string{"A", "B"} {
		h := &e2eHost{name: "node-" + strings.ToLower(n), fluxURL: e2eEnv(t, "E2E_FLUXVM_"+n), stateDir: e2eEnv(t, "E2E_STATE_"+n)}
		h.flux = fluxvm.New(h.fluxURL, "")
		h.socket = filepath.Join(t.TempDir(), "a.sock")
		h.startAdapter(t)
		t.Cleanup(h.stopAdapter)
		h.peer = httptest.NewServer((&migration.Server{
			NodeName: h.name, Store: migration.NewFileStore(t.TempDir()),
			Driver: migration.NetworkAwareDestination{Inner: migration.NewAdapter(h.socket), Flux: h.flux},
		}).Handler())
		t.Cleanup(h.peer.Close)
		w.hosts[i] = h
	}
	go w.consoles.follow(ctx, w.hosts[0].stateDir, w.hosts[1].stateDir)
	return w
}

// boot creates a guest on host A that rewrites its working set at rate MiB/s.
func (w *world) boot(rate int) {
	t := w.t
	w.at = 0
	for _, h := range w.hosts {
		for _, vm := range h.vms(t) {
			h.request(t, http.MethodDelete, "/v1/vms/"+vm.ID, nil)
		}
	}
	w.seq++
	w.machine = model.Machine{
		Metadata: model.ObjectMeta{Name: fmt.Sprintf("g%d", w.seq), Namespace: "e2e"},
		Spec:     model.MachineSpec{Runtime: model.RuntimeSpec{Backend: "qemu"}, PowerState: "Running"},
	}
	dir := e2eEnv(t, "E2E_DIR")
	disk := filepath.Join(dir, w.machine.Metadata.Name+".raw")
	f, err := os.Create(disk)
	if err != nil {
		t.Fatal(err)
	}
	_ = f.Truncate(64 << 20)
	_ = f.Close()
	t.Cleanup(func() { _ = os.Remove(disk) })
	code, data := w.hosts[0].request(t, http.MethodPost, "/v1/vms", map[string]any{
		"name": w.machine.RuntimeName(), "backend": "qemu", "image": disk, "storage": "shared",
		"vcpus": 1, "memory_mib": guestMiB, "network": map[string]any{"mode": "user"},
		"kernel": e2eEnv(t, "E2E_KERNEL"), "initrd": e2eEnv(t, "E2E_INITRD"),
		"kernel_args": fmt.Sprintf("console=ttyS0 quiet panic=-1 kairon.mib=%d kairon.rate=%d", loadMiB, rate),
	})
	var vm vmInfo
	if code/100 != 2 || json.Unmarshal(data, &vm) != nil || vm.ID == "" {
		t.Fatalf("create: %d %s", code, data)
	}
	w.runtime = vm.ID
	t.Cleanup(func() {
		for _, h := range w.hosts {
			for _, v := range h.vms(t) {
				h.request(t, http.MethodDelete, "/v1/vms/"+v.ID, nil)
			}
		}
	})
	w.waitBeats(vm.ID, 0, 90*time.Second)
}

// waitBeats waits until the runtime's console has advanced past after.
func (w *world) waitBeats(id string, after uint64, timeout time.Duration) {
	deadline := time.Now().Add(timeout)
	for w.consoles.get(id).last <= after+5 {
		if time.Now().After(deadline) {
			w.t.Fatalf("guest %s is not running (beat %d)", id, w.consoles.get(id).last)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// run is one migration from the guest's host to the other.
type run struct {
	w      *world
	item   model.MachineMigration
	agent  *Agent
	link   *link
	source migration.SourceAdapter
	from   *e2eHost
	to     *e2eHost
}

func (w *world) migration(spec model.MachineMigrationSpec) *run {
	t := w.t
	from, to := w.hosts[w.at], w.hosts[1-w.at]
	w.seq++
	spec.MachineName, spec.Strategy = w.machine.Metadata.Name, "live"
	r := &run{w: w, from: from, to: to, link: &link{}, item: model.MachineMigration{
		Metadata: model.ObjectMeta{Name: fmt.Sprintf("m%d", w.seq), Namespace: "e2e", UID: fmt.Sprintf("uid-%d-%d", w.seq, time.Now().UnixNano())},
		Spec:     spec,
	}}
	w.status = model.MachineMigrationStatus{Phase: "Starting", EffectiveStrategy: "live", SourceNode: from.name, TargetNode: to.name}
	machine := w.machine
	machine.Spec.NodeName = from.name
	machine.Status = model.MachineStatus{NodeName: from.name, RuntimeID: w.runtime, Phase: "Running"}
	api := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == http.MethodGet && strings.HasSuffix(req.URL.Path, "/machines/"+machine.Metadata.Name):
			_ = json.NewEncoder(rw).Encode(machine)
		case req.Method == http.MethodPatch && strings.HasSuffix(req.URL.Path, "/status"):
			w.mu.Lock()
			defer w.mu.Unlock()
			if err := json.NewDecoder(req.Body).Decode(&struct {
				Status *model.MachineMigrationStatus `json:"status"`
			}{&w.status}); err != nil {
				http.Error(rw, err.Error(), http.StatusBadRequest)
			}
		default:
			http.NotFound(rw, req)
		}
	}))
	t.Cleanup(api.Close)
	kc, err := kube.New(api.URL, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	r.source = migration.SourceAdapter{Adapter: migration.NewAdapter(from.socket)}
	r.agent = &Agent{
		NodeName: from.name, Kube: kc, Flux: from.flux, DefaultBackend: "qemu",
		MigrationPeer:    migration.NewClient(&http.Client{Timeout: migration.PeerTimeout}),
		SourceMigrator:   linkedSource{SourceAdapter: r.source, t: t, link: r.link},
		MigrationPeerURL: func(context.Context, string) (string, error) { return to.peer.URL, nil },
		Log:              slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	return r
}

func (r *run) status() model.MachineMigrationStatus {
	r.w.mu.Lock()
	defer r.w.mu.Unlock()
	return r.w.status
}

// step is one reconcile tick.
func (r *run) step() {
	item := r.item
	item.Status = r.status()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := r.agent.reconcileMigration(ctx, item); err != nil {
		r.w.t.Logf("reconcile: %v", err)
	}
}

// drive reconciles until the migration leaves Starting and Running. during is
// called after each tick.
func (r *run) drive(timeout time.Duration, during func(model.MachineMigrationStatus)) model.MachineMigrationStatus {
	deadline := time.Now().Add(timeout)
	for {
		r.step()
		s := r.status()
		if s.Phase != "Starting" && s.Phase != "Running" {
			r.w.t.Logf("%s: %s after %d ms, downtime %d ms: %s", r.item.Metadata.Name, s.Phase, s.TotalTimeMs, s.DowntimeMs, s.Message)
			return s
		}
		if during != nil {
			during(s)
		}
		if time.Now().After(deadline) {
			r.w.t.Fatalf("migration still %s after %s: %s %+v", s.Phase, timeout, s.Message, s.Progress)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// succeeded asserts the guest moved: one copy, on the other host, not rebooted,
// with its memory intact.
func (r *run) succeeded(s model.MachineMigrationStatus) {
	t, w := r.w.t, r.w
	if s.Phase != "Cutover" {
		t.Fatalf("phase %s: %s", s.Phase, s.Message)
	}
	before := w.consoles.get(w.runtime)
	there := r.to.vms(t)
	if len(there) != 1 || !strings.EqualFold(there[0].Status, "running") {
		t.Fatalf("destination VMs: %+v", there)
	}
	if left := r.from.vms(t); len(left) != 0 {
		t.Fatalf("source still has %+v", left)
	}
	w.waitBeats(there[0].ID, before.last, 30*time.Second)
	after := w.consoles.get(there[0].ID)
	if after.boot != before.boot || after.bad != 0 {
		t.Fatalf("guest rebooted or lost memory: before %+v after %+v", before, after)
	}
	if f := w.consoles.forked(); f != "" {
		t.Fatal(f)
	}
	w.runtime, w.at = there[0].ID, 1-w.at
}

// failedCleanly asserts the guest never left: still running where it was and
// nothing on the other host.
func (r *run) failedCleanly(s model.MachineMigrationStatus, phase string) {
	t, w := r.w.t, r.w
	if s.Phase != phase {
		t.Fatalf("phase %s, want %s: %s", s.Phase, phase, s.Message)
	}
	here := r.from.vms(t)
	if len(here) != 1 || here[0].ID != w.runtime {
		t.Fatalf("source VMs: %+v", here)
	}
	w.waitBeats(w.runtime, w.consoles.get(w.runtime).last, 30*time.Second)
	if there := r.to.vms(t); len(there) != 0 {
		t.Fatalf("destination still has %+v", there)
	}
	if c := w.consoles.get(w.runtime); c.bad != 0 {
		t.Fatalf("guest memory errors: %+v", c)
	}
	if f := w.consoles.forked(); f != "" {
		t.Fatal(f)
	}
}

func TestLiveMigrationE2E(t *testing.T) {
	w := newWorld(t)
	hops, err := strconv.Atoi(os.Getenv("E2E_HOPS"))
	if err != nil {
		hops = 10
	}

	t.Run("repeated plain pre-copy", func(t *testing.T) {
		w.t = t
		w.boot(2)
		for i := range hops {
			r := w.migration(model.MachineMigrationSpec{})
			r.succeeded(r.drive(2*time.Minute, nil))
			if t.Failed() {
				t.Fatalf("hop %d", i)
			}
		}
	})

	t.Run("plain pre-copy that cannot converge fails and leaves the source", func(t *testing.T) {
		w.t = t
		w.boot(150)
		for range 2 {
			r := w.migration(model.MachineMigrationSpec{})
			r.agent.PrecopyTimeout = 30 * time.Second
			s := r.drive(2*time.Minute, nil)
			r.failedCleanly(s, "Failed")
			if !strings.Contains(s.Message, "did not converge") {
				t.Fatalf("message %q", s.Message)
			}
		}
	})

	t.Run("adaptive auto-converge", func(t *testing.T) {
		w.t = t
		w.boot(150)
		for range 2 {
			r := w.migration(model.MachineMigrationSpec{MaxDowntimeMs: 500, Adaptive: &model.MachineMigrationAdaptiveSpec{
				AutoConverge: &model.MigrationAutoConverge{Enabled: true}, ProgressTimeout: "8s", CompletionTimeoutPerGiB: "4m",
			}})
			var throttle uint64
			s := r.drive(5*time.Minute, func(s model.MachineMigrationStatus) {
				if s.Progress != nil {
					throttle = max(throttle, s.Progress.CPUThrottlePct)
				}
			})
			r.succeeded(s)
			if throttle < 20 {
				t.Fatalf("converged without throttling (%d%%): the load did not exceed the link", throttle)
			}
		}
	})

	t.Run("adaptive post-copy", func(t *testing.T) {
		w.t = t
		w.boot(150)
		for range 2 {
			r := w.migration(model.MachineMigrationSpec{Adaptive: &model.MachineMigrationAdaptiveSpec{
				PostCopy: &model.MigrationPostCopy{Enabled: true, TriggerAfter: "10s"}, CompletionTimeoutPerGiB: "4m",
			}})
			s := r.drive(3*time.Minute, nil)
			r.succeeded(s)
			if s.Adaptive == nil || !s.Adaptive.PostCopyStarted {
				t.Fatalf("did not switch to post-copy: %+v", s.Adaptive)
			}
		}
	})

	t.Run("adaptive with no remedy gives up at the deadline", func(t *testing.T) {
		w.t = t
		w.boot(150)
		r := w.migration(model.MachineMigrationSpec{Adaptive: &model.MachineMigrationAdaptiveSpec{CompletionTimeoutPerGiB: "30s", ProgressTimeout: "8s"}})
		r.failedCleanly(r.drive(2*time.Minute, nil), "Failed")
	})

	running := func(r *run) {
		for range 60 {
			r.step()
			if s := r.status(); s.Phase == "Running" && s.RAMTransferred > 32<<20 {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		r.w.t.Fatalf("transfer did not get going: %+v", r.status())
	}

	t.Run("cancel mid-transfer", func(t *testing.T) {
		w.t = t
		w.boot(150)
		r := w.migration(model.MachineMigrationSpec{})
		running(r)
		r.item.Spec.Cancel = true
		r.failedCleanly(r.drive(time.Minute, nil), "Cancelled")
		// The guest can still be moved after all of that.
		w.boot(2)
		again := w.migration(model.MachineMigrationSpec{})
		again.succeeded(again.drive(2*time.Minute, nil))
	})

	t.Run("link lost mid-transfer", func(t *testing.T) {
		w.t = t
		w.boot(150)
		r := w.migration(model.MachineMigrationSpec{})
		running(r)
		r.link.cut()
		r.failedCleanly(r.drive(time.Minute, nil), "Failed")
	})

	t.Run("cancel after the transfer completed finishes the migration", func(t *testing.T) {
		w.t = t
		w.boot(2)
		r := w.migration(model.MachineMigrationSpec{})
		r.step() // Starting: prepare and start
		session := migration.Session{ID: r.status().SessionID}
		deadline := time.Now().Add(2 * time.Minute)
		for r.status().Phase == "Running" {
			// Ask the adapter directly: the agent has not noticed yet.
			ts, err := r.source.Status(context.Background(), session, r.status().TransferID)
			if err != nil {
				t.Fatal(err)
			}
			if ts.Phase == "completed" {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("not completed: %+v", ts)
			}
			time.Sleep(200 * time.Millisecond)
		}
		// Nobody has committed yet. A receiver that started the guest by
		// itself is running it while the source can still be resumed.
		time.Sleep(3 * time.Second)
		ran := w.consoles.elsewhere(w.runtime)
		t.Logf("beats on the destination before commit: %d", ran)
		if os.Getenv("E2E_PAUSED_RECEIVER") != "" && ran != 0 {
			t.Fatalf("the destination ran the guest before commit (%d beats)", ran)
		}
		r.item.Spec.Cancel = true
		r.succeeded(r.drive(time.Minute, nil))
	})

	t.Run("adapters restarted mid-transfer", func(t *testing.T) {
		w.t = t
		w.boot(20)
		r := w.migration(model.MachineMigrationSpec{})
		running(r)
		for _, h := range w.hosts {
			h.stopAdapter()
			h.startAdapter(t)
		}
		r.succeeded(r.drive(2*time.Minute, nil))
	})
}
