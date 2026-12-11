// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package fluxvm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// forkTimeout bounds POST /v1/vms/{id}/fork. FluxVM writes a memory snapshot of the running parent
// before it starts any child, which takes tens of seconds for a guest with a gigabyte of RAM, not
// the default 20s. A client that gives up first makes FluxVM roll the whole fork back.
const forkTimeout = 10 * time.Minute

// Fork starts count children of running VM id from one memory snapshot
// (POST /v1/vms/{id}/fork). Children are named "{namePrefix}-{n}", n from
// 1. FluxVM only forks flux-vm backend VMs whose network is none, user, or
// a per-VM-netns tap, and creates either every child or none. identity is
// FluxVM's fork identity mode (unique, best-effort, preserve); empty omits it
// so FluxVM applies its default, unique.
func (c *Client) Fork(ctx context.Context, id string, count int, namePrefix, identity string) ([]Record, error) {
	body := map[string]any{"count": count}
	if namePrefix != "" {
		body["namePrefix"] = namePrefix
	}
	if identity != "" {
		body["identity"] = identity
	}
	hc := *c.HTTP
	hc.Timeout = forkTimeout
	data, err := c.doWith(ctx, &hc, http.MethodPost, "/v1/vms/"+url.PathEscape(id)+"/fork", body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []Record `json:"items"`
	}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("decode fork response: %w", err)
	}
	if len(out.Items) != count {
		return nil, fmt.Errorf("fork returned %d children, want %d", len(out.Items), count)
	}
	return out.Items, nil
}
