// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

const legacyParsedNote = "\n\nThese flags are parsed by kaironctl itself, not cobra, so they are not listed under \"Flags:\" below.\nAn unknown flag is an error: unknown flag \"--x\" for <verb>."

func init() {
	legacyFlagHelp["top"] = `RESOURCE is machines (default) or nodes.

Flags:
  -n, --namespace NS     namespace (default "default"; ignored for nodes)
  -o, --output FORMAT    json|yaml (default: a table)
      --selector K=V     count only Machines carrying this label (repeatable; every pair must match)` + legacyParsedNote
	legacyFlagHelp["volumes"] = `Usage: kaironctl volumes MACHINE [flags]

Flags:
  -n, --namespace NS     namespace (default "default")
  -o, --output FORMAT    table|json|yaml (default: table)` + legacyParsedNote
	legacyFlagHelp["trigger"] = `Usage: kaironctl trigger snapshotschedule NAME [flags]

Flags:
  -n, --namespace NS     namespace (default "default")` + legacyParsedNote
	legacyFlagHelp["mac"] = `Flags:
  -n, --namespace NS     namespace of the MacNetworks (default "default"; not used by "mac nodes")
  -o, --output FORMAT    json|yaml (default: a table)` + legacyParsedNote
}
