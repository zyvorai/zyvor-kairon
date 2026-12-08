// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package uiapi

import (
	"fmt"
	"net/http"
	"regexp"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// machineImageSummary is what the New machine form needs to offer a
// MachineImage. spec.source is left out: a download URL can carry credentials.
type machineImageSummary struct {
	Name        string                     `json:"name"`
	DisplayName string                     `json:"displayName,omitempty"`
	Family      string                     `json:"family,omitempty"`
	Version     string                     `json:"version,omitempty"`
	Kind        string                     `json:"kind"`
	OS          string                     `json:"os,omitempty"`
	Deprecated  bool                       `json:"deprecated,omitempty"`
	Defaults    model.MachineImageDefaults `json:"defaults"`
}

// handleListMachineImages lists the cluster-scoped MachineImages. Any
// authenticated operator; a cluster without the CRD has none.
func (s *Server) handleListMachineImages(w http.ResponseWriter, r *http.Request) {
	items, err := s.Kube.ListMachineImages(r.Context())
	if err != nil && !kube.IsNotFound(err) {
		writeUpstreamError(w, err)
		return
	}
	out := make([]machineImageSummary, 0, len(items))
	for _, i := range items {
		out = append(out, machineImageSummary{
			Name: i.Metadata.Name, DisplayName: i.Spec.DisplayName, Family: i.Spec.Family, Version: i.Spec.Version,
			Kind: i.Spec.EffectiveKind(), OS: i.Spec.OS, Deprecated: i.Spec.Deprecated, Defaults: i.Spec.Defaults,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

var machineImageRefRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$`)

// createImageSpec turns a create request's choice of boot disk into
// spec.image. Exactly one of the five ways must be given.
func (s *Server) createImageSpec(req createMachineRequest) (model.ImageSpec, int, error) {
	given := 0
	for _, v := range []string{req.Image, req.ImageRef, req.CatalogName, req.UploadedImage, req.OCIImage} {
		if v != "" {
			given++
		}
	}
	if given != 1 {
		return model.ImageSpec{}, http.StatusBadRequest, fmt.Errorf("give exactly one of image, imageRef, catalogName, uploadedImage or ociImage")
	}
	if req.Digest != "" && req.OCIImage == "" {
		return model.ImageSpec{}, http.StatusBadRequest, fmt.Errorf("digest is only used with ociImage")
	}
	switch {
	case req.OCIImage != "":
		spec := model.ImageSpec{Digest: req.Digest, Source: &model.ImageSource{OCI: req.OCIImage}}
		if err := model.ValidateImageSource(spec); err != nil {
			return model.ImageSpec{}, http.StatusBadRequest, err
		}
		return spec, 0, nil
	case req.ImageRef != "":
		if !machineImageRefRE.MatchString(req.ImageRef) {
			return model.ImageSpec{}, http.StatusBadRequest, fmt.Errorf("imageRef %q is not a MachineImage name", req.ImageRef)
		}
		return model.ImageSpec{ImageRef: req.ImageRef}, 0, nil
	case req.CatalogName != "":
		if err := model.ValidateCatalogName(req.CatalogName); err != nil {
			return model.ImageSpec{}, http.StatusBadRequest, err
		}
		return model.ImageSpec{CatalogName: req.CatalogName}, 0, nil
	case req.UploadedImage != "":
		if s.ImageStoreDir == "" {
			return model.ImageSpec{}, http.StatusNotImplemented, fmt.Errorf("the image store is not enabled on this deployment (ui.imageStore.enabled)")
		}
		if !imageNameRE.MatchString(req.UploadedImage) {
			return model.ImageSpec{}, http.StatusBadRequest, fmt.Errorf("uploadedImage %q is not an image name", req.UploadedImage)
		}
		img, err := s.readImageEntry(req.UploadedImage)
		if err != nil {
			return model.ImageSpec{}, http.StatusNotFound, fmt.Errorf("uploaded image %q was not found", req.UploadedImage)
		}
		// The same fields `kaironctl image upload` tells the operator to write.
		spec := model.ImageSpec{Digest: img.Digest, Source: &model.ImageSource{HTTPURL: img.URL, Format: img.Format, InsecureSkipTLSVerify: img.InsecureSkipTLSVerify}}
		if err := model.ValidateImageSource(spec); err != nil {
			return model.ImageSpec{}, http.StatusBadRequest, err
		}
		return spec, 0, nil
	}
	return model.ImageSpec{Path: req.Image}, 0, nil
}
