// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"fmt"
	"io"

	"github.com/zyvorai/kairon/internal/blastradius"
	"github.com/zyvorai/kairon/internal/kube"
)

// previewMachine prints what action on a Machine would affect. It never
// fails the command: what it cannot read, it says it could not check.
func previewMachine(ctx context.Context, kc *kube.Client, w io.Writer, ns, name string, action blastradius.Action) {
	m, err := kc.GetMachine(ctx, ns, name)
	if err != nil {
		_, _ = fmt.Fprintf(w, "COULD NOT CHECK what %s machine/%s would affect: %v\n", action, name, friendlyError(err))
		return
	}
	blastradius.Machine(ctx, kc, m, action, blastradius.Options{}).Write(w)
}

func previewSnapshot(ctx context.Context, kc *kube.Client, w io.Writer, ns, name string) {
	s, err := kc.GetMachineSnapshot(ctx, ns, name)
	if err != nil {
		_, _ = fmt.Fprintf(w, "COULD NOT CHECK what deleting snapshot/%s would affect: %v\n", name, friendlyError(err))
		return
	}
	blastradius.Snapshot(ctx, kc, s).Write(w)
}

func previewEvacuation(ctx context.Context, kc *kube.Client, w io.Writer, node string) {
	// Options is zero: the CLI sees whatever the caller's credentials read.
	r, _ := blastradius.PreviewEvacuation(ctx, kc, node, blastradius.Options{})
	r.Write(w)
}
