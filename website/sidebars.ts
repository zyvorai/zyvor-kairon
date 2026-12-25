// Copyright 2026 Zyvor · https://zyvor.dev
// SPDX-License-Identifier: LicenseRef-Zyvor-Production-2.0

import {readdirSync} from 'node:fs';
import {join} from 'node:path';
import type {SidebarsConfig} from '@docusaurus/plugin-content-docs';

type Group = {label: string; description: string; items: string[]};

// The sidebar follows the reader: install, first VM, operate, troubleshoot,
// then guides by task and the reference. docs/page-template.md says where a new
// page goes.
//
// Guides grouped by task. A guide added to docs/guides/ but not listed here
// still appears, under "More guides", so nothing falls out of the sidebar.
const GUIDE_GROUPS: Group[] = [
  {
    label: 'AI agents and sandboxes',
    description: 'Agent sessions, idle-suspending sandboxes, warm pools, forks and the MCP server.',
    items: [
      'agent-sessions',
      'agent-sandboxes',
      'machine-sandboxes',
      'container-sandboxes',
      'machine-pools',
      'machine-fork',
      'agent-plane',
      'hermes-mcp',
      'developer-ecosystem',
    ],
  },
  {
    label: 'Machines',
    description: 'Shapes, power states, memory and CPU, images and guests.',
    items: [
      'machine-sets',
      'cluster-api',
      'machineset-conditions',
      'machineset-history',
      'machineset-autoscaling',
      'machine-instance-types',
      'machine-hotplug',
      'machine-pause-resume',
      'machine-halt',
      'machine-hibernate',
      'machine-vm-state-snapshot',
      'machine-elastic-memory',
      'machine-cpu-pinning',
      'machine-cpu-numa',
      'machine-resource-limits',
      'machine-images',
      'machine-image-import',
      'machine-image-catalog',
      'machine-install-media',
      'machine-windows-guests',
    ],
  },
  {
    label: 'Placement, GPUs and Macs',
    description: 'Scheduling, topology, accelerators, maintenance and DRS, and Mac pools.',
    items: [
      'machine-placement',
      'machine-topology',
      'accelerator-profiles',
      'gpu-vgpu',
      'gpu-simulation',
      'machine-sriov',
      'node-maintenance-drs',
      'preemption',
      'mac-fabric',
    ],
  },
  {
    label: 'Storage',
    description: 'Boot and data disks: PVCs, CSI, Atlas, NVMe-oF and per-disk I/O limits.',
    items: [
      'machine-storage',
      'machine-storage-csi',
      'machine-storage-atlas',
      'machine-storage-thirdparty-csi',
      'machine-storage-nvmeof',
      'disk-qos',
    ],
  },
  {
    label: 'Backup and disaster recovery',
    description: 'Snapshots, full and incremental backups, and failover to a second cluster.',
    items: [
      'machine-backup',
      'machine-backup-incremental',
      'machine-snapshot-schedules',
      'machine-snapshot-quiesce',
      'machine-snapshot-restore',
      'cross-cluster-dr',
    ],
  },
  {
    label: 'Migration',
    description: 'Cold and live migration, policies, TLS, fencing and moving off VMware.',
    items: [
      'relocating-a-machine',
      'migration-policies',
      'machine-migration-tls',
      'machine-fencing',
      'migrate-from-vmware',
    ],
  },
  {
    label: 'Networking',
    description: 'Machine networks, policies, virtual networks, tenant fences and port-forward.',
    items: [
      'machine-network',
      'machine-egress',
      'network-policy',
      'virtual-networks',
      'tenant-fence',
      'machine-port-forward',
      'machine-gateway-access',
    ],
  },
  {
    label: 'Guest access',
    description: 'Guest agent, health probes, exec, files and consoles.',
    items: [
      'machine-guest-agent',
      'machine-guest-exec',
      'machine-guest-agent-files',
      'machine-text-console',
      'machine-health-probes',
    ],
  },
  {
    label: 'Dashboard and API',
    description: 'The kairon-ui dashboard, its HTTP API, sign-in and high availability.',
    items: [
      'kairon-ui-dashboard',
      'kairon-ui-oidc',
      'kairon-ui-console-rbac',
      'kairon-ui-ha',
      'setura-gateway',
      'fluxvm-studio',
    ],
  },
  {
    label: 'Operations',
    description: 'Self-test, metrics, HA, quotas, budgets, admission and fleet automation.',
    items: [
      'selftest',
      'advanced-operations',
      'rehearsal',
      'kairon-controller-ha',
      'machine-quotas',
      'machine-disruption-budgets',
      'admission-webhook',
      'crd-versioning',
      'upgrade-testing',
      'gpu-simulation',
      'enterprise-fleet',
      'enterprise-fleet-reference',
    ],
  },
  {
    label: 'kaironctl recipes',
    description: 'Acting on many objects at once with label selectors.',
    items: ['kaironctl-get-selector', 'kaironctl-bulk-delete', 'kaironctl-scale-selector'],
  },
];

