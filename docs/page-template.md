---
title: Writing docs
description: The page template and the checks every documentation change must pass.
---

# Writing docs

## Page template

```markdown
---
title: Short title shown in the sidebar
description: One sentence saying what the reader can do after this page.
---

# Short title

What this is and when to use it. Say "(experimental)" in the first paragraph if the feature is experimental.

## Before you start

## Steps

## Limits

What does not work, and what was not tested.

## Related
```

Skip a section that has nothing to say. Do not repeat another page: link to it.

## Where a page goes

| Section | Holds |
|---|---|
| Install | Getting Kairon running |
| First VM, Everyday operations, Troubleshooting | The path most readers follow; keep these short |
| Guides | One feature or task per page, in `docs/guides/` |
| Reference | Exact names and values. Generate it where possible |
| Runbooks | Procedures for incidents and drills |
| Concepts, Project | Design and project information |

Add the page to a group in `website/sidebars.ts`.

## Rules

- Check every command, flag, Helm value and field against the code. `kaironctl explain` and
  `kaironctl COMMAND --help` work without a cluster.
- Say how a claim was verified. Only [`COMPATIBILITY.md`](COMPATIBILITY.md) rows and
  [Status](STATUS.md#tested-live) say that something ran on real hosts.
- No host names, host addresses or other environment identifiers. Use `worker-1` or `192.0.2.0/24`.
- Link to files outside `docs/` with a full GitHub URL, so the link also works on the docs site.

## Checks

```bash
make docs-check     # links, anchors, --set keys, generated reference
make docs-gen       # regenerate docs/reference after changing a CRD or values.yaml
npm --prefix website ci && npm --prefix website run build
```
