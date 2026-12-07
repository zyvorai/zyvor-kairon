// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package controller

import (
	"sync"

	"github.com/zyvorai/kairon/internal/model"
)

// invalidSpecs remembers which objects were last reported as unreadable, so
// a malformed MachineQuota or MachineDisruptionBudget is logged once per
// change instead of once per tick.
type invalidSpecs struct {
	mu   sync.Mutex
	seen map[string]string
}

// note records the current verdict for key ("kind ns/name") and reports
// whether it differs from the previous one. An empty msg means valid.
func (s *invalidSpecs) note(key, msg string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.seen == nil {
		s.seen = map[string]string{}
	}
	prev := s.seen[key]
	if msg == "" {
		delete(s.seen, key)
	} else {
		s.seen[key] = msg
	}
	return prev != msg
}

// validCondition builds the Valid condition for an object whose spec check
// returned err, keeping the previous transition time when nothing changed.
func validCondition(prev []model.Condition, err error) []model.Condition {
	cond := model.Condition{Type: model.ConditionValid, Status: "True", Reason: "SpecValid"}
	if err != nil {
		cond.Status, cond.Reason, cond.Message = "False", "InvalidSpec", err.Error()
	}
	return model.SetCondition(prev, cond)
}

// reportSpecVerdict logs a changed verdict once and emits the same message as
// the object's Valid condition (set by the caller).
func (c *Controller) reportSpecVerdict(kind, ns, name string, err error) {
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	if c.invalid.note(kind+" "+ns+"/"+name, msg) && err != nil {
		c.Log.Error(kind+" ignored: its spec cannot be read; other objects are unaffected", "namespace", ns, "name", name, "error", err)
	}
}
