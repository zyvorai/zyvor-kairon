// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

// Remedies the dashboard cannot carry out itself: they change the Helm
// release, a node or the cluster, which kairon-ui has no permission to do.
// They are shown as exact steps for whoever administers the cluster.

export interface Step {
  text: string;
  code?: string;
}
export interface Setup {
  title: string;
  steps: Step[];
  // What turning this on opens up.
  note?: string;
}

const upgrade = (...sets: string[]) =>
  [
    'helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon -n kairon-system',
    '  --version INSTALLED_VERSION --reuse-values',
    ...sets.map((s) => `  --set ${s}`),
  ].join(' \\\n');

const findVersion: Step = { text: 'Find the installed chart version (use your own release name and namespace if they differ).', code: 'helm list -n kairon-system' };

export const CONSOLE_SETUP: Setup = {
  title: 'Enable the console relay',
  steps: [findVersion, { text: 'Turn the relay on.', code: upgrade('console.enabled=true') }, { text: 'The graphical console also needs the VM socket directory and host permissions: see "VNC console" in docs/getting-started.md.' }],
  note: 'The relay gives the dashboard a path into guests (console, exec, files) through a node port. Read the "VNC console" section of SECURITY.md first.',
};

export const IMAGE_STORE_SETUP: Setup = {
  title: 'Enable the image store',
  steps: [
    findVersion,
    { text: 'Enable it. It creates a PersistentVolumeClaim (50Gi by default; add ui.imageStore.size or storageClassName to change it).', code: upgrade('ui.imageStore.enabled=true') },
    { text: 'kairon-node downloads images from kairon-ui. If nodes cannot resolve cluster DNS, also set ui.imageStore.publicURL to an address they can reach. More than one kairon-ui replica needs ui.imageStore.existingClaim with ReadWriteMany.' },
  ],
  note: 'kairon-ui then accepts uploads of up to 64Gi each (ui.imageStore.maxBytes) and serves them to nodes.',
};

export const FLEET_SETUP: Setup = {
  title: 'Enable fleet operations',
  steps: [
    { text: 'Helm does not upgrade CRDs: on an existing release apply the fleet CRDs from the matching source tag.', code: 'kubectl apply -f deploy/fleet-crds.yaml' },
    { text: 'Create a webhook serving certificate and Secret (see the admission webhook guide in the Kairon docs shipped with the release). The chart refuses fleet.enabled without it.' },
    findVersion,
    { text: 'Enable the webhook and fleet together.', code: upgrade('webhook.enabled=true', 'webhook.tlsSecretName=SECRET', 'webhook.caBundle=BASE64_CA', 'webhook.failurePolicy=Fail', 'fleet.enabled=true') },
  ],
  note: 'With failurePolicy=Fail a webhook outage blocks Machine and migration writes cluster-wide, and kairon-ui gains create and delete on the fleet resources.',
};

export const ASSISTANT_SETUP: Setup = {
  title: 'Configure a model',
  steps: [
    { text: 'Add the endpoint to ui.extraEnv in your Helm values (any OpenAI-compatible API base; add KAIRON_LLM_API_KEY from a Secret if it needs a key).', code: 'ui:\n  extraEnv:\n    - {name: KAIRON_LLM_URL, value: "http://MODEL_HOST:11434/v1"}\n    - {name: KAIRON_LLM_MODEL, value: "MODEL_NAME"}' },
    { text: 'Apply the values.', code: 'helm upgrade kairon oci://ghcr.io/zyvorai/charts/kairon -n kairon-system --version INSTALLED_VERSION --reuse-values -f llm-values.yaml' },
  ],
  note: 'Your question and the facts you paste are sent to that endpoint.',
};

export const CSI_SNAPSHOT_SETUP: Setup = {
  title: 'Make disk snapshots possible',
  steps: [
    { text: 'The cluster needs a CSI driver that supports snapshots, the snapshot CRDs and snapshot controller, and a VolumeSnapshotClass. Check:', code: 'kubectl get volumesnapshotclass' },
    { text: 'The Machine needs its data on PersistentVolumeClaims listed in spec.volumes. A Machine booting from a local image has none, and this cannot be changed from the dashboard.' },
  ],
  note: 'Installing a CSI driver adds a privileged component to every node.',
};

export const ATLAS_SETUP: Setup = {
  title: 'Connect Atlas',
  steps: [
    { text: 'Create a Secret with key "token" holding a viewer-role Atlas JWT.', code: 'kubectl -n kairon-system create secret generic atlas-token --from-file=token=TOKEN_FILE' },
    findVersion,
    { text: 'Point the dashboard at Atlas.', code: upgrade('ui.atlas.url=http://ATLAS_HOST:5110', 'ui.atlas.tokenSecret=atlas-token') },
  ],
  note: 'Everyone with dashboard access to storage then sees what that Atlas token can see.',
};

export const CONTROL_SOCKET_SETUP: Setup = {
  title: 'Stop it happening again (on the host)',
  steps: [
    { text: 'On the node, check that restarting FluxVM keeps its runtime directory. It must print "yes".', code: 'systemctl show fluxvm -p RuntimeDirectoryPreserve' },
    { text: 'If not, add RuntimeDirectoryPreserve=yes under [Service] with a drop-in, then reload systemd.', code: 'sudo systemctl edit fluxvm\nsudo systemctl daemon-reload' },
  ],
};

export const NODE_UNREACHABLE_SETUP: Setup = {
  title: 'Recover the node',
  steps: [
    { text: 'Check the node and kairon-node on it.', code: 'kubectl describe node NODE\nkubectl get pods -n kairon-system -o wide' },
    { text: 'Only if the host is confirmed powered off, fence it so its Machines can be recovered elsewhere (docs/runbook-node-fence.md). Fencing a host that still runs can corrupt disks.' },
  ],
  note: 'The dashboard has no node write permission on purpose: a wrong fence runs the same VM twice.',
};

export const MIGRATION_SETUP: Setup = {
  title: 'What a migration needs',
  steps: [
    { text: 'A second Ready, schedulable node labelled for Kairon.', code: 'kubectl label node NODE kairon.zyvor.dev/capable=true' },
    { text: 'For live migration also migration.enabled=true, its TLS Secret and a migration adapter on every VM node (docs/migration-adapter.md).' },
  ],
};
