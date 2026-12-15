// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/spf13/cobra"
)

// deprecatedFileAlias is the old -o/--output of a command whose output is a
// FILE. It writes to the same variable as --file and prints a one-line
// warning to stderr when used.
type deprecatedFileAlias struct {
	cmd  *cobra.Command
	dst  *string
	long string
}

func (a *deprecatedFileAlias) String() string {
	if a.dst == nil {
		return ""
	}
	return *a.dst
}

func (a *deprecatedFileAlias) Set(v string) error {
	_, _ = fmt.Fprintf(a.cmd.ErrOrStderr(), "warning: -o/--%s is deprecated for this command (it names a file); use --file\n", a.long)
	*a.dst = v
	return nil
}

func (a *deprecatedFileAlias) Type() string { return "string" }

// addFileFlag registers --file FILE on cmd and keeps -o/--output working as a
// hidden, deprecated alias for it.
func addFileFlag(cmd *cobra.Command, dst *string, usage string) {
	addFileFlagAs(cmd, dst, usage, "output")
}

// addFileFlagAs is addFileFlag for a command whose old long flag was not
// --output (session cat and export used --out).
func addFileFlagAs(cmd *cobra.Command, dst *string, usage, oldLong string) {
	cmd.Flags().StringVar(dst, "file", "", usage)
	cmd.Flags().VarP(&deprecatedFileAlias{cmd: cmd, dst: dst, long: oldLong}, oldLong, "o", "deprecated alias of --file")
	_ = cmd.Flags().MarkHidden(oldLong)
}

// createNewFile creates path for writing and refuses to replace a file.
func createNewFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("%s: file exists; choose another path or remove it: %w", path, err)
		}
		return nil, err
	}
	return f, nil
}
