// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/zyvorai/kairon/internal/fluxvm"
	"github.com/zyvorai/kairon/internal/migration"
)

type orderedSource struct {
	fakeSourceMigrator
	order    *[]string
	abortErr error
}

func (s *orderedSource) Abort(context.Context, migration.Session, string) error {
	*s.order = append(*s.order, "source-abort")
	return s.abortErr
}

type orderedPeer struct {
	fakePeerDestination
	order *[]string
}

func (p *orderedPeer) Abort(context.Context, migration.Session) error {
	*p.order = append(*p.order, "destination-abort")
	return p.abortErr
}

func TestStopTransferNeverResumesTheSourceBeforeTheDestinationIsGone(t *testing.T) {
	for _, tc := range []struct {
		name     string
		abortErr error
		sourceEr error
		want     string
	}{
		{"both succeed", nil, nil, "destination-abort source-abort resume"},
		{"destination not confirmed", errors.New("unreachable"), nil, "destination-abort"},
		{"source cancel fails", nil, errors.New("busy"), "destination-abort source-abort"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var order []string
			peer := &orderedPeer{order: &order}
			peer.abortErr = tc.abortErr
			store := migration.NewFileStore(t.TempDir())
			if err := store.Put(migration.Session{ID: "s1", Namespace: "prod", Machine: "db", SourceNode: "a", TargetNode: "b", Phase: "Prepared"}); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewServer((&migration.Server{Store: store, Driver: peer}).Handler())
			defer server.Close()
			flux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/vms/vm-1/resume" {
					order = append(order, "resume")
				}
				_, _ = w.Write([]byte(`{}`))
			}))
			defer flux.Close()
			fc := fluxvm.New(flux.URL, "")
			fc.HTTP = flux.Client()
			a := &Agent{Flux: fc, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				MigrationPeer: migration.NewClient(server.Client()), SourceMigrator: &orderedSource{order: &order, abortErr: tc.sourceEr}}
			err := a.stopTransfer(context.Background(), server.URL, migration.Session{ID: "s1", RuntimeID: "vm-1"}, "x1")
			if (err != nil) != (tc.abortErr != nil || tc.sourceEr != nil) {
				t.Fatalf("err = %v", err)
			}
			if got := strings.Join(order, " "); got != tc.want {
				t.Fatalf("order = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPrecopyDeadline(t *testing.T) {
	over := func(a *Agent, gib uint64, elapsed time.Duration) bool {
		abort, _ := a.precopyDeadlineExceeded(migration.TransferStatus{RAMTotal: gib << 30, TotalTimeMs: uint64(elapsed.Milliseconds())})
		return abort
	}
	def := &Agent{}
	if over(def, 1, 9*time.Minute) || !over(def, 1, 10*time.Minute) {
		t.Error("a small guest gets the 10 minute floor")
	}
	if over(def, 16, 31*time.Minute) || !over(def, 16, 32*time.Minute) {
		t.Error("a large guest gets 2 minutes per GiB")
	}
	if over(&Agent{PrecopyTimeout: -1}, 1, 100*time.Hour) {
		t.Error("a negative timeout never gives up")
	}
	if !over(&Agent{PrecopyTimeout: time.Second}, 64, 2*time.Second) {
		t.Error("an explicit timeout wins")
	}
}
