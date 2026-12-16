// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

package kaironctl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/zyvorai/kairon/internal/kube"
	"github.com/zyvorai/kairon/internal/model"
)

// rawKind is a Kairon CRD kind that `get`, `describe` and `delete` reach
// through the generic object API instead of a typed client: fleet kinds,
// MachineImage and WorkloadContainment. Reads print the stored object, so a new
// field on the CRD shows up without a CLI change.
type rawKind struct {
	name    string   // canonical name, the entry in knownKinds
	aliases []string // every other spelling accepted
	plural  string
	group   string
	version string
	cluster bool // cluster-scoped: -n is ignored
	cols    []rawColumn
	// deletes is non-empty for kinds `delete` accepts: what deleting removes.
	deletes string
	// keeps is why `delete` refuses a kind, shown in the error and the docs.
	keeps string
}

type rawColumn struct{ head, path string }

var fleetColumns = []rawColumn{{"PHASE", "status.phase"}, {"MESSAGE", "status.message"}, {"AGE", "metadata.creationTimestamp"}}

const fleetGroup = "fleet.kairon.zyvor.dev"

func fleetKind(name, plural string, deletes, keeps string, aliases ...string) rawKind {
	return rawKind{name: name, aliases: aliases, plural: plural, group: fleetGroup, version: "v1alpha1", cols: fleetColumns, deletes: deletes, keeps: keeps}
}

// rawKinds is the registry. Add a kind here and get, describe, -o, completion of
// names and the unknown-resource suggestions all pick it up.
var rawKinds = []rawKind{
	fleetKind("actionapproval", "machineactionapprovals", "", "an approval is audit evidence that gates a fleet action",
		"actionapprovals", "machineactionapproval", "machineactionapprovals"),
	fleetKind("autoscaler", "machineautoscalers",
		"only the MachineAutoscaler object; Machines it already created stay and are no longer scaled", "",
		"autoscalers", "machineautoscaler", "machineautoscalers"),
	fleetKind("backupgroup", "machinebackupgroups", "", "removes the policy that creates and prunes backups of a group of Machines",
		"backupgroups", "machinebackupgroup", "machinebackupgroups"),
	fleetKind("balancepolicy", "machinebalancepolicies",
		"only the MachineBalancePolicy object; Machines are not moved back and no migration is cancelled", "",
		"balancepolicies", "machinebalancepolicy", "machinebalancepolicies"),
	fleetKind("haprofile", "machinehaprofiles",
		"only the MachineHAProfile object; the Machines it covered keep running but lose automatic recovery", "",
		"haprofiles", "machinehaprofile", "machinehaprofiles"),
	{
		name: "machineimage", aliases: []string{"machineimages", "mimg"}, plural: "machineimages", group: crdGroup, version: "v1", cluster: true,
		cols:  []rawColumn{{"KIND", "spec.kind"}, {"OS", "spec.os"}, {"FAMILY", "spec.family"}, {"VERSION", "spec.version"}, {"DIGEST", "spec.digest"}},
		keeps: "Machines reference an image by name; remove one with `kaironctl image delete NAME`",
	},
	fleetKind("importplan", "machineimportplans", "", "an import may be in flight and creates Machines",
		"importplans", "machineimportplan", "machineimportplans"),
	fleetKind("machinevirtualnetwork", "machinevirtualnetworks", "", "removes the IP address pool Machines and claims allocate from",
		"machinevirtualnetworks"),
	fleetKind("networkclaim", "machinenetworkclaims", "", "releases an allocated IP address",
		"networkclaims", "machinenetworkclaim", "machinenetworkclaims"),
	fleetKind("nodefencerequest", "nodefencerequests", "", "a fence may be in flight and the object is the record of an attested decision",
		"nodefencerequests"),
	fleetKind("recoveryplan", "machinerecoveryplans", "", "a recovery may be in flight and restores Machines from backups",
		"recoveryplans", "machinerecoveryplan", "machinerecoveryplans"),
	fleetKind("templateclaim", "machinetemplateclaims", "", "a claim provisions Machines from a template version",
		"templateclaims", "machinetemplateclaim", "machinetemplateclaims"),
	fleetKind("templateversion", "machinetemplateversions", "", "claims reference a template version by name",
		"templateversions", "machinetemplateversion", "machinetemplateversions"),
	fleetKind("usageledger", "machineusageledgers", "", "the ledger is the accumulated usage record and cannot be rebuilt",
		"usageledgers", "machineusageledger", "machineusageledgers"),
	{
		name: "workloadcontainment", aliases: []string{"workloadcontainments", "wc"}, plural: "workloadcontainments", group: "packetwolf.zyvor.dev", version: "v1alpha1",
		cols:  []rawColumn{{"TARGET", "spec.target.name"}, {"PROFILE", "spec.profile"}, {"STATE", "status.state"}, {"EXPIRES", "status.expiresAt"}},
		keeps: "deleting it lifts the containment on the target workload",
	},
}

// rawKindNames are the canonical names, for knownKinds.
func rawKindNames() []string {
	out := make([]string, 0, len(rawKinds))
	for _, k := range rawKinds {
		out = append(out, k.name)
	}
	return out
}

// rawKindDeletable reports whether `delete` accepts the kind.
func rawKindDeletable(k rawKind) bool { return k.deletes != "" }

