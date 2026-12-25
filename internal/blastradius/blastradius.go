// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Package blastradius says what an action on a Machine, a node or a snapshot
// would affect, for kaironctl and the dashboard. It only reads, and only says
// what it read: a read that fails is listed in Report.Unchecked, never taken
// to mean that nothing is affected.
package blastradius

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/zyvorai/kairon/internal/kube"
)

// Action is what is about to be done.
type Action string

const (
	Stop           Action = "stop"
	Halt           Action = "halt"
	Restart        Action = "restart"
	Delete         Action = "delete"
	Evacuate       Action = "evacuate"
	DeleteSnapshot Action = "delete-snapshot"
)

// MachineAction reports whether a is one Machine accepts.
func MachineAction(a Action) bool {
	return a == Stop || a == Halt || a == Restart || a == Delete
}

// What happens to an affected object.
const (
	Lost        = "lost"
	Deleted     = "deleted"
	Kept        = "kept"
	Recreated   = "recreated"
	Interrupted = "interrupted"
	Changes     = "changes"
	Held        = "held"
	Unknown     = "unknown"
	Note        = "note"
)

// Item is one affected object.
type Item struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Effect string `json:"effect"`
	Detail string `json:"detail"`
}

// Unchecked is something that could not be read.
type Unchecked struct {
	What   string `json:"what"`
	Reason string `json:"reason"`
}

// Report is the preview of one action.
type Report struct {
	Action Action `json:"action"`
	Target string `json:"target"`
	Items  []Item `json:"items"`
	// Checked names what was read, so that an empty Items is not read as more
	// than it is.
	Checked   []string    `json:"checked"`
	Unchecked []Unchecked `json:"unchecked"`
}

// Options limits what a Report may name.
type Options struct {
	// Visible reports whether the caller may be told the names of objects in a
	// namespace. Nil means every namespace.
	Visible func(namespace string) bool
}

func (o Options) visible(ns string) bool { return o.Visible == nil || o.Visible(ns) }

func newReport(a Action, target string) *Report {
	return &Report{Action: a, Target: target, Items: []Item{}, Checked: []string{}, Unchecked: []Unchecked{}}
}

func (r *Report) add(kind, name, effect, detail string) {
	r.Items = append(r.Items, Item{Kind: kind, Name: name, Effect: effect, Detail: detail})
}

func (r *Report) checked(what string) {
	if !slices.Contains(r.Checked, what) {
		r.Checked = append(r.Checked, what)
	}
}

func (r *Report) unchecked(what string, err error) {
	reason := err.Error()
	switch {
	case kube.IsForbidden(err):
		reason = "forbidden"
	case kube.IsNotFound(err):
		reason = "not found"
	}
	u := Unchecked{What: what, Reason: reason}
	if !slices.Contains(r.Unchecked, u) {
		r.Unchecked = append(r.Unchecked, u)
	}
}

// read records the outcome of one read and reports whether it can be used.
func (r *Report) read(what string, err error) bool {
	if err != nil {
		r.unchecked(what, err)
		return false
	}
	r.checked(what)
	return true
}

// readCRD is read for a list of a Kairon kind, where not found means the CRD
// is not installed, so there are none.
func (r *Report) readCRD(what string, err error) bool {
	if kube.IsNotFound(err) {
		err = nil
	}
	return r.read(what, err)
}

// Write prints r as text.
func (r *Report) Write(w io.Writer) {
	_, _ = fmt.Fprintf(w, "What %s %s would affect:\n", r.Action, r.Target)
	for _, i := range r.Items {
		name := i.Kind
		if i.Name != "" {
			name += "/" + i.Name
		}
		_, _ = fmt.Fprintf(w, "  %-11s %s: %s\n", i.Effect, name, i.Detail)
	}
	if len(r.Items) == 0 && len(r.Checked) > 0 {
		_, _ = fmt.Fprintf(w, "  nothing found in what was checked\n")
	}
	if len(r.Checked) > 0 {
		_, _ = fmt.Fprintf(w, "  checked: %s\n", strings.Join(r.Checked, ", "))
	}
	for _, u := range r.Unchecked {
		_, _ = fmt.Fprintf(w, "  COULD NOT CHECK %s: %s\n", u.What, u.Reason)
	}
}
