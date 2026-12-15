// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kaironctl/style"
	"github.com/zyvorai/kairon/internal/model"
)

type uploadedImage struct {
	Name      string `json:"name"`
	Digest    string `json:"digest"`
	SizeBytes int64  `json:"sizeBytes"`
	Format    string `json:"format,omitempty"`
	URL       string `json:"url"`
	// InsecureSkipTLSVerify is true when kairon-ui serves a self-signed
	// certificate, in which case the spec snippet must say so too.
	InsecureSkipTLSVerify bool `json:"insecureSkipTLSVerify,omitempty"`
}

func newImageCmd(_ *Options) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "image",
		Short: "Upload disk images to kairon-ui's image store",
		Long: `Manage kairon-ui's content-addressed image store. Uploaded images are
served to kairon-node by digest and booted through spec.image.source.httpURL,
so they need node.imageCacheDir on the nodes and ui.imageStore.enabled in the
chart. Needs KAIRON_UI_URL and, for upload/delete, an admin KAIRON_UI_TOKEN.`,
	}
	cmd.AddCommand(newImageUploadCmd(), newImageListCmd(), newImageDeleteCmd())
	return cmd
}

func newImageUploadCmd() *cobra.Command {
	var name, format string
	var replace bool
	cmd := &cobra.Command{
		Use:   "upload FILE",
		Short: "Upload a qcow2/raw/ova/vmdk/vhd/vhdx file and print its spec.image",
		Example: `  kaironctl image upload ./noble.qcow2 --name ubuntu-24.04
  kaironctl image upload ./web01.ova --format ova`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if name == "" {
				name = defaultImageName(args[0])
			}
			if format == "" {
				format = formatFromExt(args[0])
			}
			img, err := uploadImage(cmd.Context(), args[0], name, format, replace)
			if err != nil {
				return err
			}
			style.Log(style.EmojiOK, "image/%s uploaded (%s, %d bytes)", img.Name, img.Digest, img.SizeBytes)
			_, _ = fmt.Fprint(cmd.OutOrStdout(), imageSpecSnippet(img))
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "image name (default: file name without extension, lowercased)")
	cmd.Flags().StringVar(&format, "format", "", "qcow2, raw, ova, vmdk, vhd or vhdx (default: from the file extension)")
	cmd.Flags().BoolVar(&replace, "replace", false, "repoint an existing name at the new upload")
	return cmd
}

