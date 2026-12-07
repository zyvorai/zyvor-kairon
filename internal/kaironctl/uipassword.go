// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/zyvorai/kairon/internal/kube"
)

const (
	uiSessionSecret     = "kairon-ui-session"
	uiAdminPasswordKey  = "defaultAdminPassword"
	uiDeployment        = "kairon-ui"
	credentialsFileName = "kairon-dashboard-credentials.txt"
	passwordAlphabet    = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	passwordLength      = 24
	// A Secret older than this was not created by the install that just ran,
	// so install never prints its password: it was shown once already.
	freshSecretWindow = 15 * time.Minute
)

// randomPassword returns 24 characters from an alphabet without look-alikes
// (no 0/O, 1/l/I), so it can be typed from a screen without guessing.
func randomPassword() (string, error) {
	out := make([]byte, passwordLength)
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range out {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = passwordAlphabet[n.Int64()]
	}
	return string(out), nil
}

// credentialsPath is where install and reset keep a copy for the person who
// ran them: the home directory, readable by that user only.
func credentialsPath() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, credentialsFileName)
}

func credentialsText(url, user, password string) string {
	return fmt.Sprintf(`Kairon dashboard sign-in. Keep this file private.

URL:      %s
Username: %s
Password: %s

Forgot it? Run: kaironctl ui reset-password
`, url, user, password)
}

// writeCredentialsFile writes the file with mode 0600. With replace=false an
// existing file is left alone and (false, nil) is returned.
func writeCredentialsFile(path, content string, replace bool) (bool, error) {
	if path == "" {
		return false, errors.New("no home directory")
	}
	if !replace {
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		_, werr := io.WriteString(f, content)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		return werr == nil, werr
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kairon-creds-*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if _, err := io.WriteString(tmp, content); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), path)
}

// announceDashboardCredentials runs after a first `kaironctl install`. When the
// chart just generated the admin password it prints it once and saves it to
// credsPath (0600). On a re-run, or when the Secret is not new, it prints
// nothing secret: only where the copy is and how to reset. Best effort: a
// cluster that cannot be read, or an install without the built-in account,
// simply prints nothing.
func announceDashboardCredentials(ctx context.Context, kc *kube.Client, w io.Writer, ns, credsPath string, now time.Time) {
	sec, err := kc.GetSecretData(ctx, ns, uiSessionSecret)
	if err != nil {
		return
	}
	pw := string(sec.Data[uiAdminPasswordKey])
	if pw == "" {
		return
	}
	url := "https://127.0.0.1:18082 (run: kaironctl ui)"
	if now.Sub(sec.Created) > freshSecretWindow {
		if credsPath != "" {
			if _, err := os.Stat(credsPath); err == nil {
				_, _ = fmt.Fprintf(w, "\nDashboard sign-in is saved in %s.\nForgot it? Run: kaironctl ui reset-password\n", credsPath)
				return
			}
		}
		_, _ = fmt.Fprint(w, "\nThe dashboard password was generated on the first install and is not shown again.\nForgot it? Run: kaironctl ui reset-password\n")
		return
	}
	created, werr := writeCredentialsFile(credsPath, credentialsText(url, "admin", pw), false)
	if !created && werr == nil {
		_, _ = fmt.Fprintf(w, "\nDashboard sign-in is already saved in %s.\nForgot it? Run: kaironctl ui reset-password\n", credsPath)
		return
	}
	_, _ = fmt.Fprintf(w, "\nDashboard sign-in. Save this now, it is shown only once.\n  URL:      %s\n  Username: admin\n  Password: %s\n", url, pw)
	if created {
		_, _ = fmt.Fprintf(w, "A copy is saved in %s (readable by you only).\n", credsPath)
	}
	_, _ = fmt.Fprint(w, "Forgot it later? Run: kaironctl ui reset-password\n")
}

// resetUIPassword sets a new random admin password in the kairon-ui-session
// Secret, restarts kairon-ui so it takes effect, and returns the new password.
// It never logs the value; the caller prints it once.
func resetUIPassword(ctx context.Context, kc *kube.Client, ns string, now time.Time) (string, error) {
	sec, err := kc.GetSecretData(ctx, ns, uiSessionSecret)
	if kube.IsNotFound(err) {
		return "", fmt.Errorf("secret %s/%s not found: is the dashboard installed (ui.enabled=true) in namespace %q? Use -n for another namespace", ns, uiSessionSecret, ns)
	}
	if err != nil {
		return "", err
	}
	if _, ok := sec.Data[uiAdminPasswordKey]; !ok {
		return "", errors.New("this install has no built-in admin account (it uses named users, a token or SSO): change those through your administrator, see docs/getting-started.md#dashboard-password")
	}
	pw, err := randomPassword()
	if err != nil {
		return "", err
	}
	if err := kc.PatchSecretKey(ctx, ns, uiSessionSecret, uiAdminPasswordKey, []byte(pw)); err != nil {
		return "", fmt.Errorf("update secret: %w", err)
	}
	if err := kc.RestartDeployment(ctx, ns, uiDeployment, now); err != nil {
		return "", fmt.Errorf("the password was changed but restarting %s failed (restart it yourself: kubectl -n %s rollout restart deploy/%s): %w", uiDeployment, ns, uiDeployment, err)
	}
	return pw, nil
}

func newUIResetPasswordCmd() *cobra.Command {
	ns := "kairon-system"
	cmd := &cobra.Command{
		Use:   "reset-password",
		Short: "Set a new random dashboard admin password and print it once",
		Long: `Generate a new random password for the dashboard's built-in "admin" account,
store it in the kairon-ui-session Secret, restart kairon-ui and print the
password once. It is not logged. If a saved copy exists in your home directory
(kairon-dashboard-credentials.txt) it is updated.

Needs permission to patch Secrets and Deployments in the Kairon namespace. It
does nothing for installs that use named users, a token or SSO. On a host
install made by deploy-remote.sh run "sudo kairon-ui-reset-password" on the host.`,
		Example: `  $ kaironctl ui reset-password
  $ kaironctl ui reset-password -n my-namespace`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			kc, err := newKubeClient()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			pw, err := resetUIPassword(ctx, kc, ns, time.Now())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			_, _ = fmt.Fprintf(out, "New dashboard password for admin (shown only once, save it now):\n\n  %s\n\n", pw)
			if p := credentialsPath(); p != "" {
				if _, statErr := os.Stat(p); statErr == nil {
					if _, err := writeCredentialsFile(p, credentialsText("https://127.0.0.1:18082 (run: kaironctl ui)", "admin", pw), true); err == nil {
						_, _ = fmt.Fprintf(out, "The saved copy in %s was updated.\n", p)
					}
				}
			}
			_, _ = fmt.Fprint(out, "kairon-ui is restarting; sign in again in about a minute.\n")
			return nil
		},
	}
	cmd.Flags().StringVarP(&ns, "namespace", "n", ns, "namespace where kairon-ui runs")
	return cmd
}
