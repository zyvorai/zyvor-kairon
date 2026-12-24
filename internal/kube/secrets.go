// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// SecretData is the part of a Secret that credential helpers need: when it was
// created and its decoded values. Callers must never log Data.
type SecretData struct {
	Created time.Time
	Data    map[string][]byte
}

// GetSecretData reads one Secret and decodes its data values.
func (c *Client) GetSecretData(ctx context.Context, ns, name string) (SecretData, error) {
	var raw struct {
		Metadata struct {
			CreationTimestamp time.Time `json:"creationTimestamp"`
		} `json:"metadata"`
		Data map[string]string `json:"data"`
	}
	path := fmt.Sprintf("/api/v1/namespaces/%s/secrets/%s", url.PathEscape(ns), url.PathEscape(name))
	if err := c.request(ctx, http.MethodGet, path, nil, &raw, ""); err != nil {
		return SecretData{}, err
	}
	out := SecretData{Created: raw.Metadata.CreationTimestamp, Data: map[string][]byte{}}
	for k, v := range raw.Data {
		b, err := base64.StdEncoding.DecodeString(v)
		if err != nil {
			return SecretData{}, fmt.Errorf("secret %s/%s key %q is not base64", ns, name, k)
		}
		out.Data[k] = b
	}
	return out, nil
}

// PatchSecretKey merge-patches a single key of an existing Secret.
func (c *Client) PatchSecretKey(ctx context.Context, ns, name, key string, value []byte) error {
	path := fmt.Sprintf("/api/v1/namespaces/%s/secrets/%s", url.PathEscape(ns), url.PathEscape(name))
	body := map[string]any{"data": map[string]string{key: base64.StdEncoding.EncodeToString(value)}}
	return c.request(ctx, http.MethodPatch, path, body, nil, "application/merge-patch+json")
}

// RestartDeployment triggers a rolling restart, the same way
// `kubectl rollout restart` does.
func (c *Client) RestartDeployment(ctx context.Context, ns, name string, now time.Time) error {
	path := fmt.Sprintf("/apis/apps/v1/namespaces/%s/deployments/%s", url.PathEscape(ns), url.PathEscape(name))
	body := map[string]any{"spec": map[string]any{"template": map[string]any{"metadata": map[string]any{
		"annotations": map[string]string{"kubectl.kubernetes.io/restartedAt": now.UTC().Format(time.RFC3339)},
	}}}}
	return c.request(ctx, http.MethodPatch, path, body, nil, "application/strategic-merge-patch+json")
}

// CloudInitSecret is what kairon-node checks before it hands a Secret's
// content to a VM. Callers must never log Data.
type CloudInitSecret struct {
	Type     string `json:"type"`
	Metadata struct {
		OwnerReferences []OwnerReference `json:"ownerReferences"`
	} `json:"metadata"`
	Data map[string][]byte `json:"data"`
}

// GetCloudInitSecret reads one Secret by name.
func (c *Client) GetCloudInitSecret(ctx context.Context, ns, name string) (CloudInitSecret, error) {
	var s CloudInitSecret
	path := fmt.Sprintf("/api/v1/namespaces/%s/secrets/%s", url.PathEscape(ns), url.PathEscape(name))
	err := c.request(ctx, http.MethodGet, path, nil, &s, "")
	return s, err
}