func (k rawKind) answers(s string) bool {
	if s == k.name || s == k.plural {
		return true
	}
	for _, a := range k.aliases {
		if s == a {
			return true
		}
	}
	return false
}

// lookupRawKind resolves any spelling of a raw kind.
func lookupRawKind(resource string) (rawKind, bool) {
	s := strings.ToLower(strings.TrimSpace(resource))
	for _, k := range rawKinds {
		if k.answers(s) {
			return k, true
		}
	}
	return rawKind{}, false
}

func rawKindByPlural(plural string) (rawKind, bool) {
	for _, k := range rawKinds {
		if k.plural == plural {
			return k, true
		}
	}
	return rawKind{}, false
}

// qualifiedPlural is PLURAL.GROUP, the prefix of `get -o name`.
func qualifiedPlural(plural string) string {
	if k, ok := rawKindByPlural(plural); ok {
		return plural + "." + k.group
	}
	return plural + "." + crdGroup
}

// rawKindPath is the collection path of a raw kind.
func rawKindPath(k rawKind, ns string) string {
	if k.cluster {
		return fmt.Sprintf("/apis/%s/%s/%s", k.group, k.version, k.plural)
	}
	return fmt.Sprintf("/apis/%s/%s/namespaces/%s/%s", k.group, k.version, url.PathEscape(ns), k.plural)
}

// jsonPathValue reads a dotted path out of a decoded object; "-" when absent.
func jsonPathValue(obj map[string]any, path string) string {
	var cur any = obj
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return "-"
		}
		if cur, ok = m[part]; !ok {
			return "-"
		}
	}
	switch v := cur.(type) {
	case nil:
		return "-"
	case string:
		if v == "" {
			return "-"
		}
		return shortMessage(v, 100)
	case float64, bool:
		return fmt.Sprint(v)
	}
	b, _ := json.Marshal(cur)
	return shortMessage(string(b), 100)
}

// getRawKind prints the table of `get KIND` for a raw kind.
func getRawKind(ctx context.Context, kc *kube.Client, w io.Writer, k rawKind, ns string, selector map[string]string, names []string) error {
	raw, err := kubeGetObject(ctx, kc, rawKindPath(k, ns)+labelSelectorQuery(selector))
	if err != nil {
		return err
	}
	var list struct {
		Items []map[string]any `json:"items"`
	}
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	want := map[string]bool{}
	for _, n := range names {
		want[n] = true
	}
	tw := tabwriter.NewWriter(w, 0, 8, 2, ' ', 0)
	head := "NAME"
	for _, c := range k.cols {
		head += "\t" + c.head
	}
	_, _ = fmt.Fprintln(tw, head)
	sort.SliceStable(list.Items, func(i, j int) bool {
		return jsonPathValue(list.Items[i], "metadata.name") < jsonPathValue(list.Items[j], "metadata.name")
	})
	for _, it := range list.Items {
		name := jsonPathValue(it, "metadata.name")
		if len(want) > 0 && !want[name] {
			continue
		}
		row := name
		for _, c := range k.cols {
			v := jsonPathValue(it, c.path)
			if c.path == "metadata.creationTimestamp" {
				t, _ := time.Parse(time.RFC3339, v)
				v = auditAge(time.Now(), t)
			}
			row += "\t" + v
		}
		_, _ = fmt.Fprintln(tw, row)
	}
	return tw.Flush()
}

// describeRawKind prints the stored object of `describe KIND NAME`.
func describeRawKind(ctx context.Context, kc *kube.Client, k rawKind, ns, name string) error {
	raw, err := kubeGetObject(ctx, kc, rawKindPath(k, ns)+"/"+url.PathEscape(name))
	if err != nil {
		return err
	}
	return printRawStructured(os.Stdout, raw, "json")
}

// deleteRawKind deletes one object of a deletable raw kind. Only fleet kinds
// are deletable, through the same client call the dashboard uses.
func deleteRawKind(ctx context.Context, kc *kube.Client, k rawKind, ns, name string) error {
	if _, ok := model.FleetKinds[k.plural]; !ok || !rawKindDeletable(k) {
		return undeletableResource(k.name)
	}
	return kc.DeleteFleet(ctx, ns, k.plural, name)
}

// rawKindsHelp is the part of the `get --help` kind list that comes from
// rawKinds: the fleet kinds, MachineImage and WorkloadContainment.
func rawKindsHelp() string {
	names := make([]string, 0, len(rawKinds))
	for _, k := range rawKinds {
		names = append(names, k.name)
	}
	sort.Strings(names)
	return "Also (get and describe; delete takes only some, see \"kaironctl delete --help\"):\n  " + strings.Join(names, ", ")
}

// deleteHelpKinds is the "what each kind removes" block of `delete --help`.
func deleteHelpKinds() string {
	var del, keep []string
	for _, k := range rawKinds {
		if rawKindDeletable(k) {
			del = append(del, fmt.Sprintf("  %-14s removes %s", k.name, k.deletes))
		} else {
			keep = append(keep, k.name)
		}
	}
	sort.Strings(del)
	sort.Strings(keep)
	return "Fleet kinds delete accepts (a plain object delete; nothing it created is removed):\n" + strings.Join(del, "\n") +
		"\n\nRead-only here (get and describe only): " + strings.Join(keep, ", ") +
		"\nDeleting these would remove or release Machines, data or a security control. Delete a machine image with `kaironctl image delete`, other fleet kinds with `kaironctl fleet delete`."
}