func newImageListCmd() *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:     "list",
		Short:   "List uploaded images",
		Example: `  $ kaironctl image list`,
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkListOutput(output); err != nil {
				return err
			}
			imgs := []uploadedImage{}
			if err := uiJSON(cmd.Context(), http.MethodGet, "/api/v1/images", &imgs); err != nil {
				return err
			}
			if done, err := writeList(cmd.OutOrStdout(), imgs, output); done || err != nil {
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			_, _ = fmt.Fprintln(tw, "NAME\tFORMAT\tSIZE\tDIGEST")
			for _, img := range imgs {
				_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", img.Name, dash(img.Format), img.SizeBytes, img.Digest)
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", "", "output format: json|yaml (default: table)")
	return cmd
}

func newImageDeleteCmd() *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete an uploaded image (nodes keep their cached copies)",
		Long: `Delete an uploaded image from kairon-ui's store. Asks first; without a terminal,
pass --yes. Machines whose spec.image.digest is the image's digest are listed as a
warning (the check needs cluster access and is skipped with a note without it).
New starts of those Machines on nodes without a cached copy will fail.`,
		Example: `  $ kaironctl image delete ubuntu-24.04
  $ kaironctl image delete ubuntu-24.04 --dry-run
  $ kaironctl image delete ubuntu-24.04 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			out := cmd.ErrOrStderr()
			refs, note := imageReferrers(cmd.Context(), name)
			if note != "" {
				_, _ = fmt.Fprintln(out, "note: "+note)
			}
			if len(refs) > 0 {
				_, _ = fmt.Fprintf(out, "warning: image/%s is used by %d Machine(s): %s\n", name, len(refs), strings.Join(refs, ", "))
			}
			if dryRun {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "image/%s would be deleted (dry run: nothing changed)\n", name)
				return nil
			}
			if err := confirmAction(yes, "delete image/"+name); err != nil {
				return err
			}
			if err := uiJSON(cmd.Context(), http.MethodDelete, "/api/v1/images/"+url.PathEscape(name), nil); err != nil {
				return err
			}
			style.Log(style.EmojiOK, "image/%s deleted", name)
			return nil
		},
	}
	cmd.Flags().BoolVarP(&yes, "yes", "y", false, "do not ask for confirmation (required when stdin is not a terminal)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show what would be deleted and which Machines use it; delete nothing")
	return cmd
}

// imageReferrers finds the Machines that boot from image name. It is a
// best effort: a failure becomes a note, never an error, so deleting an image
// from a host with no cluster access still works.
func imageReferrers(ctx context.Context, name string) ([]string, string) {
	var imgs []uploadedImage
	if err := uiJSON(ctx, http.MethodGet, "/api/v1/images", &imgs); err != nil {
		return nil, "could not look up the image's digest (" + err.Error() + "); not checking for Machines that use it"
	}
	digest := ""
	for _, img := range imgs {
		if img.Name == name {
			digest = img.Digest
		}
	}
	kc, err := newKubeClient()
	if err != nil {
		return nil, "no cluster access, so Machines that use this image were not checked"
	}
	machines, err := kc.ListMachines(ctx)
	if err != nil {
		return nil, "could not list Machines (" + friendlyError(err) + "); Machines that use this image were not checked"
	}
	return machinesUsingImage(machines, digest), ""
}

// machinesUsingImage returns "namespace/name" for every Machine whose
// spec.image.digest is digest. An image with no known digest matches nothing.
func machinesUsingImage(machines []model.Machine, digest string) []string {
	var refs []string
	for _, m := range machines {
		if digest != "" && m.Spec.Image.Digest == digest {
			refs = append(refs, m.Metadata.Namespace+"/"+m.Metadata.Name)
		}
	}
	sort.Strings(refs)
	return refs
}

func defaultImageName(file string) string {
	base := strings.ToLower(filepath.Base(file))
	if ext := filepath.Ext(base); ext != "" {
		base = strings.TrimSuffix(base, ext)
	}
	return base
}

func formatFromExt(file string) string {
	switch ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(file), ".")); ext {
	case "qcow2", "raw", "ova", "vmdk", "vhd", "vhdx":
		return ext
	}
	return ""
}

func imageSpecSnippet(img uploadedImage) string {
	var b strings.Builder
	b.WriteString("image:\n  source:\n")
	fmt.Fprintf(&b, "    httpURL: %s\n", img.URL)
	if img.Format != "" {
		fmt.Fprintf(&b, "    format: %s\n", img.Format)
	}
	if img.InsecureSkipTLSVerify {
		// kairon-ui serves a self-signed certificate; the digest below still
		// guarantees the bytes, only the transfer's confidentiality is lost.
		fmt.Fprintf(&b, "    insecureSkipTLSVerify: true\n")
	}
	fmt.Fprintf(&b, "  digest: %s\n", img.Digest)
	return b.String()
}

func uiBase() (string, error) {
	base := uiBaseURL()
	if base == "" {
		return "", fmt.Errorf("set KAIRON_UI_URL to reach kairon-ui's image store%s", uiURLHint)
	}
	return base, nil
}

func uploadImage(ctx context.Context, file, name, format string, replace bool) (uploadedImage, error) {
	var img uploadedImage
	base, err := uiBase()
	if err != nil {
		return img, err
	}
	f, err := os.Open(file)
	if err != nil {
		return img, err
	}
	defer func() { _ = f.Close() }()
	hasher := sha256.New()
	size, err := io.Copy(hasher, f)
	if err != nil {
		return img, fmt.Errorf("hash %s: %w", file, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return img, err
	}
	q := url.Values{}
	if format != "" {
		q.Set("format", format)
	}
	if replace {
		q.Set("replace", "true")
	}
	u := base + "/api/v1/images/" + url.PathEscape(name)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, u, f)
	if err != nil {
		return img, err
	}
	req.ContentLength = size
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Image-Digest", "sha256:"+hex.EncodeToString(hasher.Sum(nil)))
	if token := uiToken(false); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := uiDo(req)
	if err != nil {
		return img, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated {
		return img, uiError(resp)
	}
	return img, json.NewDecoder(resp.Body).Decode(&img)
}

func uiJSON(ctx context.Context, method, path string, out any) error {
	if _, err := uiBase(); err != nil {
		return err
	}
	resp, err := uiRequest(ctx, method, path, nil)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return uiError(resp)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func uiError(resp *http.Response) error {
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(msg, &e) == nil && e.Error != "" {
		return fmt.Errorf("kairon-ui: %s: %s", resp.Status, e.Error)
	}
	return fmt.Errorf("kairon-ui: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
}
