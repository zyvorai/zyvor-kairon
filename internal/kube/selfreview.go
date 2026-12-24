// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kube

import (
	"context"
	"net/http"

	"github.com/zyvorai/kairon/internal/model"
)

// SelfSubjectAccessReview asks whether this client's own credential holds a
// permission. Kubernetes allows every authenticated user to ask.
func (c *Client) SelfSubjectAccessReview(ctx context.Context, attrs model.ResourceAttributes) (model.SubjectAccessReviewStatus, error) {
	review := model.SubjectAccessReview{
		TypeMeta: model.TypeMeta{APIVersion: "authorization.k8s.io/v1", Kind: "SelfSubjectAccessReview"},
		Spec:     model.SubjectAccessReviewSpec{ResourceAttributes: &attrs},
	}
	var out model.SubjectAccessReview
	if err := c.request(ctx, http.MethodPost, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", review, &out, ""); err != nil {
		return model.SubjectAccessReviewStatus{}, err
	}
	return out.Status, nil
}