// Filed under Install, Troubleshooting or Reference instead of a topic group.
const FILED_ELSEWHERE = [
  'install-the-stack',
  'cloud-deployment',
  'dashboard-operations',
  'machine-diagnostics',
  'machine-logs',
  'machine-incident-bundle',
  'kairon-ui-api',
  'observability',
];

function guideCategories() {
  const listed = new Set([...FILED_ELSEWHERE, ...GUIDE_GROUPS.flatMap((g) => g.items)]);
  const unlisted = readdirSync(join(__dirname, '../docs/guides'))
    .filter((f) => f.endsWith('.md'))
    .map((f) => f.slice(0, -3))
    .filter((id) => !listed.has(id))
    .sort();
  const groups = unlisted.length
    ? [...GUIDE_GROUPS, {label: 'More guides', description: 'Guides not yet filed under a topic.', items: unlisted}]
    : GUIDE_GROUPS;
  return groups.map((g) => ({
    type: 'category' as const,
    label: g.label,
    collapsed: true,
    link: {type: 'generated-index' as const, description: g.description},
    items: g.items.map((id) => `guides/${id}`),
  }));
}

const sidebars: SidebarsConfig = {
  docsSidebar: [
    'README',
    {
      type: 'category',
      label: 'Install',
      collapsed: false,
      link: {type: 'doc', id: 'getting-started'},
      items: [
        {type: 'autogenerated', dirName: 'deploy'},
        'guides/install-the-stack',
        'guides/cloud-deployment',
      ],
    },
    'first-vm',
    'operations',
    {
      type: 'category',
      label: 'Troubleshooting',
      collapsed: false,
      link: {type: 'doc', id: 'troubleshooting'},
      items: [
        'guides/dashboard-operations',
        'guides/machine-logs',
        'guides/machine-diagnostics',
        'guides/machine-incident-bundle',
      ],
    },
    {
      type: 'category',
      label: 'Guides',
      collapsed: false,
      link: {type: 'generated-index', slug: '/guides', description: 'Task guides for every Kairon feature, grouped by topic.'},
      items: guideCategories(),
    },
    {
      type: 'category',
      label: 'Tutorials',
      collapsed: true,
      items: [{type: 'autogenerated', dirName: 'tutorials'}],
    },
    {
      type: 'category',
      label: 'Reference',
      collapsed: false,
      link: {type: 'doc', id: 'reference/overview'},
      items: [
        'CLI',
        'reference/resources',
        'reference/helm-values',
        'guides/kairon-ui-api',
        'guides/observability',
        'WHAT_SHIPS',
        'STATUS',
        'COMPATIBILITY',
        'STABILITY',
      ],
    },
    {
      type: 'category',
      label: 'Runbooks',
      collapsed: true,
      items: [
        'runbook-migration-failures',
        'runbook-node-fence',
        'runbook-backup-restore',
        'runbook-velero-backup',
        'runbook-vm-export',
        'runbook-cross-cluster-dr',
        'runbook-recovery-drill',
        'runbook-migration-cert-rotation',
        'runbook-multi-host-migration-test',
        'runbook-migration-matrix',
        'runbook-nvidia-gpu-lab',
        'runbook-macos-node',
        'runbook-multi-mac-fabric',
        'runbook-lab-setup',
      ],
    },
    {
      type: 'category',
      label: 'Concepts',
      collapsed: true,
      items: [
        'architecture',
        'network-fabric',
        'ebpf-edge',
        'ebpf-fluxvm-integration',
        'ebpf-performance-patch',
        'migration-adapter',
        'ai-agents',
        'macos',
        'macos-cluster',
        'telecom-qualification',
        'telecom-dpdk-gap',
        'design-cluster-api-provider',
        'design-in-cluster-install',
        'design-machine-service-networking',
      ],
    },
    {
      type: 'category',
      label: 'Project',
      collapsed: true,
      items: [
        'page-template',
        'RELEASING',
        'DEPENDENCIES',
        'OPENSSF_BEST_PRACTICES',
        'SUBSCRIPTION-MODEL',
        {type: 'autogenerated', dirName: 'benchmarks'},
        {type: 'autogenerated', dirName: 'validation'},
        'social/README',
        'ux/README',
      ],
    },
  ],
};

export default sidebars;
