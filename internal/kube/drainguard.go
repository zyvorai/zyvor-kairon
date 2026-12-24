// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"net/http"
	"net/url"

	"github.com/zyvorai/kairon/internal/model"
)

// GuardPod is the slice of a core/v1 Pod drain protection reads.
type GuardPod struct {
	Metadata model.ObjectMeta `json:"metadata"`
	Status   struct {
		Phase string `json:"phase,omitempty"`
	} `json:"status,omitempty"`
}

// GuardBudget is the slice of a policy/v1 PodDisruptionBudget it reads.
type GuardBudget struct {
	Metadata model.ObjectMeta `json:"metadata"`
}

func podsPath(ns string) string {
	return "/api/v1/namespaces/" + url.PathEscape(ns) + "/pods"
}

func budgetsPath(ns string) string {
	return "/apis/policy/v1/namespaces/" + url.PathEscape(ns) + "/poddisruptionbudgets"
}

func (c *Client) ListGuardPods(ctx context.Context, ns string) ([]GuardPod, error) {
	var list struct {
		Items []GuardPod `json:"items"`
	}
	err := c.request(ctx, http.MethodGet, podsPath(ns)+"?labelSelector="+url.QueryEscape(model.LabelDrainGuard), nil, &list, "")
	return list.Items, err
}

func (c *Client) CreatePod(ctx context.Context, ns string, pod map[string]any) error {
	return c.request(ctx, http.MethodPost, podsPath(ns), pod, nil, "")
}

func (c *Client) PatchPod(ctx context.Context, ns, name string, patch map[string]any) error {
	return c.request(ctx, http.MethodPatch, podsPath(ns)+"/"+url.PathEscape(name), patch, nil, "application/merge-patch+json")
}

func (c *Client) DeletePod(ctx context.Context, ns, name string) error {
	return c.request(ctx, http.MethodDelete, podsPath(ns)+"/"+url.PathEscape(name), nil, nil, "")
}

func (c *Client) ListGuardBudgets(ctx context.Context, ns string) ([]GuardBudget, error) {
	var list struct {
		Items []GuardBudget `json:"items"`
	}
	err := c.request(ctx, http.MethodGet, budgetsPath(ns)+"?labelSelector="+url.QueryEscape(model.LabelDrainGuard), nil, &list, "")
	return list.Items, err
}

func (c *Client) CreatePodDisruptionBudget(ctx context.Context, ns string, pdb map[string]any) error {
	return c.request(ctx, http.MethodPost, budgetsPath(ns), pdb, nil, "")
}

func (c *Client) DeletePodDisruptionBudget(ctx context.Context, ns, name string) error {
	return c.request(ctx, http.MethodDelete, budgetsPath(ns)+"/"+url.PathEscape(name), nil, nil, "")
}
